package app

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/jobs"
)

func exportContents(t *testing.T, r io.ReaderAt, size int64) map[string]string {
	t.Helper()
	archive, err := zip.NewReader(r, size)
	if err != nil {
		t.Fatal(err)
	}
	files := make(map[string]string)
	for _, entry := range archive.File {
		f, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		files[entry.Name] = string(data)
	}
	return files
}

func TestObjectExportDownloadAndCleanup(t *testing.T) {
	s := newTestSite(t)
	a := s.app
	a.objects = testWorkObjects(t)
	s.seed(t, 1)
	s.login(t)
	if _, err := a.db.Exec(`INSERT INTO works(student_id,filename,original_name,title,created_at) VALUES
 (1,'photo.png','照片.png','作品',''),(1,'missing.png','遗失.png','缺失','')`); err != nil {
		t.Fatal(err)
	}
	assignTestWorkSession(t, a, "individual", 1)
	if err := a.objects.Put(t.Context(), testWorkRoot+"originals/photo.png", bytes.NewReader(tinyPNG), int64(len(tinyPNG))); err != nil {
		t.Fatal(err)
	}
	check := func(files map[string]string) {
		t.Helper()
		manifest := files["作品清单.csv"]
		if files["一班/000_学生0/1_照片.png"] != string(tinyPNG) || !strings.Contains(manifest, "已导出") || !strings.Contains(manifest, "文件缺失") {
			t.Fatalf("missing original or incorrect export statuses: %s", manifest)
		}
	}
	syncZIP := s.get(t, "/admin/export?activity=1", 200)
	check(exportContents(t, strings.NewReader(syncZIP), int64(len(syncZIP))))

	id := submitTestExport(t, s, "activity=1")
	waitExportDone(t, a, id)
	path := fmt.Sprintf("/admin/exports/%d", id)
	if _, err := os.Stat(a.exportPath(id)); !os.IsNotExist(err) {
		t.Fatalf("unexpected local ZIP: %v", err)
	}
	if page := s.get(t, "/admin/exports?activity=1", 200); !strings.Contains(page, `href="`+path+`"`) || strings.Contains(page, "x-oss-signature") {
		t.Fatal("period download history must link to the authenticated endpoint")
	}
	var key string
	if err := a.db.QueryRow(`SELECT 'exports/' || filename FROM export_objects WHERE job_id=?`, id).Scan(&key); err != nil {
		t.Fatal(err)
	}
	q := signedMediaLocation(t, s, http.MethodGet, path, key)
	mode, params, err := mime.ParseMediaType(q.Get("response-content-disposition"))
	if err != nil || mode != "attachment" || !strings.HasPrefix(params["filename"], "旧研学营_作品_") || q.Has("response-content-type") {
		t.Fatal("signed ZIP lost its attachment name or media type")
	}
	signedMediaLocation(t, s, http.MethodHead, path, key)
	a.cleanExports(t.Context())
	body, err := a.objects.Get(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(body)
	body.Close()
	if err != nil {
		t.Fatal(err)
	}
	check(exportContents(t, bytes.NewReader(data), int64(len(data))))

	if _, err := a.db.Exec(`UPDATE jobs SET teacher_id=42 WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	s.get(t, path, 404)
	if _, err := a.db.Exec(`UPDATE jobs SET teacher_id=0,updated_at=unixepoch()-86400+60 WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	resp, err := s.client.Get(s.server.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	location, err := resp.Location()
	if err != nil || resp.StatusCode != http.StatusTemporaryRedirect {
		t.Fatalf("near-expiry request: %d", resp.StatusCode)
	}
	expires, err := strconv.Atoi(location.Query().Get("x-oss-expires"))
	if err != nil || expires < 1 || expires > 60 {
		t.Fatalf("signature outlived export: %d seconds", expires)
	}
	if _, err := a.db.Exec(`UPDATE jobs SET updated_at=unixepoch()-86400 WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	s.get(t, path, 410)
	a.cleanExports(t.Context())
	if body, err := a.objects.Get(t.Context(), key); !errors.Is(err, os.ErrNotExist) {
		if body != nil {
			body.Close()
		}
		t.Fatalf("expired remote ZIP not removed: %v", err)
	}
	s.get(t, path, 410)
}

func TestObjectCollaborativeExportRawAndPublished(t *testing.T) {
	s := newTestSite(t)
	s.app.objects = testWorkObjects(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	station, err := collaborative.GetStationByNo(t.Context(), s.app.db, camp.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.app.db.Exec(`INSERT INTO group_assets(id,campaign_id,scope,station_id,source,kind,filename,original_name,created_at)
 VALUES(1,?,'group',?,'student','image','photo.png','照片.png','')`, camp.ID, station.ID); err != nil {
		t.Fatal(err)
	}
	assignTestWorkSession(t, s.app, "collaborative", camp.ID)
	if err := s.app.objects.Put(t.Context(), testWorkRoot+"originals/photo.png", bytes.NewReader(tinyPNG), int64(len(tinyPNG))); err != nil {
		t.Fatal(err)
	}
	s.post(t, fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d", camp.ID, station.ID), url.Values{
		"action": {"publish"}, "draft_title": {"精选"}, "draft_version": {"1"}, "item_asset_id": {"1"},
	}, 303)
	data := s.get(t, fmt.Sprintf("/admin/collaborative/export?campaign=%d", camp.ID), 200)
	files := exportContents(t, strings.NewReader(data), int64(len(data)))
	for _, prefix := range []string{"原始素材/", "已发布成果/"} {
		found := false
		for name, contents := range files {
			if strings.HasPrefix(name, prefix) && strings.HasSuffix(name, "_照片.png") && contents == string(tinyPNG) {
				found = true
			}
		}
		if !found {
			t.Errorf("no original under %s", prefix)
		}
	}
}

func TestLocalRetryReplacesInterruptedObjectExport(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	a := s.app
	objects := testWorkObjects(t)
	if err := objects.Put(t.Context(), "exports/interrupted.zip", strings.NewReader("stale"), 5); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO jobs(id,kind,scope,activity_id,state) VALUES(17,'export','individual',1,'running');
 INSERT INTO export_objects(job_id,filename,size_bytes) VALUES(17,'interrupted.zip',5)`); err != nil {
		t.Fatal(err)
	}
	job := jobs.Job{ID: 17, Kind: "export", Scope: "individual", ActivityID: 1}
	if err := a.processExport(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	if err := a.worker.Finish(t.Context(), job, nil); err != nil {
		t.Fatal(err)
	}
	// Re-enabling storage must not make the uncommitted version downloadable.
	a.objects = objects
	data := s.get(t, "/admin/exports/17", 200)
	if !strings.Contains(exportContents(t, strings.NewReader(data), int64(len(data)))["作品清单.csv"], "作品名称") {
		t.Fatal("retried archive lacks a manifest")
	}
	a.cleanExports(t.Context())
	if body, err := objects.Get(t.Context(), "exports/interrupted.zip"); !errors.Is(err, os.ErrNotExist) {
		if body != nil {
			body.Close()
		}
		t.Fatalf("stale ZIP not removed: %v", err)
	}
	s.get(t, "/admin/exports/17", 200)
}

func TestUpgradeFromEightPreservesLocalExports(t *testing.T) {
	cfg := testConfig(t.TempDir())
	db, _, err := openStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DROP TABLE project_sessions; DROP TABLE export_objects; PRAGMA user_version=8;
 INSERT INTO jobs(id,kind,scope,activity_id,state) VALUES(17,'export','individual',1,'done')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := migrateWorks(t.Context(), cfg.DataDir, "inventory", nil, nil); err == nil || !strings.Contains(err.Error(), "works-oss upgrade") {
		t.Fatalf("v8 must be upgraded offline before inventory: %v", err)
	}
	dir := filepath.Join(cfg.DataDir, "exports")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "17.zip"), []byte("previous export"), 0600); err != nil {
		t.Fatal(err)
	}
	a, err := NewApp(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := migrateWorks(t.Context(), cfg.DataDir, "inventory", nil, nil); err != nil {
		t.Fatal(err)
	}
	a.objects = testWorkObjects(t)
	req := httptest.NewRequest(http.MethodGet, "/admin/exports/17", nil)
	req.SetPathValue("id", "17")
	w := httptest.NewRecorder()
	a.downloadExport(w, req)
	if w.Code != 200 || w.Body.String() != "previous export" {
		t.Fatalf("existing ZIP no longer downloadable after migration: %d", w.Code)
	}
}
