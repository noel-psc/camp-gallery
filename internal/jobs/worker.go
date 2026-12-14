package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

var ErrExportRevoked = errors.New("申请人已无本期导出权限")

type Job struct {
	ID                                int64
	Kind, Scope                       string
	ActivityID, ResourceID, TeacherID int64
	Attempts                          int
}
type Worker struct {
	db       *sql.DB
	logger   *slog.Logger
	execute  func(context.Context, Job) error
	maintain func(context.Context)
	wake     chan struct{}
	cancel   context.CancelFunc
	wg       sync.WaitGroup
}

func Enqueue(ctx context.Context, tx *sql.Tx, j Job) (int64, error) {
	result, err := tx.ExecContext(ctx, `INSERT INTO jobs(kind,scope,activity_id,resource_id,teacher_id) VALUES(?,?,?,?,?)`, j.Kind, j.Scope, j.ActivityID, j.ResourceID, j.TeacherID)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}
func (a *Worker) Stop() {
	if a.cancel != nil {
		a.cancel()
		a.wg.Wait()
	}
}
func (a *Worker) Wake() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// One application process owns the data volume. A running row at startup
// therefore belongs to an interrupted process; its output may already exist.
func (a *Worker) Start(db *sql.DB, logger *slog.Logger, execute func(context.Context, Job) error, maintain func(context.Context)) error {
	a.db, a.logger, a.execute, a.maintain = db, logger, execute, maintain
	if _, err := a.db.Exec(`UPDATE jobs SET state='queued',available_at=unixepoch() WHERE state='running'`); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	a.wake = make(chan struct{}, 1)
	a.wg.Go(func() { a.runJobs(ctx) })
	return nil
}
func (a *Worker) runJobs(ctx context.Context) {
	poll := time.NewTicker(5 * time.Second)
	defer poll.Stop()
	maintenance := time.NewTicker(time.Hour)
	defer maintenance.Stop()
	a.Wake()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-maintenance.C:
			a.maintain(ctx)
			if _, err := a.db.ExecContext(ctx, `DELETE FROM jobs WHERE kind='preview' AND state='done' AND updated_at<unixepoch()-604800`); err != nil && ctx.Err() == nil {
				a.logger.Error("preview history cleanup", "error", err)
			}
			continue
		case <-poll.C:
		case <-a.wake:
		}
		// Do not hold the only database connection while processing media.
		var j Job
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
			if saveErr := a.Finish(ctx, j, err); saveErr == nil {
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
		a.Wake()
	}
}
func (a *Worker) executeJob(parent context.Context, j Job) (err error) {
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
	return a.execute(ctx, j)
}
func (a *Worker) Finish(ctx context.Context, j Job, cause error) error {
	state, message, delay := "done", "", 0
	if cause != nil {
		a.logger.Warn("background task failed", "job", j.ID, "kind", j.Kind, "attempt", j.Attempts, "error_type", fmt.Sprintf("%T", cause))
		message = "处理失败，请检查原文件和磁盘空间"
		if errors.Is(cause, ErrExportRevoked) {
			message = ErrExportRevoked.Error()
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
