package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Recreate the pre-upgrade volume after seeding an old database fixture.
func migrateTestVolume(t *testing.T, a *App) {
	t.Helper()
	if err := a.files.Remove(localWorksMarker); err != nil {
		t.Fatal(err)
	}
	if err := migrateLocalWorks(a.cfg.DataDir, a.db); err != nil {
		t.Fatal(err)
	}
}

func TestWorkMigration(t *testing.T) {
	s := newTestSite(t)
	s.seed(t, 1)
	assignTestWorkSession(t, s.app, "individual", 1)
	dir := s.app.cfg.DataDir
	if _, err := s.app.db.Exec(`INSERT INTO works(student_id,filename,original_name,preview_filename,title,created_at) VALUES(1,'a.png','原件.png','b-small.jpg','','')`); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.png", "b-small.jpg", "b-large.jpg", "unused.txt"} {
		if err := os.WriteFile(filepath.Join(dir, "uploads", name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	migrateTestVolume(t, s.app)
	o := testWorkObjects(t)
	ctx := t.Context()
	run := func(mode string) error { return migrateWorks(ctx, dir, mode, o, nil) }
	if err := run("inventory"); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(run("verify"), os.ErrNotExist) {
		t.Fatal("missing object not detected")
	}
	for _, mode := range []string{"copy", "copy", "verify"} {
		if err := run(mode); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := o.Get(ctx, testWorkRoot+"originals/unused.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unreferenced data copied")
	}
	if err := o.Put(ctx, testWorkRoot+"previews/b-large.jpg", strings.NewReader("bad"), 3); err != nil {
		t.Fatal(err)
	}
	if run("copy") == nil || run("verify") == nil {
		t.Fatal("conflicting object overwritten or accepted")
	}
	b, err := s.app.files.ReadFile(testWorkRoot + "previews/b-large.jpg")
	if err != nil || string(b) != "b-large.jpg" {
		t.Fatal("original changed")
	}
}
