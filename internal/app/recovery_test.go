package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sweet-camp/internal/export"
	"sweet-camp/internal/identity"
	"sweet-camp/internal/individual"
)

func TestCrashRecoveryPreservesCommittedFiles(t *testing.T) {
	s := newTestSite(t)
	s.seed(t, 1)
	s.upload(t, "token-0", identity.Token(), "", "图.png", tinyPNG, 200)
	works, _ := individual.ListWorks(context.Background(), s.app.db, 1)
	prefix := testWorkPrefix(t, s.app, "individual", 1)
	orphan := identity.Token() + ".png"
	if err := s.app.files.WriteFile(prefix.key(workFile{name: orphan}), tinyPNG, 0600); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(s.app.cfg.DataDir, "uploads", ".staging", "upload-abandoned")
	os.Mkdir(stage, 0700)
	data, _ := json.Marshal(uploadJournal{1, []string{works[0].Filename, orphan, "../camp.sqlite3"}})
	os.WriteFile(filepath.Join(stage, "manifest.json"), data, 0600)
	old := time.Now().Add(-25 * time.Hour)
	os.Chtimes(stage, old, old)
	s.app.cleanStaging()
	if _, err := s.app.files.Stat(prefix.key(workFile{name: orphan})); !os.IsNotExist(err) {
		t.Fatal("orphan not removed")
	}
	if _, err := s.app.files.Stat(prefix.key(workFile{name: works[0].Filename})); err != nil {
		t.Fatal("committed file deleted")
	}
	s.assertClean(t)
}

func TestExportNamesFitFilesystemsAndCSVFormulaProtection(t *testing.T) {
	if name := export.Component(strings.Repeat("创", 120)); len(name) > 200 {
		t.Fatal("export directory or filename is too long in UTF-8 bytes")
	}
	for _, value := range []string{" =1+1", "\t+1", "\n-1", "\u3000@SUM(1)"} {
		if !strings.HasPrefix(export.Cell(value), "'") {
			t.Fatalf("unsafe CSV cell: %q", value)
		}
	}
}
