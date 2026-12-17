package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"sweet-camp/internal/config"
	"sweet-camp/internal/individual"
)

var tinyPNG, _ = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVQIHWP4z8DwHwAFgAI/ScLbtAAAAABJRU5ErkJggg==")
var csrfPattern = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

type testSite struct {
	app    *App
	server *httptest.Server
	client *http.Client
	csrf   string
}

func testConfig(dir string) config.Config {
	return config.Config{DataDir: dir, SecretKey: "test-secret", AdminPassword: "test-password", PublicBaseURL: "http://camp.example.test:8000", ActivityTitle: "旧研学营", DefaultDeadline: "2099-11-19T23:59:59+08:00", MaxUploadBytes: 8 << 20, MaxConcurrentUploads: 4, MaxQueuedUploads: 128, UploadTimeout: 30 * time.Second}
}
func newTestSite(t *testing.T) *testSite {
	t.Helper()
	return newTestSiteAt(t, t.TempDir())
}
func newTestSiteAt(t *testing.T, dir string) *testSite {
	t.Helper()
	app, err := NewApp(testConfig(dir), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })
	server := httptest.NewServer(app)
	t.Cleanup(server.Close)
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 15 * time.Second, CheckRedirect: func(r *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	site := &testSite{app: app, server: server, client: client}
	body := site.get(t, "/admin/login", 200)
	match := csrfPattern.FindStringSubmatch(body)
	if len(match) != 2 {
		t.Fatal("CSRF token not rendered")
	}
	site.csrf = match[1]
	return site
}
func (s *testSite) get(t *testing.T, path string, status int) string {
	t.Helper()
	response, err := s.client.Get(s.server.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != status {
		t.Fatalf("GET %s: %d, wanted %d: %s", path, response.StatusCode, status, body)
	}
	return string(body)
}
func (s *testSite) post(t *testing.T, path string, values url.Values, status int) string {
	t.Helper()
	if values == nil {
		values = url.Values{}
	}
	values.Set("csrf", s.csrf)
	response, err := s.client.PostForm(s.server.URL+path, values)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != status {
		t.Fatalf("POST %s: %d, wanted %d: %s", path, response.StatusCode, status, body)
	}
	return string(body)
}
func (s *testSite) login(t *testing.T) {
	t.Helper()
	s.post(t, "/admin/login", url.Values{"username": {"admin"}, "password": {"test-password"}}, 303)
}
func (s *testSite) seed(t *testing.T, n int) {
	t.Helper()
	tx, err := s.app.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for i := 0; i < n; i++ {
		if _, err := tx.Exec("INSERT INTO students (activity_id,class_name,name,student_number,token) VALUES (1,'一班',?,?,?)", fmt.Sprintf("学生%d", i), fmt.Sprintf("%03d", i), fmt.Sprintf("token-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}
func multipartBody(csrf, id, title, filename string, data []byte) ([]byte, string) {
	var buffer bytes.Buffer
	writer := multipart.NewWriter(&buffer)
	writer.WriteField("csrf", csrf)
	writer.WriteField("request_id", id)
	writer.WriteField("title", title)
	part, _ := writer.CreateFormFile("files", filename)
	part.Write(data)
	writer.Close()
	return buffer.Bytes(), writer.FormDataContentType()
}
func (s *testSite) upload(t *testing.T, token, id, title, filename string, data []byte, status int) string {
	t.Helper()
	body, typ := multipartBody(s.csrf, id, title, filename, data)
	request, _ := http.NewRequest("POST", s.server.URL+"/s/"+token, bytes.NewReader(body))
	request.Header.Set("Content-Type", typ)
	request.Header.Set("Accept", "application/json")
	request.Header.Set("X-Upload-ID", id)
	response, err := s.client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	output, _ := io.ReadAll(response.Body)
	if response.StatusCode != status {
		t.Fatalf("upload returned %d, wanted %d: %s", response.StatusCode, status, output)
	}
	return string(output)
}
func (s *testSite) workCount(t *testing.T) int {
	t.Helper()
	var count int
	if err := s.app.db.QueryRow("SELECT count(*) FROM works").Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}
func (s *testSite) assertClean(t *testing.T) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(s.app.cfg.DataDir, "uploads", ".staging"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("temporary files leaked: %v", entries)
	}
}

func TestLegacyMigrationKeepsTokensFilesAndCreatesBackup(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "uploads"), 0700)
	db, err := sql.Open("sqlite", filepath.Join(dir, "camp.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE students (id INTEGER PRIMARY KEY,class_name TEXT NOT NULL,name TEXT NOT NULL,token TEXT UNIQUE NOT NULL);CREATE TABLE works(id INTEGER PRIMARY KEY,student_id INTEGER NOT NULL,filename TEXT NOT NULL,original_name TEXT NOT NULL,title TEXT NOT NULL,created_at TEXT NOT NULL);INSERT INTO students VALUES(7,'旧一班','旧学生','original-printed-token');INSERT INTO works VALUES(9,7,'original.png','原图.png','旧作品','2026-11-13T10:00:00+08:00');`)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	os.WriteFile(filepath.Join(dir, "uploads", "original.png"), tinyPNG, 0600)
	cfg := testConfig(dir)
	app, err := NewApp(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	child, err := individual.GetStudent(context.Background(), app.db, "original-printed-token")
	if err != nil || child.ID != 7 || child.ActivityID != 1 || child.StudentNumber != "" {
		t.Fatalf("legacy student changed: %+v %v", child, err)
	}
	server := httptest.NewServer(app)
	response, err := http.Get(server.URL + "/s/original-printed-token/file/9")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if !bytes.Equal(data, tinyPNG) {
		t.Fatal("original work changed")
	}
	server.Close()
	app.Close()
	backups, _ := filepath.Glob(filepath.Join(dir, "backups", "*.sqlite3"))
	if len(backups) != 1 {
		t.Fatalf("expected migration backup, got %v", backups)
	}
	backup, _ := sql.Open("sqlite", backups[0])
	var tables int
	backup.QueryRow("SELECT count(*) FROM sqlite_master WHERE name='activities'").Scan(&tables)
	backup.Close()
	if tables != 0 {
		t.Fatal("backup should contain pre-migration schema")
	}
	app, err = NewApp(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	app.Close()
	backups, _ = filepath.Glob(filepath.Join(dir, "backups", "*.sqlite3"))
	if len(backups) != 1 {
		t.Fatal("migration is not idempotent")
	}
}
func TestPagesAndSecurity(t *testing.T) {
	s := newTestSite(t)
	s.seed(t, 1)
	s.get(t, "/", 200)
	s.get(t, "/healthz", 200)
	s.get(t, "/static/dist/personal.js", 200)
	s.get(t, "/admin", 303)
	body := s.get(t, "/s/token-0", 200)
	if !strings.Contains(body, `id="upload-form"`) || !strings.Contains(body, "学生0") {
		t.Fatal("missing upload UI or identity")
	}
	request, _ := http.NewRequest("POST", s.server.URL+"/admin", strings.NewReader("class_name=1&names=001+A"))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, _ := s.client.Do(request)
	response.Body.Close()
	if response.StatusCode != 303 {
		t.Fatal("admin not protected")
	}
	s.login(t)
	s.get(t, "/admin", 200)
	s.get(t, "/admin/activities", 200)
	request, _ = http.NewRequest("POST", s.server.URL+"/admin", strings.NewReader("class_name=1&names=001+A"))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, _ = s.client.Do(request)
	response.Body.Close()
	if response.StatusCode != 403 {
		t.Fatal("missing CSRF was accepted")
	}
	request, _ = http.NewRequest("POST", s.server.URL+"/admin", strings.NewReader(url.Values{"csrf": {s.csrf}, "class_name": {"一班"}, "names": {"001 A"}}.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Origin", "https://evil.example")
	response, _ = s.client.Do(request)
	response.Body.Close()
	if response.StatusCode != 403 {
		t.Fatal("cross-origin mutation was accepted")
	}
	s.get(t, "/admin/qr-zip?activity=1", 200)
	s.get(t, "/admin/qr/token-0", 200)
}
