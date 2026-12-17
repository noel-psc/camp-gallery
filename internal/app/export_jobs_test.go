package app

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sweet-camp/internal/identity"
	"sweet-camp/internal/jobs"
)

func waitExportDone(t *testing.T, a *App, id int64) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		var state, message string
		if err := a.db.QueryRow(`SELECT state,last_error FROM jobs WHERE id=?`, id).Scan(&state, &message); err != nil {
			t.Fatal(err)
		}
		if state == "done" {
			return
		}
		if state == "failed" || time.Now().After(deadline) {
			t.Fatalf("export %d: %s (%s)", id, state, message)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func submitTestExport(t *testing.T, s *testSite, query string) int64 {
	t.Helper()
	resp, err := s.client.PostForm(s.server.URL+"/admin/exports?"+query, url.Values{"csrf": {s.csrf}})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var id int64
	if _, err := fmt.Sscanf(resp.Header.Get("Location"), "/admin/exports#export-%d", &id); err != nil || resp.StatusCode != 303 {
		t.Fatalf("submit %s: %d %q", query, resp.StatusCode, resp.Header.Get("Location"))
	}
	return id
}

func TestQueuedExportsDownloadAndExpiry(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	s.seed(t, 1)
	s.upload(t, "token-0", identity.Token(), "个人作品", "原件.png", tinyPNG, 200)
	var individual, group int64
	func() {
		s.app.exportSlots <- struct{}{}
		defer func() { <-s.app.exportSlots }()
		individual = submitTestExport(t, s, "activity=1")
		group = submitTestExport(t, s, "campaign=1")
		if group == individual || submitTestExport(t, s, "activity=1") != individual {
			t.Fatal("pending requests must be coalesced only within one period and scope")
		}
		s.get(t, fmt.Sprintf("/admin/exports/%d", individual), 409)
		if page := s.get(t, "/admin/sessions/individual/1?view=export", 200); !strings.Contains(page, "刷新进度") || strings.Contains(page, "下载 ZIP") {
			t.Fatal("desk did not expose progress for the pending archive")
		}
		pending := s.get(t, "/admin/exports", 200)
		if !strings.Contains(pending, "等待打包") || strings.Contains(pending, "下载 ZIP") {
			t.Fatal("unfinished archive is downloadable or absent from the queue")
		}
	}()
	for _, id := range []int64{individual, group} {
		waitExportDone(t, s.app, id)
	}
	page := s.get(t, "/admin/exports", 200)
	for _, link := range []string{fmt.Sprintf("/admin/exports/%d", individual), fmt.Sprintf("/admin/exports/%d", group)} {
		if !strings.Contains(page, `href="`+link+`"`) {
			t.Fatalf("missing completed file: %s", link)
		}
	}
	path := fmt.Sprintf("/admin/exports/%d", individual)
	const desk = "/admin/sessions/individual/1"
	if page := s.get(t, desk, 200); !strings.Contains(page, `href="`+path+`"`) || strings.Contains(page, fmt.Sprintf(`href="/admin/exports/%d"`, group)) {
		t.Fatal("desk must link only to this period's completed file")
	}
	data := s.get(t, path, 200)
	archive, err := zip.NewReader(strings.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var original []byte
	for _, file := range archive.File {
		if strings.HasSuffix(file.Name, "原件.png") {
			f, err := file.Open()
			if err != nil {
				t.Fatal(err)
			}
			original, err = io.ReadAll(f)
			f.Close()
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if !bytes.Equal(original, tinyPNG) {
		t.Fatal("queued archive did not preserve the original")
	}
	req, err := http.NewRequest(http.MethodGet, s.server.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Range", "bytes=5-24")
	resp, err := s.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	part, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != 206 || string(part) != data[5:25] || resp.Header.Get("Content-Range") != fmt.Sprintf("bytes 5-24/%d", len(data)) {
		t.Fatalf("resume: %d %v %v", resp.StatusCode, resp.Header, err)
	}
	if _, err := s.app.db.Exec(`UPDATE jobs SET updated_at=unixepoch()-86400 WHERE id=?`, individual); err != nil {
		t.Fatal(err)
	}
	s.get(t, path, 410)
	if page := s.get(t, desk+"?view=export", 200); !strings.Contains(page, "已过期") || strings.Contains(page, "下载 ZIP") || !strings.Contains(page, "重新导出") {
		t.Fatal("desk offered an expired file or no way to regenerate it")
	}
	s.app.cleanExports(t.Context())
	if _, err := os.Stat(s.app.exportPath(individual)); !os.IsNotExist(err) {
		t.Fatalf("expired ZIP not removed: %v", err)
	}
	if !strings.Contains(s.get(t, "/admin/exports", 200), "重新导出") {
		t.Fatal("expired export cannot be regenerated")
	}
	s.get(t, fmt.Sprintf("/admin/exports/%d", group), 200)
}

func TestQueuedExportOwnerAndRequester(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	password := identity.Token()
	s.post(t, "/admin/team", url.Values{"action": {"create"}, "username": {"River"}, "password": {password}}, 303)
	s.post(t, "/admin/team", url.Values{"action": {"owner"}, "kind": {"collaborative"}, "activity_id": {"1"}, "username": {"River"}}, 303)
	teacher := teamBrowser(t, s)
	teacher.post(t, "/admin/login", url.Values{"username": {"River"}, "password": {password}}, 303)
	teacher.post(t, "/admin/exports?activity=1", nil, 403)
	teacher.post(t, "/admin/exports?campaign=2", nil, 403)
	teacher.post(t, "/admin/exports?campaign=1&activity=1", nil, 400)
	teacher.post(t, "/admin/exports", nil, 400)
	adminJob := submitTestExport(t, s, "campaign=1")
	teacherJob := submitTestExport(t, teacher, "campaign=1")
	waitExportDone(t, s.app, adminJob)
	waitExportDone(t, s.app, teacherJob)
	adminURL := fmt.Sprintf("/admin/exports/%d", adminJob)
	teacherURL := fmt.Sprintf("/admin/exports/%d", teacherJob)
	teacher.get(t, adminURL, 404)
	s.get(t, teacherURL, 404)
	teacher.get(t, teacherURL, 200)
	const status = "/admin/sessions/collaborative/1?view=export"
	if page := teacher.get(t, status, 200); strings.Contains(page, `href="`+adminURL+`"`) || !strings.Contains(page, `href="`+teacherURL+`"`) {
		t.Fatal("desk mixed two requesters' archives")
	}
	if page := teacher.get(t, "/admin/exports", 200); strings.Contains(page, `href="`+adminURL+`"`) || !strings.Contains(page, `href="`+teacherURL+`"`) {
		t.Fatal("center mixed two requesters' archives")
	}
	readProgress := func(path string, dst any) {
		t.Helper()
		req, err := http.NewRequest("GET", teacher.server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Accept", "application/json")
		resp, err := teacher.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("expected private progress response: %d", resp.StatusCode)
		}
		decoder := json.NewDecoder(resp.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(dst); err != nil {
			t.Fatal(err)
		}
	}
	var desk exportEntry
	var center exportsPage
	readProgress(status, &desk)
	readProgress("/admin/exports", &center)
	if desk.ID != teacherJob || desk.State != "done" || len(center.Entries) != 1 || center.Entries[0] != desk || center.Pending {
		t.Fatal("progress must identify only the requesting teacher's completed archive")
	}
	// Retain ownership of the other activity with the same numeric ID.
	if _, err := s.app.db.Exec(`UPDATE teacher_roles SET kind='individual' WHERE kind='collaborative'`); err != nil {
		t.Fatal(err)
	}
	teacher.get(t, teacherURL, 404)
	teacher.get(t, status, 403)
	if strings.Contains(teacher.get(t, "/admin/exports", 200), "小组研学 #") {
		t.Fatal("handover did not remove previous owner's download")
	}
	readProgress("/admin/exports", &center)
	if center.Entries == nil || len(center.Entries) != 0 {
		t.Fatal("revoked export must disappear from live progress")
	}
	var requester int64
	if err := s.app.db.QueryRow(`SELECT teacher_id FROM jobs WHERE id=?`, teacherJob).Scan(&requester); err != nil {
		t.Fatal(err)
	}
	if err := s.app.processExport(t.Context(), jobs.Job{ID: teacherJob, Scope: "collaborative", ActivityID: 1, TeacherID: requester}); err == nil {
		t.Fatal("worker regenerated an archive for a revoked owner")
	}
}

func TestQueuedExportRateAndCSRF(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	valid := s.csrf
	s.csrf = "invalid"
	s.post(t, "/admin/exports?activity=1", nil, 403)
	s.csrf = valid
	for range 6 {
		if _, err := s.app.db.Exec(`INSERT INTO jobs(kind,scope,activity_id,state) VALUES('export','individual',1,'failed')`); err != nil {
			t.Fatal(err)
		}
	}
	if page := s.get(t, "/admin/sessions/individual/1", 200); !strings.Contains(page, "打包失败") || !strings.Contains(page, "重新导出") {
		t.Fatal("failed export missing retry on desk")
	}
	s.post(t, "/admin/exports?campaign=1", nil, 429)
}

func TestQueuedExportInterruptedAndRetried(t *testing.T) {
	cfg := testConfig(t.TempDir())
	db, _, err := openStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO jobs(id,kind,scope,activity_id,state) VALUES(17,'export','individual',1,'running')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(cfg.DataDir, "exports")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".export-123.part", "17.zip"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("interrupted"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	a, err := NewApp(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	waitExportDone(t, a, 17)
	archive, err := zip.OpenReader(a.exportPath(17))
	if err != nil {
		t.Fatal(err)
	}
	archive.Close()
	completed, err := os.ReadFile(a.exportPath(17))
	if err != nil {
		t.Fatal(err)
	}
	a.cfg.MinFreeBytes = 1 << 62
	if err := a.processExport(t.Context(), jobs.Job{ID: 17, Scope: "individual", ActivityID: 1}); err == nil {
		t.Fatal("disk reserve ignored")
	}
	after, err := os.ReadFile(a.exportPath(17))
	if err != nil || !bytes.Equal(completed, after) {
		t.Fatalf("failed retry replaced a completed archive: %v", err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 || files[0].Name() != "17.zip" {
		t.Fatalf("interrupted export left partial files: %v %v", files, err)
	}
}
