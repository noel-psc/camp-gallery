package main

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

var errExportRevoked = errors.New("申请人已无本期导出权限")

func (a *App) writeExportJob(ctx context.Context, dst io.Writer, j backgroundJob) error {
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
			return errExportRevoked
		}
	}
	switch j.Scope {
	case "heart":
		activity, err := getActivity(ctx, a.db, j.ActivityID)
		if err != nil {
			return err
		}
		return a.writeHeartExport(ctx, dst, activity)
	case "hl":
		camp, err := getHLCampaignByID(ctx, a.db, j.ActivityID)
		if err != nil {
			return err
		}
		return a.writeHLExport(ctx, dst, camp)
	default:
		return errors.New("未知导出活动类型")
	}
}

func (a *App) generateExport(ctx context.Context, file *os.File, j backgroundJob) (err error) {
	defer func() { err = errors.Join(err, file.Close()) }()
	dst := &exportFileWriter{ctx: ctx, app: a, file: file}
	defer dst.freeReservation()
	if err := a.writeExportJob(ctx, dst, j); err != nil {
		return err
	}
	return file.Sync()
}

func (a *App) processExport(ctx context.Context, j backgroundJob) error {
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
	if err := ctx.Err(); err != nil {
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

func (a *App) cleanExports(ctx context.Context) {
	entries, err := os.ReadDir(a.exportDir())
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		a.logger.Warn("export cleanup unavailable", "error", err)
		return
	}
	cutoff := a.now().Add(-exportLifetime).Unix()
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
