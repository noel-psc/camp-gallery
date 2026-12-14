package app

import (
	"bytes"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"sweet-camp/internal/identity"
	"sweet-camp/internal/individual"
)

func TestIndividualPreviewLifecycle(t *testing.T) {
	s := newTestSite(t)
	s.seed(t, 2)
	s.login(t)
	prefix := testWorkPrefix(t, s.app, "individual", 1)
	original := buildExifRotatedJPEG(t, 1600, 800, 1)
	for i := range 2 {
		token := fmt.Sprintf("token-%d", i)
		s.upload(t, token, identity.Token(), "小组活动", "合影.jpg", original, 200)
		var w individual.Work
		deadline := time.Now().Add(4 * time.Second)
		for {
			works, err := individual.ListWorks(t.Context(), s.app.db, int64(i+1))
			if err != nil || len(works) != 1 {
				t.Fatalf("works: %v %d", err, len(works))
			}
			w = works[0]
			if w.PreviewFilename != "" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("no background preview")
			}
			time.Sleep(10 * time.Millisecond)
		}
		files := collaborativePreviewNames(w.PreviewFilename)
		if len(files) != 2 {
			t.Fatal("missing derivative name")
		}
		for _, name := range files {
			if _, err := s.app.files.Stat(prefix.key(workFile{name, true})); err != nil {
				t.Fatal(err)
			}
		}
		path := fmt.Sprintf("/s/%s/file/%d?v=%s", token, w.ID, w.Filename)
		if !bytes.Equal(original, []byte(s.get(t, path, 200))) {
			t.Fatal("original changed")
		}
		if i == 0 {
			s.post(t, fmt.Sprintf("/s/%s/work/%d", token, w.ID), url.Values{"action": {"delete"}, "work_version": {w.Filename}}, 303)
		} else {
			s.post(t, "/admin/students/"+token, url.Values{"action": {"delete"}, "confirm_delete": {"yes"}}, 303)
		}
		for _, file := range workFiles(w.Filename, w.PreviewFilename) {
			if _, err := s.app.files.Stat(prefix.key(file)); !os.IsNotExist(err) {
				t.Errorf("original or preview left after deletion: %v", err)
			}
		}
	}
}

func TestPreviewUpgradeFromSeven(t *testing.T) {
	cfg := testConfig(t.TempDir())
	db, _, err := openStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`DROP TABLE jobs; DROP TABLE audit_events; ALTER TABLE works DROP COLUMN preview_filename;
 INSERT INTO students(id,class_name,name,token) VALUES(1,'一班','示例','printed');
 INSERT INTO works(student_id,filename,original_name,title,created_at) VALUES(1,'sample.jpg','photo.jpg','合影','2026-11-20'); PRAGMA user_version=7;`)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(cfg.DataDir, "uploads", localWorksMarker)); err != nil {
		t.Fatal(err)
	}
	data := buildExifRotatedJPEG(t, 80, 40, 1)
	path := filepath.Join(cfg.DataDir, "uploads", "sample.jpg")
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	db, backup, err := openStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count int
	err = db.QueryRow(`SELECT count(*) FROM jobs WHERE kind='preview' AND scope='individual' AND resource_id=1 AND state='queued'`).Scan(&count)
	if err != nil || count != 1 || backup == "" {
		t.Fatalf("migration jobs %d backup %t: %v", count, backup != "", err)
	}
	prefix := testWorkPrefix(t, &App{db: db}, "individual", 1)
	if raw, err := os.ReadFile(filepath.Join(cfg.DataDir, "uploads", string(prefix), "originals", "sample.jpg")); err != nil || !bytes.Equal(raw, data) {
		t.Fatal("migration changed original")
	}
}
