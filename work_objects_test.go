package main

import (
	"encoding/json"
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
	"time"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/credentials"
)

func TestWorkUploadMetadata(t *testing.T) {
	want := map[string]string{"clip.mov": "video/quicktime", "photo.jpg": "image/jpeg", "original.png": "image/png", "movie.mp4": "video/mp4", "report.docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document", "pack.zip": "application/zip"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := filepath.Base(r.URL.Path)
		if typ := r.Header.Get("Content-Type"); typ != want[name] {
			t.Errorf("%s uploaded with %q", name, typ)
		}
		io.Copy(io.Discard, r.Body)
	}))
	defer srv.Close()
	client := oss.NewClient(oss.LoadDefaultConfig().WithRegion("cn-shanghai").WithUsePathStyle(true).WithEndpoint(srv.URL).WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test")))
	o := workObjects{internal: client, bucket: "test-bucket"}
	for name := range want {
		if err := o.upload(t.Context(), name, strings.NewReader("body"), 4); err != nil {
			t.Fatal(err)
		}
	}
}
func testWorkObjects(t *testing.T) *workObjects {
	t.Helper()
	return testBucketACL(t, "private")
}

func testBucketACL(t *testing.T, grant string) *workObjects {
	t.Helper()
	var mu sync.Mutex
	data := map[string][]byte{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == "GET" && r.URL.Query().Has("acl") {
			w.Header().Set("Content-Type", "application/xml")
			io.WriteString(w, "<AccessControlPolicy><AccessControlList><Grant>"+grant+"</Grant></AccessControlList></AccessControlPolicy>")
			return
		}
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

func testWorkPrefix(t *testing.T, a *App, kind string, id int64) workPrefix {
	t.Helper()
	prefix, err := a.workPrefix(t.Context(), kind, id)
	if err != nil {
		t.Fatal(err)
	}
	return prefix
}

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

func TestWorkCollaborativeOriginalAndPreviewCopies(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	assignTestWorkSession(t, s.app, "collaborative", camp.ID)
	students := collaborativeSeedRoster(t, s, camp.ID, 1)
	o := testWorkObjects(t)
	s.app.objects = o
	data := buildExifRotatedJPEG(t, 1600, 800, 1)
	code, receipt, _ := collaborativeUploadMultipart(t, s.client, s.server.URL+"/m/"+students[0].Token+"/upload", map[string]string{"csrf": s.csrf, "request_id": randomID(), "batch_id": randomID(), "title": "课堂"}, "files", "work.jpg", data)
	if code != 200 {
		t.Fatalf("upload: %d", code)
	}
	id := int64(receipt["assets"].([]any)[0].(map[string]any)["ID"].(float64))
	item := awaitCollaborativeImage(t, s, camp.ID, id)
	if len(collaborativePreviewNames(item.PreviewFilename)) != 2 {
		t.Fatal("no preview")
	}
	if err := migrateWorks(t.Context(), s.app.cfg.DataDir, "verify", o, testWorkObjects(t)); err != nil {
		t.Fatal(err)
	}
}
func TestWorkActivityNamespaces(t *testing.T) {
	s := newTestSite(t)
	s.seed(t, 1)
	assignTestWorkSession(t, s.app, "individual", 1)
	if _, err := s.app.db.Exec(`INSERT INTO activities(id,title,deadline,created_at) VALUES(45,'下一期','2099-11-19T23:59:59+08:00','');
 UPDATE project_sessions SET project_id=81,session_no=8 WHERE kind='individual' AND activity_id=45;
 INSERT INTO projects(id,kind,title) VALUES(83,'individual','红联');
 UPDATE project_sessions SET project_id=83,session_no=7 WHERE kind='collaborative' AND activity_id=1;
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
	station, err := getCollaborativeStationByNo(ctx, s.app.db, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.app.db.Exec(`INSERT INTO group_assets(id,campaign_id,scope,station_id,source,kind,filename,original_name,created_at)
 VALUES(1,1,'group',?,'student','image','same-small.jpg','照片.jpg','')`, station.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.app.files.Mkdir("hl", 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.app.files.WriteFile("hl/same-small.jpg", []byte("collaborative"), 0600); err != nil {
		t.Fatal(err)
	}
	migrateTestVolume(t, s.app)
	if err := migrateWorks(ctx, s.app.cfg.DataDir, "copy", o, testWorkObjects(t)); err != nil {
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
		if _, err := s.app.files.Stat(testWorkRoot + name); !os.IsNotExist(err) {
			t.Fatalf("deleted local file %s still available: %v", name, err)
		}
		if body, err := o.get(ctx, testWorkRoot+name); !errors.Is(err, os.ErrNotExist) {
			if body != nil {
				body.Close()
			}
			t.Fatalf("deleted object %s still available: %v", name, err)
		}
	}
	if err := migrateWorks(ctx, s.app.cfg.DataDir, "verify", o, testWorkObjects(t)); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{next + original: "same-small.jpg", next + preview: "legacy.jpg", other + original: "collaborative"} {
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
 DELETE FROM project_sessions WHERE kind='individual' AND activity_id=1`); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.app.cfg.DataDir, "uploads", "a.png"), tinyPNG, 0600); err != nil {
		t.Fatal(err)
	}
	s.get(t, "/s/token-0/file/1", http.StatusServiceUnavailable)
	for _, mode := range []string{"inventory", "copy", "verify"} {
		if err := migrateWorks(t.Context(), s.app.cfg.DataDir, mode, s.app.objects, testWorkObjects(t)); err == nil {
			t.Errorf("%s accepted an unmapped work", mode)
		}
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
	if _, err := o.get(ctx, testWorkRoot+"originals/unused.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unreferenced data copied")
	}
	if err := o.put(ctx, testWorkRoot+"previews/b-large.jpg", strings.NewReader("bad"), 3); err != nil {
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
	name := randomID() + ".png"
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
		orphan := randomID() + ".png"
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
	name := randomID() + ".png"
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

func clearObjectEnv(t *testing.T) {
	t.Helper()
	for _, prefix := range []string{"WORK", "ASSET", "MAP"} {
		for _, field := range []string{"BUCKET", "ROLE", "DOMAIN"} {
			t.Setenv(prefix+"_OSS_"+field, "")
		}
	}
}

func TestWorkObjectModes(t *testing.T) {
	clearObjectEnv(t)
	for _, tc := range []struct {
		name, work, role, asset, assetRole string
		invalid                            bool
	}{
		{"local", "", "", "", "", false},
		{"works", "camp-work", "teacher", "", "", false},
		{"materials", "", "", "camp-asset", "teacher", false},
		{"materials shared role", "", "teacher", "camp-asset", "", false},
		{"separate roles", "camp-work", "student", "camp-asset", "teacher", false},
		{"no work role", "camp-work", "", "camp-asset", "teacher", true},
		{"no material role", "", "", "camp-asset", "", true},
		{"orphan work role", "", "student", "", "", true},
		{"orphan material role", "camp-work", "student", "", "teacher", true},
		{"bad material bucket", "camp-work", "student", "bad/path", "teacher", true},
		{"bad work bucket", "-work", "student", "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("WORK_OSS_BUCKET", tc.work)
			t.Setenv("WORK_OSS_ROLE", tc.role)
			t.Setenv("ASSET_OSS_BUCKET", tc.asset)
			t.Setenv("ASSET_OSS_ROLE", tc.assetRole)
			works, materials, err := configuredObjects()
			if (err != nil) != tc.invalid {
				t.Fatalf("unexpected configuration result: %v", err)
			}
			if !tc.invalid && ((works != nil) != (tc.work != "") || (materials != nil) != (tc.asset != "")) {
				t.Fatal("enabled the wrong storage backend")
			}
		})
	}
	for _, prefix := range []string{"WORK", "ASSET"} {
		t.Run(prefix+" domain", func(t *testing.T) {
			t.Setenv(prefix+"_OSS_DOMAIN", "assets.example.org")
			if _, _, err := configuredObjects(); err == nil {
				t.Fatal("domain without bucket was ignored")
			}
			t.Setenv(prefix+"_OSS_BUCKET", "camp-files")
			t.Setenv(prefix+"_OSS_ROLE", "teacher")
			t.Setenv(prefix+"_OSS_DOMAIN", "https://assets.example.org/files")
			if _, _, err := configuredObjects(); err == nil {
				t.Fatal("invalid domain was ignored")
			}
		})
	}
}

func TestWorkObjectMapIsolation(t *testing.T) {
	clearObjectEnv(t)
	t.Setenv("ASSET_OSS_BUCKET", "course-files")
	t.Setenv("ASSET_OSS_DOMAIN", "course.example.org")
	t.Setenv("ASSET_OSS_ROLE", "teaching")
	t.Setenv("MAP_OSS_BUCKET", "course-files")
	t.Setenv("MAP_OSS_DOMAIN", "course.example.org")
	t.Setenv("WORK_OSS_BUCKET", "student-work")
	t.Setenv("WORK_OSS_ROLE", "students")
	if _, _, err := configuredObjects(); err != nil || tileRole() != "teaching" {
		t.Fatalf("tiles cannot use the shared course bucket: %v", err)
	}
	t.Setenv("MAP_OSS_ROLE", "tiles")
	if tileRole() != "tiles" {
		t.Fatal("explicit tile role overridden")
	}
	t.Setenv("MAP_OSS_DOMAIN", "tiles.example.org")
	t.Setenv("WORK_OSS_DOMAIN", "tiles.example.org")
	if _, _, err := configuredObjects(); err == nil {
		t.Fatal("shared tile and work origins accepted")
	}
	t.Setenv("WORK_OSS_DOMAIN", "")
	t.Setenv("MAP_OSS_BUCKET", "student-work")
	if _, _, err := configuredObjects(); err == nil {
		t.Fatal("shared tile and work buckets accepted")
	}
}

func TestWorkObjectPolicy(t *testing.T) {
	clearObjectEnv(t)
	t.Setenv("WORK_OSS_BUCKET", "noel-camp-maps")
	t.Setenv("WORK_OSS_ROLE", "role")
	t.Setenv("ASSET_OSS_BUCKET", "test-assets")
	if _, _, err := configuredObjects(); err == nil {
		t.Fatal("map bucket accepted")
	}
	t.Setenv("WORK_OSS_BUCKET", "test-works")
	t.Setenv("ASSET_OSS_BUCKET", "test-works")
	if _, _, err := configuredObjects(); err == nil {
		t.Fatal("shared bucket accepted")
	}
	t.Setenv("ASSET_OSS_BUCKET", "test-assets")
	o, _, err := configuredObjects()
	if err != nil {
		t.Fatal(err)
	}
	if o.origin != "https://test-works.oss-cn-shanghai.aliyuncs.com" {
		t.Fatal(o.origin)
	}
	t.Setenv("WORK_OSS_DOMAIN", "media.example.org")
	t.Setenv("ASSET_OSS_DOMAIN", "media.example.org")
	if _, _, err := configuredObjects(); err == nil {
		t.Fatal("shared domain accepted")
	}
	t.Setenv("ASSET_OSS_DOMAIN", "assets.example.org")
	custom, assets, err := configuredObjects()
	if err != nil || assets.origin != "https://assets.example.org" || custom.origin != "https://media.example.org" {
		t.Fatal("custom domain unavailable")
	}
	t.Setenv("WORK_OSS_BUCKET", "")
	t.Setenv("WORK_OSS_ROLE", "")
	t.Setenv("ASSET_OSS_DOMAIN", "")
	t.Setenv("ASSET_OSS_BUCKET", "")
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
