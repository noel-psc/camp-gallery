package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"sweet-camp/internal/media"
)

func diskFree(path string) (int64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, err
	}
	return int64(stat.Bavail) * int64(stat.Bsize), nil
}
func (a *App) reserveDisk(need int64) (func(), error) {
	a.diskMu.Lock()
	defer a.diskMu.Unlock()
	free, err := diskFree(a.cfg.DataDir)
	if err != nil {
		return nil, err
	}
	if free-a.reserved-need < a.cfg.MinFreeBytes {
		return nil, errors.New("存储空间不足，请联系老师清理或扩容后再试")
	}
	a.reserved += need
	return func() { a.diskMu.Lock(); a.reserved -= need; a.diskMu.Unlock() }, nil
}
func (a *App) cleanStaging() {
	a.cleanWorkStaging("individual", ".staging")
}

func (a *App) cleanCollaborativeStaging() {
	a.cleanWorkStaging("collaborative", "collaborative/.staging")
}

func validJournalFile(name string) bool {
	ext := media.Extension(name)
	return validPreviewName(name) && len(strings.TrimSuffix(name, ext)) == 48 && (allowedExtension(ext) || ext == ".txt" || collaborativeAllowedExtension(ext))
}

func (a *App) cleanWorkStaging(scope, dir string) {
	root := filepath.Join(a.cfg.DataDir, "uploads", dir)
	entries, err := os.ReadDir(root)
	if err != nil {
		a.logger.Warn("staging cleanup unavailable", "error", err)
		return
	}
	cutoff := a.now().Add(-24 * time.Hour)
	for _, entry := range entries {
		name := entry.Name()
		if dir == ".staging" && ((strings.HasPrefix(name, ".preview-") && !entry.IsDir()) || (strings.HasPrefix(name, "material-") && entry.IsDir())) {
			info, err := entry.Info()
			if err != nil || !info.ModTime().Before(cutoff) {
				continue
			}
			if err := os.RemoveAll(filepath.Join(root, name)); err != nil {
				a.logger.Warn("staging cleanup failed", "error", err)
			}
			continue
		}
		if !strings.HasPrefix(name, "upload-") || !entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		folder := filepath.Join(root, name)
		data, err := os.ReadFile(filepath.Join(folder, "manifest.json"))
		if err != nil && !os.IsNotExist(err) {
			a.logger.Warn("staging journal unreadable", "error", err)
			continue
		}
		var journal uploadJournal
		if journal.decode(data) && journal.ActivityID > 0 {
			var files [][2]string
			for _, name := range journal.Files {
				if validJournalFile(name) {
					files = append(files, [2]string{name, ""})
				}
			}
			if !a.removeWorkFilesIfUnreferenced(scope, journal.ActivityID, files...) {
				continue // Keep the journal for the next startup.
			}
		}
		if err := os.RemoveAll(folder); err != nil {
			a.logger.Warn("staging cleanup failed", "error", err)
		}
	}
}

type uploadJournal struct {
	ActivityID int64
	Files      []string
}

func (j *uploadJournal) decode(data []byte) bool {
	if len(data) > 0 && data[0] == '[' {
		return json.Unmarshal(data, &j.Files) == nil
	}
	return json.Unmarshal(data, j) == nil && j.ActivityID > 0
}

// Sync the journal before publishing either a local link or an OSS object.
func (j uploadJournal) save(stage string) error {
	encoded, err := json.Marshal(j)
	if err != nil {
		return err
	}
	manifest, err := os.OpenFile(filepath.Join(stage, "manifest.json"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	_, err = manifest.Write(encoded)
	if err == nil {
		err = manifest.Sync()
	}
	closeErr := manifest.Close()
	if err != nil {
		return err
	}
	return closeErr
}
