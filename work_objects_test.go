package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/credentials"
)

func testWorkObjects(t *testing.T) *workObjects {
	t.Helper()
	var mu sync.Mutex
	data := map[string][]byte{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		key := r.URL.Path
		switch r.Method {
		case "PUT":
			b, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(400)
				return
			}
			data[key] = b
		case "GET", "HEAD":
			b, ok := data[key]
			if !ok {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(404)
				io.WriteString(w, "<Error><Code>NoSuchKey</Code></Error>")
				return
			}
			w.Write(b)
		case "DELETE":
			delete(data, key)
			w.WriteHeader(204)
		default:
			w.WriteHeader(405)
		}
	}))
	t.Cleanup(srv.Close)
	client := oss.NewClient(oss.LoadDefaultConfig().WithRegion("cn-shanghai").WithUsePathStyle(true).WithEndpoint(srv.URL).WithAdditionalHeaders([]string{"content-length"}).WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "temporary")))
	return &workObjects{bucket: "test-media", public: client, internal: client, origin: srv.URL}
}

// Make both components different from the activity ID and the usual first session.
const testWorkRoot = "projects/000081/sessions/000007/"

func assignTestWorkSession(t *testing.T, a *App, kind string, id int64) {
	t.Helper()
	if _, err := a.db.Exec(`INSERT INTO projects(id,kind,title) VALUES(81,?,'研学项目')`, kind); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`UPDATE project_sessions SET project_id=81,session_no=7 WHERE kind=? AND activity_id=?`, kind, id); err != nil {
		t.Fatal(err)
	}
}

