package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"sweet-camp/internal/storage"
)

func (a *App) mirrorWork(ctx context.Context, key string) error {
	if a.objects == nil {
		return nil
	}
	f, err := a.files.Open(key)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	return a.objects.Put(ctx, key, f, st.Size())
}

func (a *App) discardObject(bucket *storage.Bucket, key string) bool {
	if bucket == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if bucket.Remove(ctx, key) != nil {
		a.logger.Warn("private object cleanup failed")
		return false
	}
	return true
}

type workPrefix string

func sessionWorkPrefix(projectID, sessionNo int64) workPrefix {
	return workPrefix(fmt.Sprintf("projects/%06d/sessions/%06d/", projectID, sessionNo))
}

// Resolve once per batch, outside transactions and before any remote I/O.
func (a *App) workPrefix(ctx context.Context, scope string, id int64) (workPrefix, error) {
	var projectID, sessionNo int64
	err := a.db.QueryRowContext(ctx, `SELECT project_id,session_no FROM project_sessions
 WHERE kind=? AND activity_id=?`, scope, id).Scan(&projectID, &sessionNo)
	if err != nil {
		return "", fmt.Errorf("查询作品所属项目和期次失败：%w", err)
	}
	return sessionWorkPrefix(projectID, sessionNo), nil
}

// Originals and legacy single-size previews need not have distinctive suffixes.
type workFile struct {
	name    string
	preview bool
}

func workFiles(original, preview string) [3]workFile {
	return [3]workFile{{original, false}, {preview, true}, {collaborativePreviewLargeName(preview), true}}
}

func (p workPrefix) key(file workFile) string {
	if file.preview {
		return string(p) + "previews/" + file.name
	}
	return string(p) + "originals/" + file.name
}

// Publish without replacing an existing file. The request owns the staging
// link until it exits; after a crash the journal distinguishes committed work.
func (a *App) publishStagedWork(ctx context.Context, prefix workPrefix, name, path string) error {
	key := prefix.key(workFile{name: name})
	if a.objects != nil {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return err
		}
		if err := a.objects.Put(ctx, key, f, st.Size()); err != nil {
			a.discardObject(a.objects, key)
			return err
		}
		return nil
	}
	src, err := filepath.Rel(a.files.Name(), path)
	if err != nil {
		return err
	}
	return a.files.Link(src, key)
}

func (a *App) discardWork(key string) bool {
	removed := a.discardObject(a.objects, key)
	if err := a.files.Remove(key); err != nil && !os.IsNotExist(err) {
		a.logger.Warn("orphan work cleanup failed", "file", key, "error", err)
		return false
	}
	return removed
}
