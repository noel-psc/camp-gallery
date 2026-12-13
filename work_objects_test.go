package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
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

func TestWorkHLOriginalAndPreviewCopies(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	camp := hlDefaultCampaign(t, s.app)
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
	o := testWorkObjects(t)
	ctx := t.Context()
	for _, key := range []string{workKey("heart", 1, "same.jpg"), workKey("hl", 1, "same.jpg"), workKey("heart", 2, "same.jpg")} {
		if err := o.put(ctx, key, strings.NewReader(key), int64(len(key))); err != nil {
			t.Fatal(err)
		}
	}
	if err := o.remove(ctx, workKey("heart", 1, "same.jpg")); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"activities/hl/000001/originals/same.jpg", "activities/a-thousand-years-on-paper/000002/originals/same.jpg"} {
		r, err := o.get(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		r.Close()
		if err != nil || string(b) != key {
			t.Fatal("other activity changed")
		}
	}
}
func TestWorkMigration(t *testing.T) {
	s := newTestSite(t)
	s.seed(t, 1)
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
	if _, err := o.get(ctx, "activities/a-thousand-years-on-paper/000001/originals/unused.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unreferenced data copied")
	}
	if err := o.put(ctx, "activities/a-thousand-years-on-paper/000001/previews/b-large.jpg", strings.NewReader("bad"), 3); err != nil {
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