func TestWorkHLOriginalAndPreviewCopies(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	camp := hlDefaultCampaign(t, s.app)
	assignTestWorkSession(t, s.app, "hl", camp.ID)
	students := hlSeedRoster(t, s, camp.ID, 1)
	o := testWorkObjects(t)
	s.app.objects = o
	data := buildExifRotatedJPEG(t, 1600, 800, 1)
	code, receipt, _ := hlUploadMultipart(t, s.client, s.server.URL+"/m/"+students[0].Token+"/upload", map[string]string{"csrf": s.csrf, "request_id": randomID(), "batch_id": randomID(), "title": "课堂"}, "files", "work.jpg", data)
	if code != 200 {
		t.Fatalf("upload: %d", code)
	}
	id := int64(receipt["assets"].([]any)[0].(map[string]any)["ID"].(float64))
	item := awaitHLImage(t, s, camp.ID, id)
	if len(hlPreviewNames(item.PreviewFilename)) != 2 {
		t.Fatal("no preview")
	}
	if err := migrateWorks(t.Context(), s.app.cfg.DataDir, "verify", o); err != nil {
		t.Fatal(err)
	}
}
func TestWorkActivityNamespaces(t *testing.T) {
	s := newTestSite(t)
	s.seed(t, 1)
	assignTestWorkSession(t, s.app, "heart", 1)
	if _, err := s.app.db.Exec(`INSERT INTO activities(id,title,deadline,created_at) VALUES(45,'下一期','2099-11-19T23:59:59+08:00','');
 UPDATE project_sessions SET project_id=81,session_no=8 WHERE kind='heart' AND activity_id=45;
 INSERT INTO projects(id,kind,title) VALUES(83,'hl','红联');
 UPDATE project_sessions SET project_id=83,session_no=7 WHERE kind='hl' AND activity_id=1;
 INSERT INTO students(id,activity_id,class_name,name,token) VALUES(2,45,'一班','学生','next');
 INSERT INTO works(id,student_id,filename,original_name,preview_filename,title,created_at) VALUES
 (1,1,'same-small.jpg','照片.jpg','legacy.jpg','',''),(2,2,'same-small.jpg','照片.jpg','legacy.jpg','','')`); err != nil {
		t.Fatal(err)
	}
	o := testWorkObjects(t)
	s.app.objects = o
	ctx := t.Context()
	for _, name := range []string{"same-small.jpg", "legacy.jpg"} {
		if err := os.WriteFile(filepath.Join(s.app.cfg.DataDir, "uploads", name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	station, err := getHLStationByNo(ctx, s.app.db, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.app.db.Exec(`INSERT INTO hl_assets(id,campaign_id,scope,station_id,source,kind,filename,original_name,created_at)
 VALUES(1,1,'group',?,'student','image','same-small.jpg','照片.jpg','')`, station.ID); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.app.cfg.DataDir, "uploads", "hl", "same-small.jpg"), []byte("hl"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := migrateWorks(ctx, s.app.cfg.DataDir, "copy", o); err != nil {
		t.Fatal(err)
	}
	const next = "projects/000081/sessions/000008/"
	const other = "projects/000083/sessions/000007/"
	const original = "originals/same-small.jpg"
	const preview = "previews/legacy.jpg"
	signedMediaLocation(t, s, "GET", "/s/token-0/file/1", testWorkRoot+original)
	signedMediaLocation(t, s, "GET", "/s/next/file/2?size=preview", next+preview)
	s.post(t, "/s/token-0/work/1", url.Values{"action": {"delete"}, "work_version": {"same-small.jpg"}}, 303)
	for _, name := range []string{original, preview} {
		if body, err := o.get(ctx, testWorkRoot+name); !errors.Is(err, os.ErrNotExist) {
			if body != nil {
				body.Close()
			}
			t.Fatalf("deleted object %s still available: %v", name, err)
		}
	}
	if err := migrateWorks(ctx, s.app.cfg.DataDir, "verify", o); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{next + original: "same-small.jpg", next + preview: "legacy.jpg", other + original: "hl"} {
		r, err := o.get(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		r.Close()
		if err != nil || string(b) != want {
			t.Fatalf("another session's object changed: %s", key)
		}
	}
}

func TestWorkMissingSession(t *testing.T) {
	s := newTestSite(t)
	s.seed(t, 1)
	s.app.objects = testWorkObjects(t)
	if _, err := s.app.db.Exec(`INSERT INTO works(student_id,filename,original_name,title,created_at) VALUES(1,'a.png','照片.png','','');
 DELETE FROM project_sessions WHERE kind='heart' AND activity_id=1`); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.app.cfg.DataDir, "uploads", "a.png"), tinyPNG, 0600); err != nil {
		t.Fatal(err)
	}
	s.get(t, "/s/token-0/file/1", http.StatusServiceUnavailable)
	for _, mode := range []string{"inventory", "copy", "verify"} {
		if err := migrateWorks(t.Context(), s.app.cfg.DataDir, mode, s.app.objects); err == nil {
			t.Errorf("%s accepted an unmapped work", mode)
		}
	}
}

func TestWorkMigration(t *testing.T) {
	s := newTestSite(t)
	s.seed(t, 1)
	assignTestWorkSession(t, s.app, "heart", 1)
	dir := s.app.cfg.DataDir
	if _, err := s.app.db.Exec(`INSERT INTO works(student_id,filename,original_name,preview_filename,title,created_at) VALUES(1,'a.png','原件.png','b-small.jpg','','')`); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.png", "b-small.jpg", "b-large.jpg", "unused.txt"} {
		if err := os.WriteFile(filepath.Join(dir, "uploads", name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	o := testWorkObjects(t)
	ctx := t.Context()
	run := func(mode string) error { return migrateWorks(ctx, dir, mode, o) }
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
	if _, err := o.get(ctx, testWorkRoot+"originals/unused.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unreferenced data copied")
	}
	if err := o.put(ctx, testWorkRoot+"previews/b-large.jpg", strings.NewReader("bad"), 3); err != nil {
		t.Fatal(err)
	}
	if run("copy") == nil || run("verify") == nil {
		t.Fatal("conflicting object overwritten or accepted")
	}
	b, err := os.ReadFile(filepath.Join(dir, "uploads", "b-large.jpg"))
	if err != nil || string(b) != "b-large.jpg" {
		t.Fatal("original changed")
	}
}
func TestWorkObjectPolicy(t *testing.T) {
	t.Setenv("WORK_OSS_BUCKET", "noel-camp-maps")
	t.Setenv("WORK_OSS_ROLE", "role")
	if _, err := configuredObjects(); err == nil {
		t.Fatal("map bucket accepted")
	}
	t.Setenv("WORK_OSS_BUCKET", "test-works")
	o, err := configuredObjects()
	if err != nil {
		t.Fatal(err)
	}
	if o.origin != "https://test-works.oss-cn-shanghai.aliyuncs.com" {
		t.Fatal(o.origin)
	}
	t.Setenv("WORK_OSS_DOMAIN", "media.example.org")
	custom, err := configuredObjects()
	if err != nil || custom.origin != "https://media.example.org" {
		t.Fatal("custom domain unavailable")
	}
	t.Setenv("WORK_OSS_BUCKET", "")
	t.Setenv("WORK_OSS_ROLE", "")
	t.Setenv("WORK_OSS_DOMAIN", "")
	s := newTestSite(t)
	s.seed(t, 1)
	s.app.objects = o
	r := httptest.NewRecorder()
	s.app.ServeHTTP(r, httptest.NewRequest("GET", "/s/token-0", nil))
	if !strings.Contains(r.Body.String(), `data-oss-upload="1"`) || strings.Count(r.Header().Get("Content-Security-Policy"), o.origin) != 3 {
		t.Fatal("direct upload or media origin missing")
	}
}
