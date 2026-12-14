package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"
)

const schemaVersion = 14

func migrateJobs(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS jobs (
 id INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT NOT NULL CHECK(kind IN ('preview','export')),
 scope TEXT NOT NULL CHECK(scope IN ('individual','collaborative')), activity_id INTEGER NOT NULL,
 resource_id INTEGER NOT NULL DEFAULT 0, teacher_id INTEGER NOT NULL DEFAULT 0,
 state TEXT NOT NULL DEFAULT 'queued' CHECK(state IN ('queued','running','done','failed')),
 attempts INTEGER NOT NULL DEFAULT 0, last_error TEXT NOT NULL DEFAULT '',
 created_at INTEGER NOT NULL DEFAULT (unixepoch()),updated_at INTEGER NOT NULL DEFAULT (unixepoch()),available_at INTEGER NOT NULL DEFAULT (unixepoch()));
 CREATE INDEX IF NOT EXISTS jobs_ready ON jobs(kind,available_at,id) WHERE state='queued';
 CREATE INDEX IF NOT EXISTS jobs_creator ON jobs(teacher_id,kind,id);
 CREATE INDEX IF NOT EXISTS jobs_image ON jobs(scope,activity_id,resource_id) WHERE kind='preview';
 CREATE TABLE IF NOT EXISTS audit_events (
 id INTEGER PRIMARY KEY, created_at INTEGER NOT NULL DEFAULT (unixepoch()), teacher_id INTEGER NOT NULL,
 scope TEXT NOT NULL,activity_id INTEGER NOT NULL, action TEXT NOT NULL,resource_id INTEGER NOT NULL);
 CREATE INDEX IF NOT EXISTS audit_period ON audit_events(scope,activity_id,id);`)
	return err
}

type backgroundJob struct {
	ID                                int64
	Kind, Scope                       string
	ActivityID, ResourceID, TeacherID int64
	Attempts                          int
}
type jobWorker struct {
	wake   chan struct{}
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func enqueueJob(ctx context.Context, tx *sql.Tx, j backgroundJob) (int64, error) {
	result, err := tx.ExecContext(ctx, `INSERT INTO jobs(kind,scope,activity_id,resource_id,teacher_id) VALUES(?,?,?,?,?)`, j.Kind, j.Scope, j.ActivityID, j.ResourceID, j.TeacherID)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}
func (a *App) wakeJobs() {
	select {
	case a.worker.wake <- struct{}{}:
	default:
	}
}

// One application process owns the data volume. A running row at startup
// therefore belongs to an interrupted process; its output may already exist.
func (a *App) startJobs() error {
	if _, err := a.db.Exec(`UPDATE jobs SET state='queued',available_at=unixepoch() WHERE state='running'`); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.worker.cancel = cancel
	a.worker.wake = make(chan struct{}, 1)
	a.worker.wg.Go(func() { a.runJobs(ctx) })
	return nil
}
func (a *App) runJobs(ctx context.Context) {
	poll := time.NewTicker(5 * time.Second)
	defer poll.Stop()
	maintenance := time.NewTicker(time.Hour)
	defer maintenance.Stop()
	a.wakeJobs()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-maintenance.C:
			a.cleanExports(ctx)
			a.cleanChunks(ctx)
			if _, err := a.db.ExecContext(ctx, `DELETE FROM jobs WHERE kind='preview' AND state='done' AND updated_at<unixepoch()-604800`); err != nil && ctx.Err() == nil {
				a.logger.Error("preview history cleanup", "error", err)
			}
			continue
		case <-poll.C:
		case <-a.worker.wake:
		}
		// Do not hold the only database connection while processing media.
		var j backgroundJob
		err := a.db.QueryRowContext(ctx, `UPDATE jobs SET state='running',attempts=attempts+1,updated_at=unixepoch()
 WHERE id=coalesce(
 (SELECT id FROM jobs WHERE kind='export' AND state='queued' AND available_at<=unixepoch() ORDER BY available_at,id LIMIT 1),
 (SELECT id FROM jobs WHERE kind='preview' AND state='queued' AND available_at<=unixepoch() ORDER BY available_at,id LIMIT 1))
 RETURNING id,kind,scope,activity_id,resource_id,teacher_id,attempts`).Scan(&j.ID, &j.Kind, &j.Scope, &j.ActivityID, &j.ResourceID, &j.TeacherID, &j.Attempts)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			if ctx.Err() == nil {
				a.logger.Error("job claim", "error", err)
			}
			continue
		}
		err = a.executeJob(ctx, j)
		if ctx.Err() != nil {
			return
		}
		// A transient failure writing the result must not strand a running job.
		for ctx.Err() == nil {
			if saveErr := a.finishJob(ctx, j, err); saveErr == nil {
				break
			} else {
				a.logger.Error("job state update", "job", j.ID, "error", saveErr)
			}
			select {
			case <-ctx.Done():
				return
			case <-poll.C:
			}
		}
		a.wakeJobs()
	}
}
func (a *App) executeJob(parent context.Context, j backgroundJob) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("background task panicked")
		}
	}()
	timeout := 2 * time.Minute
	if j.Kind == "export" {
		timeout = 2 * time.Hour
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	switch j.Kind {
	case "preview":
		return a.processPreview(ctx, j)
	case "export":
		return a.processExport(ctx, j)
	}
	return fmt.Errorf("unknown task %q", j.Kind)
}
func (a *App) finishJob(ctx context.Context, j backgroundJob, cause error) error {
	state, message, delay := "done", "", 0
	if cause != nil {
		a.logger.Warn("background task failed", "job", j.ID, "kind", j.Kind, "attempt", j.Attempts, "error_type", fmt.Sprintf("%T", cause))
		message = "处理失败，请检查原文件和磁盘空间"
		if errors.Is(cause, errExportRevoked) {
			message = errExportRevoked.Error()
		}
		if errors.Is(cause, context.DeadlineExceeded) {
			message = "处理超时"
		}
		state = "failed"
		if j.Attempts < 3 {
			state = "queued"
			delay = 5 * j.Attempts * j.Attempts
		}
	}
	_, err := a.db.ExecContext(ctx, `UPDATE jobs SET state=?,last_error=?,updated_at=unixepoch(),available_at=unixepoch()+? WHERE id=? AND state='running'`, state, message, delay, j.ID)
	return err
}
