package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"

	"sweet-camp/internal/identity"
	"sweet-camp/internal/jobs"
	"sweet-camp/internal/media"
)

func collaborativePreviewLargeName(small string) string {
	if strings.HasSuffix(small, "-small.jpg") {
		return strings.TrimSuffix(small, "-small.jpg") + "-large.jpg"
	}
	return ""
}

func collaborativePreviewNames(stored string) []string {
	if !validPreviewName(stored) {
		return nil
	}
	large := collaborativePreviewLargeName(stored)
	if large == "" {
		return []string{stored}
	}
	return []string{stored, large}
}

func (a *App) generatePreviewVariants(ctx context.Context, prefix workPrefix, filename string) (string, string, error) {
	ext := media.Extension(filename)
	if ext != ".jpg" && ext != ".jpeg" && ext != ".png" {
		return "", "", nil
	}
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	file, err := a.files.Open(prefix.key(workFile{name: filename}))
	if os.IsNotExist(err) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	defer file.Close()
	src, err := media.Decode(file)
	if err != nil {
		return "", "", err
	}
	if err := a.files.MkdirAll(prefix.key(workFile{preview: true}), 0700); err != nil {
		return "", "", err
	}
	base := identity.Token()
	var names []string
	write := func(side int, suffix string) error {
		name := base + suffix + ".jpg"
		path := prefix.key(workFile{name, true})
		out, err := a.files.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		encodeErr := src.WriteJPEG(out, side)
		if encodeErr == nil {
			encodeErr = out.Sync()
		}
		closeErr := out.Close()
		if encodeErr != nil {
			_ = a.files.Remove(path)
			return encodeErr
		}
		if closeErr != nil {
			_ = a.files.Remove(path)
			return closeErr
		}
		names = append(names, name)
		return nil
	}
	if err := write(480, "-small"); err != nil {
		return "", "", err
	}
	if err := write(1280, "-large"); err != nil {
		for _, name := range names {
			_ = a.files.Remove(prefix.key(workFile{name, true}))
		}
		return "", "", err
	}
	return names[0], names[1], nil
}

// processPreview creates a compressed JPEG derivative without touching the original.
// A missing or deleted resource is a successful no-op so stale jobs are harmless.
func (a *App) processPreview(ctx context.Context, j jobs.Job) error {
	if j.Kind != "preview" {
		return fmt.Errorf("unsupported media job kind %q", j.Kind)
	}
	if j.ActivityID <= 0 || j.ResourceID <= 0 {
		return fmt.Errorf("invalid preview job")
	}
	var lookup, update string
	switch j.Scope {
	case "individual":
		lookup = `SELECT w.filename,w.preview_filename FROM works w JOIN students s ON s.id=w.student_id
			WHERE w.id=? AND s.activity_id=?`
		update = `UPDATE works SET preview_filename=? WHERE id=? AND filename=? AND preview_filename=?
			AND student_id IN (SELECT id FROM students WHERE activity_id=?)`
	case "collaborative":
		lookup = `SELECT filename,preview_filename FROM group_assets WHERE id=? AND campaign_id=?`
		update = `UPDATE group_assets SET preview_filename=? WHERE id=? AND filename=? AND preview_filename=? AND campaign_id=?`
	default:
		return fmt.Errorf("unsupported preview scope %q", j.Scope)
	}
	var filename, oldPreview string
	err := a.db.QueryRowContext(ctx, lookup, j.ResourceID, j.ActivityID).Scan(&filename, &oldPreview)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !validPreviewName(filename) || media.Kind(media.Extension(filename)) != "image" {
		return nil
	}
	prefix, err := a.workPrefix(ctx, j.Scope, j.ActivityID)
	if err != nil {
		return err
	}
	const syncPublished = `UPDATE session_publish_items SET preview_filename=?
		WHERE campaign_id=? AND source_asset_id=? AND filename=? AND preview_filename<>?`
	if validPreviewName(oldPreview) && a.previewFileExists(prefix, collaborativePreviewLargeName(oldPreview)) && a.previewFileExists(prefix, oldPreview) {
		if j.Scope == "collaborative" {
			_, err = a.db.ExecContext(ctx, syncPublished, oldPreview, j.ActivityID, j.ResourceID, filename, oldPreview)
		}
		return err
	}
	small, large, err := a.generatePreviewVariants(ctx, prefix, filename)
	if err != nil || small == "" {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			a.removeWorkFilesIfUnreferenced(j.Scope, j.ActivityID, [2]string{"", small})
		}
	}()
	for _, name := range []string{small, large} {
		if err := a.mirrorWork(ctx, prefix.key(workFile{name, true})); err != nil {
			return err
		}
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, update, small, j.ResourceID, filename, oldPreview, j.ActivityID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	if j.Scope == "collaborative" {
		if _, err := tx.ExecContext(ctx, syncPublished, small, j.ActivityID, j.ResourceID, filename, small); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	if oldPreview != "" && oldPreview != small {
		a.removeWorkFilesIfUnreferenced(j.Scope, j.ActivityID, [2]string{"", oldPreview})
	}
	return nil
}
