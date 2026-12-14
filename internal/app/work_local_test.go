package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sweet-camp/internal/identity"
)

func TestLocalWorksMigrationResumesWithoutOverwriting(t *testing.T) {
	s := newTestSite(t)
	s.seed(t, 1)
	a := s.app
	assignTestWorkSession(t, a, "individual", 1)
	if _, err := a.db.Exec(`INSERT INTO works(id,student_id,filename,original_name,preview_filename,title,created_at)
		VALUES(1,1,'photo.png','原图.png','preview.jpg','','')`); err != nil {
		t.Fatal(err)
	}
	root := a.files
	if err := root.Remove(localWorksMarker); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("photo.png", tinyPNG, 0600); err != nil {
		t.Fatal(err)
	}
	run := func() error { return migrateLocalWorks(a.cfg.DataDir, a.db) }
	if err := run(); !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "preview.jpg") {
		t.Fatalf("missing preview not reported: %v", err)
	}
	const original = testWorkRoot + "originals/photo.png"
	const preview = testWorkRoot + "previews/preview.jpg"
	if err := root.MkdirAll(filepath.Dir(preview), 0700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"preview.jpg": "legacy", preview: "conflict", "unused.jpg": "unrelated"} {
		if err := root.WriteFile(name, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := run(); err == nil {
		t.Fatal("conflicting file accepted")
	}
	for name, want := range map[string]string{"photo.png": string(tinyPNG), "preview.jpg": "legacy", preview: "conflict"} {
		if b, err := root.ReadFile(name); err != nil || string(b) != want {
			t.Fatalf("failed migration changed %s: %v", name, err)
		}
	}
	if err := root.Remove(preview); err != nil {
		t.Fatal(err)
	}
	// Simulate interruption after linking one file and retiring another.
	if err := root.Link("preview.jpg", preview); err != nil {
		t.Fatal(err)
	}
	if err := root.MkdirAll(filepath.Dir(original), 0700); err != nil {
		t.Fatal(err)
	}
	if err := root.Link("photo.png", original); err != nil && !os.IsExist(err) {
		t.Fatal(err)
	}
	if err := root.Remove("photo.png"); err != nil {
		t.Fatal(err)
	}
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if b, err := root.ReadFile("unused.jpg"); err != nil || string(b) != "unrelated" {
		t.Fatalf("unreferenced file changed: %v", err)
	}
	if _, err := root.Stat("preview.jpg"); !os.IsNotExist(err) {
		t.Fatalf("old name still present: %v", err)
	}
	if s.get(t, "/s/token-0/file/1", 200) != string(tinyPNG) || s.get(t, "/s/token-0/file/1?size=preview", 200) != "legacy" {
		t.Fatal("resumed migration changed media")
	}
	if err := root.Remove(original); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("photo.png", []byte("wrong session"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(); err != nil {
		t.Fatal(err)
	}
	s.get(t, "/s/token-0/file/1", 404)
}

func TestLocalWorksSnapshotAndLegacyJournals(t *testing.T) {
	s := newTestSite(t)
	a := s.app
	camp := collaborativeDefaultCampaign(t, a)
	assignTestWorkSession(t, a, "collaborative", camp.ID)
	name := identity.Token() + ".png"
	if _, err := a.db.Exec(`INSERT INTO session_publish_versions(id,campaign_id,showcase_id,version_no,title,published_at)
		SELECT 1,campaign_id,id,1,'成果','' FROM session_showcases WHERE campaign_id=? LIMIT 1`, camp.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`UPDATE session_showcases SET published_version_id=1 WHERE id=(SELECT showcase_id FROM session_publish_versions WHERE id=1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO session_publish_items(version_id,campaign_id,public_id,kind,filename,preview_filename,original_name)
		VALUES(1,?,'snapshot','image',?,'snap-small.jpg','合影.png')`, camp.ID, name); err != nil {
		t.Fatal(err)
	}
	root := a.files
	old := time.Now().Add(-25 * time.Hour)
	for _, base := range []string{"hl", ""} {
		folder := filepath.Join(base, ".staging", "upload-abandoned")
		if err := root.MkdirAll(folder, 0700); err != nil {
			t.Fatal(err)
		}
		orphan := identity.Token() + ".png"
		if err := root.WriteFile(filepath.Join(base, orphan), tinyPNG, 0600); err != nil {
			t.Fatal(err)
		}
		var journal any = []string{orphan}
		if base == "hl" {
			journal = uploadJournal{camp.ID, []string{orphan, name}}
		}
		data, err := json.Marshal(journal)
		if err != nil {
			t.Fatal(err)
		}
		if err := root.WriteFile(filepath.Join(folder, "manifest.json"), data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := root.Chtimes(folder, old, old); err != nil {
			t.Fatal(err)
		}
	}
	for file, text := range map[string]string{name: "original", "snap-small.jpg": "small", "snap-large.jpg": "large"} {
		if err := root.WriteFile("hl/"+file, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	migrateTestVolume(t, a)
	a.cleanStaging()
	a.cleanCollaborativeStaging()
	for _, pattern := range []string{"*.png", "hl/*.png", "hl/*.jpg", "hl/.staging/upload-*", "collaborative/.staging/upload-*", ".staging/upload-*"} {
		if files, err := filepath.Glob(filepath.Join(root.Name(), pattern)); err != nil || len(files) != 0 {
			t.Fatalf("legacy files or journals remain: %v %v", files, err)
		}
	}
	a.removeWorkFilesIfUnreferenced("collaborative", camp.ID, [2]string{name, "snap-small.jpg"})
	path := "/c/" + camp.ShareToken + "/media/snapshot"
	for query, want := range map[string]string{"": "original", "?size=preview": "small", "?size=medium": "large", "?size=preview&download=1": "original"} {
		if got := s.get(t, path+query, 200); got != want {
			t.Fatalf("snapshot %s: got %q, want %q", query, got, want)
		}
	}
}

func TestLocalWorkRecoveryRetriesMissingSession(t *testing.T) {
	s := newTestSite(t)
	a := s.app
	s.seed(t, 1)
	name := identity.Token() + ".png"
	if _, err := a.db.Exec(`INSERT INTO works(student_id,filename,original_name,title,created_at) VALUES(1,?,'已保存.png','','')`, name); err != nil {
		t.Fatal(err)
	}
	prefix := testWorkPrefix(t, a, "individual", 1)
	if _, err := a.db.Exec(`INSERT INTO activities(id,title,deadline,created_at) VALUES(42,'另一场','','');
		UPDATE project_sessions SET session_no=7 WHERE kind='individual' AND activity_id=42`); err != nil {
		t.Fatal(err)
	}
	other := testWorkPrefix(t, a, "individual", 42)
	for _, p := range []workPrefix{prefix, other} {
		if err := a.files.MkdirAll(string(p)+"originals", 0700); err != nil {
			t.Fatal(err)
		}
		if err := a.files.WriteFile(string(p)+"originals/"+name, tinyPNG, 0600); err != nil {
			t.Fatal(err)
		}
	}
	stage := filepath.Join(a.files.Name(), ".staging", "upload-stale")
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	journal := uploadJournal{42, []string{name}}
	if err := journal.save(stage); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(stage, old, old); err != nil {
		t.Fatal(err)
	}
	var project int64
	if err := a.db.QueryRow(`DELETE FROM project_sessions WHERE kind='individual' AND activity_id=42 RETURNING project_id`).Scan(&project); err != nil {
		t.Fatal(err)
	}
	a.cleanStaging()
	if _, err := os.Stat(stage); err != nil {
		t.Fatalf("unresolved journal lost: %v", err)
	}
	if _, err := a.db.Exec(`INSERT INTO project_sessions(project_id,session_no,kind,activity_id) VALUES(?,7,'individual',42)`, project); err != nil {
		t.Fatal(err)
	}
	a.cleanStaging()
	s.assertClean(t)
	if _, err := a.files.Stat(string(other) + "originals/" + name); !os.IsNotExist(err) {
		t.Fatalf("another session kept the orphan alive: %v", err)
	}
	if got := s.get(t, "/s/token-0/file/1", 200); got != string(tinyPNG) {
		t.Fatal("cleanup changed a committed original in another session")
	}
}
