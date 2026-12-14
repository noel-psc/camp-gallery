package app

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

const (
	chunkBytes = 2 << 20
	chunkTTL   = 24 * time.Hour
)

var chunkDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

type chunkFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type chunkManifest struct {
	Files  []chunkFile `json:"files"`
	Hashes []string    `json:"hashes"`
}

// Only names, sizes and chunk hashes persist with the partial file. Never store
// student URLs, cookies, CSRF tokens or typed form fields in the resume spool.
type chunkStore struct {
	*App
	mu     sync.Mutex
	active map[string]bool
}

func (a *App) registerChunks() {
	s := &a.chunks
	s.App = a
	s.active = make(map[string]bool)
	a.cleanChunks(context.Background())
	a.mux.HandleFunc("POST /s/{token}/chunks/{op}", s.serve)
	a.mux.HandleFunc("POST /m/{token}/upload/chunks/{op}", s.serve)
	a.mux.HandleFunc("POST /admin/collaborative/upload/chunks/{op}", a.adminOnly(s.serve))
}

func (s *chunkStore) root() string {
	return filepath.Join(s.cfg.DataDir, "uploads", ".chunks")
}

func (a *App) cleanChunks(ctx context.Context) {
	s := &a.chunks
	now := a.now()
	entries, err := os.ReadDir(s.root())
	if err != nil && !os.IsNotExist(err) {
		s.logger.Warn("chunk cleanup unavailable", "error", err)
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			return
		}
		if !entry.IsDir() || !chunkDigest.MatchString(entry.Name()) || !s.claim(entry.Name()) {
			continue
		}
		path := filepath.Join(s.root(), entry.Name())
		info, err := os.Stat(filepath.Join(path, "data"))
		if os.IsNotExist(err) {
			info, err = entry.Info()
		}
		if err == nil && now.Sub(info.ModTime()) >= chunkTTL {
			s.remove(path)
		}
		s.release(entry.Name())
	}
}

func (s *chunkStore) claim(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active[id] {
		return false
	}
	s.active[id] = true
	return true
}

func (s *chunkStore) release(id string) {
	s.mu.Lock()
	delete(s.active, id)
	s.mu.Unlock()
}

func (s *chunkStore) remove(path string) {
	if err := os.RemoveAll(path); err != nil {
		s.logger.Warn("chunk cleanup failed", "error", err)
	}
}

// Re-authorize every request, even status probes. Bind the spool to both the
// uploader and the actual recipient; a changed roster or QR token starts over.
