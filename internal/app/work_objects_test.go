package app

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/identity"
	"sweet-camp/internal/individual"
	"sweet-camp/internal/jobs"
)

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

func TestWorkCollaborativeOriginalAndPreviewCopies(t *testing.T) {
	s := newStudentSubmissionSite(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	assignTestWorkSession(t, s.app, "collaborative", camp.ID)
	students := collaborativeSeedRoster(t, s, camp.ID, 1)
	o := testWorkObjects(t)
	s.app.objects = o
	data := buildExifRotatedJPEG(t, 1600, 800, 1)
	code, receipt, _ := collaborativeUploadMultipart(t, s.client, s.server.URL+"/m/"+students[0].Token+"/upload", map[string]string{"csrf": s.csrf, "request_id": identity.Token(), "batch_id": identity.Token(), "title": "课堂"}, "files", "work.jpg", data)
	if code != 200 {
		t.Fatalf("upload: %d", code)
	}
	id := int64(receipt["assets"].([]any)[0].(map[string]any)["ID"].(float64))
	item := awaitCollaborativeImage(t, s, camp.ID, id)
	if len(collaborativePreviewNames(item.PreviewFilename)) != 2 {
		t.Fatal("no preview")
	}
	prefix := testWorkPrefix(t, s.app, "collaborative", camp.ID)
	for _, f := range workFiles(item.Filename, item.PreviewFilename) {
		if _, err := s.app.files.Stat(prefix.key(f)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected no local copy for %s in OSS mode: %v", f.name, err)
		}
		if size, err := o.Stat(t.Context(), prefix.key(f)); err != nil || size <= 0 {
			t.Fatalf("missing remote object %s: size=%d err=%v", f.name, size, err)
		}
	}
	if err := migrateWorks(t.Context(), s.app.cfg.DataDir, "verify", o, testWorkObjects(t)); err != nil {
		t.Fatal(err)
	}
	if err := s.app.processPreview(t.Context(), jobs.Job{Kind: "preview", Scope: "collaborative", ActivityID: camp.ID, ResourceID: id}); err != nil {
		t.Fatalf("idempotent preview rerun failed: %v", err)
	}
	rerun, err := collaborative.GetAsset(t.Context(), s.app.db, camp.ID, id)
	if err != nil || rerun.PreviewFilename != item.PreviewFilename {
		t.Fatalf("preview rerun changed filename: got %q want %q err=%v", rerun.PreviewFilename, item.PreviewFilename, err)
	}
}

func TestWorkOSSArticleReadAndExport(t *testing.T) {
	s := newTestSite(t)
	s.seed(t, 1)
	s.login(t)
	o := testWorkObjects(t)
	s.app.objects = o
	const article = "研学第一天的收获\n第二段正文"
	s.uploadArticle(t, "oss-article-1", article, nil, 200)
	works, err := individual.ListWorks(t.Context(), s.app.db, 1)
	if err != nil || len(works) != 1 {
		t.Fatalf("works=%d err=%v", len(works), err)
	}
	prefix := testWorkPrefix(t, s.app, "individual", 1)
	key := prefix.key(workFile{name: works[0].Filename})
	if _, err := s.app.files.Stat(key); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no local article copy: %v", err)
	}
	if size, err := o.Stat(t.Context(), key); err != nil || size != int64(len(article)) {
		t.Fatalf("article remote stat: size=%d err=%v", size, err)
	}
	if page := s.get(t, "/s/token-0", 200); !strings.Contains(page, "研学第一天的收获") {
		t.Fatal("student space did not render OSS article")
	}
	data := s.get(t, "/admin/export?activity=1", 200)
	archive, err := zip.NewReader(strings.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range archive.File {
		if strings.HasSuffix(entry.Name, ".txt") {
			f, err := entry.Open()
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(f)
			f.Close()
			if err != nil || string(got) != article {
				t.Fatalf("exported article mismatch: %q err=%v", got, err)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("exported ZIP missing OSS article")
	}
}

func TestWorkOSSPrune(t *testing.T) {
	s := newTestSite(t)
	s.seed(t, 1)
	s.login(t)
	assignTestWorkSession(t, s.app, "individual", 1)
	if _, err := s.app.db.Exec(`INSERT INTO works(student_id,filename,original_name,preview_filename,title,created_at)
 VALUES(1,'photo.png','原图.png','thumb-small.jpg','作品','')`); err != nil {
		t.Fatal(err)
	}
	for _, f := range workFiles("photo.png", "thumb-small.jpg") {
		key := workPrefix(testWorkRoot).key(f)
		if err := s.app.files.MkdirAll(filepath.Dir(key), 0700); err != nil {
			t.Fatal(err)
		}
		if err := s.app.files.WriteFile(key, tinyPNG, 0600); err != nil {
			t.Fatal(err)
		}
	}
	unused := testWorkRoot + "originals/unused.txt"
	if err := s.app.files.WriteFile(unused, []byte("keep-me"), 0600); err != nil {
		t.Fatal(err)
	}
	o := testWorkObjects(t)
	ctx := t.Context()
	dir := s.app.cfg.DataDir
	// Missing remote object must abort prune and keep local file intact.
	if err := migrateWorks(ctx, dir, "prune", o, nil, "works"); err == nil {
		t.Fatal("prune succeeded with missing remote objects")
	}
	origKey := testWorkRoot + "originals/photo.png"
	if _, err := s.app.files.Stat(origKey); err != nil {
		t.Fatalf("prune deleted unverified local original: %v", err)
	}
	if err := migrateWorks(ctx, dir, "copy", o, nil, "works"); err != nil {
		t.Fatal(err)
	}
	// Corrupted remote object must abort prune and keep local file intact.
	bad := bytes.Repeat([]byte{'x'}, len(tinyPNG))
	if err := o.Put(ctx, origKey, bytes.NewReader(bad), int64(len(bad))); err != nil {
		t.Fatal(err)
	}
	if err := migrateWorks(ctx, dir, "prune", o, nil, "works"); err == nil {
		t.Fatal("prune succeeded with mismatched remote object")
	}
	if _, err := s.app.files.Stat(origKey); err != nil {
		t.Fatalf("prune deleted local original despite remote mismatch: %v", err)
	}
	// Restore matching remote object, then prune and re-verify.
	if err := o.Put(ctx, origKey, bytes.NewReader(tinyPNG), int64(len(tinyPNG))); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"prune", "prune", "verify"} {
		if err := migrateWorks(ctx, dir, mode, o, nil, "works"); err != nil {
			t.Fatalf("%s failed: %v", mode, err)
		}
	}
	for _, f := range workFiles("photo.png", "thumb-small.jpg") {
		key := workPrefix(testWorkRoot).key(f)
		if _, err := s.app.files.Stat(key); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("pruned local file still present: %s (%v)", key, err)
		}
	}
	if _, err := s.app.files.Stat(testWorkRoot + "previews"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty previews directory not removed: %v", err)
	}
	if got, err := s.app.files.ReadFile(unused); err != nil || string(got) != "keep-me" {
		t.Fatalf("prune removed unreferenced file: %q err=%v", got, err)
	}
	s.app.objects = o
	data := s.get(t, "/admin/export?activity=1", 200)
	files := exportContents(t, strings.NewReader(data), int64(len(data)))
	if files["一班/000_学生0/1_原图.png"] != string(tinyPNG) {
		t.Fatal("export failed after pruning local copies")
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
	station, err := collaborative.GetStationByNo(ctx, s.app.db, 1, 1)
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
		if body, err := o.Get(ctx, testWorkRoot+name); !errors.Is(err, os.ErrNotExist) {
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
		r, err := o.Get(ctx, key)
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
