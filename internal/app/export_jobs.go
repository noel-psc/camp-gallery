package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/identity"
	"sweet-camp/internal/individual"
	"sweet-camp/internal/jobs"
)

const exportLifetime = 24 * time.Hour

func (a *App) exportDir() string {
	return filepath.Join(a.cfg.DataDir, "exports")
}

func (a *App) exportPath(id int64) string {
	return filepath.Join(a.exportDir(), fmt.Sprintf("%d.zip", id))
}

// Reserve space in increments: the size of generated QR codes, manifests and
// repeated published assets isn't known until the archive has been written.
type exportFileWriter struct {
	ctx       context.Context
	app       *App
	file      *os.File
	remaining int
	release   func()
}

func (dst *exportFileWriter) freeReservation() {
	if dst.release != nil {
		dst.release()
		dst.release = nil
	}
}

func (dst *exportFileWriter) Write(p []byte) (int, error) {
	if err := dst.ctx.Err(); err != nil {
		return 0, err
	}
	if len(p) > dst.remaining {
		dst.freeReservation()
		dst.remaining = max(1<<20, len(p))
		release, err := dst.app.reserveDisk(int64(dst.remaining))
		if err != nil {
			return 0, err
		}
		dst.release = release
	}
	n, err := dst.file.Write(p)
	dst.remaining -= n
	return n, err
}

func (a *App) writeExportJob(ctx context.Context, dst io.Writer, j jobs.Job) error {
	// A job may have spent time waiting for a slot, including across a restart.
	if j.TeacherID != 0 {
		var allowed bool
		err := a.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM teacher_roles r
 JOIN teachers t ON t.id=r.teacher_id WHERE t.id=? AND t.enabled=1
 AND r.kind=? AND r.activity_id=? AND r.role='owner')`, j.TeacherID, j.Scope, j.ActivityID).Scan(&allowed)
		if err != nil {
			return err
		}
		if !allowed {
			return jobs.ErrExportRevoked
		}
	}
	switch j.Scope {
	case "individual":
		activity, err := individual.GetActivity(ctx, a.db, j.ActivityID)
		if err != nil {
			return err
		}
		return a.writeIndividualExport(ctx, dst, activity)
	case "collaborative":
		camp, err := collaborative.GetCampaignByID(ctx, a.db, j.ActivityID)
		if err != nil {
			return err
		}
		return a.writeCollaborativeExport(ctx, dst, camp)
	default:
		return errors.New("未知导出活动类型")
	}
}

func (a *App) generateExport(ctx context.Context, file *os.File, j jobs.Job) (err error) {
	defer func() { err = errors.Join(err, file.Close()) }()
	dst := &exportFileWriter{ctx: ctx, app: a, file: file}
	defer dst.freeReservation()
	if err := a.writeExportJob(ctx, dst, j); err != nil {
		return err
	}
	dst.freeReservation()
	if a.objects == nil {
		return file.Sync()
	}
	size, err := file.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	// Track the key before PUT. An interrupted job overwrites the same object
	// on retry; only the worker's subsequent done commit enables downloads.
	var name string
	err = a.db.QueryRowContext(ctx, `INSERT INTO export_objects(job_id,filename,size_bytes) VALUES(?,?,?)
 ON CONFLICT(job_id) DO UPDATE SET size_bytes=excluded.size_bytes RETURNING filename`, j.ID, identity.Token()+".zip", size).Scan(&name)
	if err != nil {
		return err
	}
	return a.objects.Put(ctx, "exports/"+name, file, size)
}

func (a *App) processExport(ctx context.Context, j jobs.Job) error {
	select {
	case a.exportSlots <- struct{}{}:
		defer func() { <-a.exportSlots }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(a.exportDir(), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(a.exportDir(), ".export-*.part")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := a.generateExport(ctx, file, j); err != nil {
		return err
	}
	if a.objects != nil {
		return ctx.Err()
	}
	// A previously interrupted upload may be retried in local-only mode.
	// Retain its key for cleanup, but never serve it as the completed ZIP.
	if _, err := a.db.ExecContext(ctx, `UPDATE export_objects SET size_bytes=NULL WHERE job_id=?`, j.ID); err != nil {
		return err
	}
	// If interrupted between rename and the job commit, a retry replaces
	// the previous complete ZIP. Downloads also require state='done'.
	if err := os.Rename(file.Name(), a.exportPath(j.ID)); err != nil {
		return err
	}
	// Persist the directory entry before the queue commits the done state.
	dir, err := os.Open(a.exportDir())
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func (a *App) cleanExportObjects(ctx context.Context, cutoff int64) error {
	// Startup and hourly maintenance are synchronous. Leave unfinished keys
	// for the next pass rather than blocking unrelated work on storage outages.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	rows, err := a.db.QueryContext(ctx, `SELECT o.filename FROM export_objects o JOIN jobs j ON j.id=o.job_id
 WHERE j.state='failed' OR (j.state='done' AND (j.updated_at<=? OR o.size_bytes IS NULL))`, cutoff)
	if err != nil {
		return err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// Release the sole database connection before any network operations.
	for _, name := range names {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := a.objects.Remove(ctx, "exports/"+name); err != nil && !errors.Is(err, os.ErrNotExist) {
			a.logger.Warn("export object cleanup failed", "error_type", fmt.Sprintf("%T", err))
			continue
		}
		if _, err := a.db.ExecContext(ctx, `DELETE FROM export_objects WHERE filename=?`, name); err != nil {
			return err
		}
	}
	return nil
}

func (a *App) cleanExports(ctx context.Context) {
	cutoff := a.now().Add(-exportLifetime).Unix()
	if a.objects != nil {
		if err := a.cleanExportObjects(ctx, cutoff); err != nil {
			a.logger.Warn("export object cleanup unavailable", "error", err)
		}
	}
	entries, err := os.ReadDir(a.exportDir())
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		a.logger.Warn("export cleanup unavailable", "error", err)
		return
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			return
		}
		name := entry.Name()
		if entry.IsDir() {
			continue
		}
		if stem, ok := strings.CutSuffix(name, ".zip"); ok {
			id, err := parseID(stem)
			if err != nil {
				continue
			}
			var state string
			var updated int64
			err = a.db.QueryRowContext(ctx, `SELECT state,updated_at FROM jobs WHERE id=? AND kind='export'`, id).Scan(&state, &updated)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				a.logger.Warn("export cleanup lookup failed", "error", err)
				return
			}
			if state == "queued" || state == "running" || (state == "done" && updated > cutoff) {
				continue
			}
		} else if !strings.HasPrefix(name, ".export-") || !strings.HasSuffix(name, ".part") {
			continue
		}
		// Startup and hourly maintenance run outside the single worker's jobs.
		if err := os.Remove(filepath.Join(a.exportDir(), name)); err != nil && !os.IsNotExist(err) {
			a.logger.Warn("export cleanup failed", "error", err)
		}
	}
}
