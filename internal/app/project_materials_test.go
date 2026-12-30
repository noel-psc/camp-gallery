package app

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"sweet-camp/internal/identity"
)

func materialsPath(t *testing.T, site *testSite, kind string) (int64, string) {
	t.Helper()
	var id int64
	if err := site.app.db.QueryRow(`SELECT project_id FROM project_sessions WHERE kind=? AND activity_id=1`, kind).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id, fmt.Sprintf("/admin/projects/%d/materials", id)
}

func sendMaterial(t *testing.T, site *testSite, path, csrf, category, name string, data []byte, status int) {
	t.Helper()
	code, _, body := collaborativeUploadMultipart(t, site.client, site.server.URL+path,
		map[string]string{"csrf": csrf, "category": category}, "file", name, data)
	if code != status {
		t.Fatalf("upload %s: %d, want %d: %s", name, code, status, body)
	}
}

func TestProjectMaterialsSharedBetweenSessionsOnly(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	s.seed(t, 1)
	project, path := materialsPath(t, s, "individual")
	_, other := materialsPath(t, s, "collaborative")
	if _, err := s.app.db.Exec(`INSERT INTO activities(title,deadline,created_at) SELECT title,deadline,created_at FROM activities WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.app.db.Exec(`UPDATE project_sessions SET project_id=?,session_no=2,school='第二期学校' WHERE kind='individual' AND activity_id=2`, project); err != nil {
		t.Fatal(err)
	}
	password := identity.Token()
	s.post(t, "/admin/team", url.Values{"action": {"create"}, "username": {"第二期助教"}, "password": {password}}, 303)
	s.post(t, "/admin/team", url.Values{"action": {"assistant"}, "username": {"第二期助教"}, "kind": {"individual"}, "activity_id": {"2"}}, 303)
	if _, err := s.app.db.Exec(`INSERT INTO teachers(username,password_hash) VALUES('第一期负责人','');
 INSERT INTO teacher_roles(teacher_id,kind,activity_id,role) SELECT id,'individual',1,'owner' FROM teachers WHERE username='第一期负责人'`); err != nil {
		t.Fatal(err)
	}
	sendMaterial(t, s, path, s.csrf, "map", "教学路线.png", tinyPNG, 303)
	sendMaterial(t, s, other, s.csrf, "teaching", "其他课程.png", tinyPNG, 303)
	if page := s.get(t, path, 200); !strings.Contains(page, "上传资料") || !strings.Contains(page, "确认撤下") || strings.Contains(page, "其他课程.png") {
		t.Fatal("administrator cannot manage just the selected project's files")
	}
	s.get(t, other+"/1", 404)
	s.post(t, other+"/1/remove", nil, 404)
	teacher := teamBrowser(t, s)
	teacher.get(t, path, 303)
	teacher.get(t, path+"/1", 303)
	teacher.post(t, "/admin/login", url.Values{"username": {"第二期助教"}, "password": {password}}, 303)
	page := teacher.get(t, path, 200)
	if !strings.Contains(page, "教学路线.png") || !strings.Contains(page, path+"/1") {
		t.Fatal("teacher assigned only to the second session cannot see shared files")
	}
	if !strings.Contains(page, fmt.Sprintf(`href="/admin/projects/%d"`, project)) {
		t.Fatal("shared files should lead back to the same project's authorized periods")
	}
	for _, forbidden := range []string{"上传资料", "确认撤下", "其他课程.png", "第二期学校", "第一期负责人", "学生0", "token-0"} {
		if strings.Contains(page, forbidden) {
			t.Errorf("unexpected material page content: %s", forbidden)
		}
	}
	if got := teacher.get(t, path+"/1", 200); !bytes.Equal([]byte(got), tinyPNG) {
		t.Fatal("downloaded map differs from the original")
	}
	teacher.get(t, path+"/2", 404)
	teacher.get(t, other, 404)
	teacher.get(t, other+"/2", 404)
	sendMaterial(t, teacher, path, teacher.csrf, "map", "路线.png", tinyPNG, 403)
	teacher.post(t, path+"/1/remove", nil, 403)
	s.post(t, "/admin/team", url.Values{"action": {"owner"}, "username": {"第二期助教"}, "kind": {"individual"}, "activity_id": {"2"}}, 303)
	teacher.get(t, path+"/1", 200)
	sendMaterial(t, teacher, path, teacher.csrf, "map", "路线.png", tinyPNG, 403)
	s.post(t, "/admin/team", url.Values{"action": {"remove"}, "username": {"第二期助教"}, "kind": {"individual"}, "activity_id": {"2"}}, 303)
	teacher.get(t, path, 404)
	teacher.get(t, path+"/1", 404)
	s.post(t, path+"/1/remove", nil, 303)
	s.get(t, path+"/1", 404)
	if page := s.get(t, path, 200); strings.Contains(page, "教学路线.png") {
		t.Fatal("withdrawn map still listed")
	}
}

func TestProjectMaterialsValidationAndAttachments(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	_, path := materialsPath(t, s, "individual")
	sendMaterial(t, s, path, "wrong", "map", "地图.png", tinyPNG, 403)
	sendMaterial(t, s, path, s.csrf, "unknown", "地图.png", tinyPNG, 400)
	sendMaterial(t, s, path, s.csrf, "map", "地图.geojson", []byte(`{"type":"other"}`), 400)
	sendMaterial(t, s, path, s.csrf, "teaching", "讲义.pdf", tinyPNG, 400)
	sendMaterial(t, s, path, s.csrf, "teaching", "讲义.html", tinyPNG, 400)
	sendMaterial(t, s, path, s.csrf, "teaching", "课件.pptx", []byte("PK\x03\x04"), 400)
	sendMaterial(t, s, path, s.csrf, "teaching", "空.png", nil, 400)
	s.app.cfg.MaxUploadBytes = 1 << 20
	sendMaterial(t, s, path, s.csrf, "map", "超大.png", append(tinyPNG[:len(tinyPNG):len(tinyPNG)], make([]byte, 1<<20)...), 413)
	geo := []byte(`{"type":"FeatureCollection","features":[]}`)
	sendMaterial(t, s, path, s.csrf, "map", "站点.geojson", geo, 303)
	doc := wordFixture(t, `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body/></w:document>`)
	sendMaterial(t, s, path, s.csrf, "teaching", "课程.docx", doc, 303)
	resp, err := s.client.Get(s.server.URL + path + "/1")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || !bytes.Equal(geo, body) || !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment;") || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("GeoJSON download should be a private attachment")
	}
	if got := s.get(t, path+"/2", 200); !bytes.Equal([]byte(got), doc) {
		t.Fatal("Word document changed")
	}
}

func TestProjectMaterialsMigrationRejectsOldSchema(t *testing.T) {
	s := newTestSite(t)
	if _, err := s.app.db.Exec(`DROP TABLE project_materials`); err != nil {
		t.Fatal(err)
	}
	if err := migrateSharedMaterials(t.Context(), s.app.db, s.app.cfg.DataDir, "inventory", nil); err == nil {
		t.Fatal("inventory must not silently skip missing shared material metadata")
	}
}

func TestProjectMaterialsMigrationScopes(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	s.seed(t, 1)
	project, path := materialsPath(t, s, "individual")
	sendMaterial(t, s, path, s.csrf, "teaching", "讲义.png", tinyPNG, 303)
	var name string
	if err := s.app.db.QueryRow(`SELECT filename FROM project_materials WHERE id=1`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	key := sharedMaterialKey(project, name)
	ctx, dir := t.Context(), s.app.cfg.DataDir
	private, public := testWorkObjects(t), testBucket(t, "test-media", "public-read")
	for _, scope := range []string{"unknown", "works", "all"} {
		if err := migrateWorks(ctx, dir, "copy", nil, private, scope); err == nil {
			t.Errorf("accepted invalid or unconfigured target %q", scope)
		}
	}
	if err := migrateWorks(ctx, dir, "copy", nil, public); err == nil {
		t.Fatal("accepted a public materials bucket")
	}
	// An unavailable work must not block a materials-only migration.
	if _, err := s.app.db.Exec(`INSERT INTO works(student_id,filename,original_name,title,created_at) VALUES(1,'photo.png','作品.png','','')`); err != nil {
		t.Fatal(err)
	}
	if err := migrateWorks(ctx, dir, "inventory", nil, nil, "materials"); err != nil {
		t.Fatal(err)
	}
	if err := migrateWorks(ctx, dir, "inventory", nil, nil); err == nil {
		t.Fatal("unscoped local inventory skipped unavailable works")
	}
	if err := migrateWorks(ctx, dir, "copy", public, private, "materials"); err != nil {
		t.Fatal(err)
	}
	if err := migrateWorks(ctx, dir, "verify", nil, private); err != nil {
		t.Fatal(err)
	}
	if _, err := public.Get(ctx, key); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("migration wrote to an unselected or public bucket")
	}
	// Equal-size corruption must not be silently replaced, even on a repeated copy.
	bad := bytes.Repeat([]byte{'x'}, len(tinyPNG))
	if err := private.Put(ctx, key, bytes.NewReader(bad), int64(len(bad))); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"copy", "verify"} {
		if err := migrateWorks(ctx, dir, mode, nil, private); err == nil {
			t.Fatalf("%s accepted altered material", mode)
		}
	}
	if got := s.get(t, path+"/1", 200); got != string(tinyPNG) {
		t.Fatal("local material was removed or altered")
	}
	if err := s.app.files.WriteFile(key, tinyPNG[:1], 0600); err != nil {
		t.Fatal(err)
	}
	if err := migrateWorks(ctx, dir, "inventory", nil, private); err == nil {
		t.Fatal("inventory did not detect truncated local material")
	}
	// Conversely, a corrupt material and a non-private materials bucket must not block works.
	prefix := testWorkPrefix(t, s.app, "individual", 1)
	if err := s.app.files.MkdirAll(string(prefix)+"originals", 0700); err != nil {
		t.Fatal(err)
	}
	workKey := prefix.key(workFile{name: "photo.png"})
	if err := s.app.files.WriteFile(workKey, tinyPNG, 0600); err != nil {
		t.Fatal(err)
	}
	if err := migrateWorks(ctx, dir, "copy", private, public, "all"); err == nil {
		t.Fatal("copy proceeded despite a non-private target")
	}
	if _, err := private.Get(ctx, workKey); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("copied before checking both target buckets")
	}
	for _, mode := range []string{"inventory", "copy", "verify"} {
		if err := migrateWorks(ctx, dir, mode, private, public, "works"); err != nil {
			t.Fatalf("%s did not isolate the selected works: %v", mode, err)
		}
	}
	if err := migrateWorks(ctx, dir, "verify", private, nil); err != nil {
		t.Fatal(err)
	}
}

func TestProjectMaterialsOnlyOSS(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	s.seed(t, 1)
	project, path := materialsPath(t, s, "individual")
	o := testWorkObjects(t)
	s.app.materials = o
	sendMaterial(t, s, path, s.csrf, "teaching", "讲义.png", tinyPNG, 303)
	var name string
	if err := s.app.db.QueryRow(`SELECT filename FROM project_materials WHERE id=1`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	key := sharedMaterialKey(project, name)
	if err := migrateWorks(t.Context(), s.app.cfg.DataDir, "verify", nil, o); err != nil {
		t.Fatal(err)
	}
	if q := signedMediaLocation(t, s, "GET", path+"/1", key); !strings.HasPrefix(q.Get("response-content-disposition"), "attachment") {
		t.Fatal("materials must be attachments")
	}
	signedMediaLocation(t, s, "HEAD", path+"/1", key)
	for _, page := range []string{path, "/s/token-0"} {
		resp, err := s.client.Get(s.server.URL + page)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		policy := resp.Header.Get("Content-Security-Policy")
		if err != nil || resp.StatusCode != 200 || bytes.Contains(body, []byte(`data-oss-upload="1"`)) {
			t.Fatalf("unexpected upload mode on %s", page)
		}
		if (page == path && !strings.Contains(policy, "connect-src 'self' "+o.Origin())) || (page != path && strings.Contains(policy, o.Origin())) {
			t.Fatalf("material origin not scoped to shared files: %s", policy)
		}
	}
	s.upload(t, "token-0", identity.Token(), "作品", "作品.png", tinyPNG, 200)
	if got := s.get(t, "/s/token-0/file/1", 200); got != string(tinyPNG) {
		t.Fatal("work no longer served locally")
	}
	s.post(t, path+"/1/remove", nil, 303)
	if _, err := o.Get(t.Context(), key); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("withdrawn material still stored remotely")
	}
	if _, err := s.app.files.Stat(key); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("withdrawn material still stored locally")
	}
}

func TestProjectMaterialsOSSAndMigration(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	project, path := materialsPath(t, s, "collaborative")
	workBucket := testWorkObjects(t)
	s.app.objects = workBucket
	sendMaterial(t, s, path, s.csrf, "map", "本地地图.png", tinyPNG, 303)
	if got := s.get(t, path+"/1", 200); got != string(tinyPNG) {
		t.Fatal("work bucket changed local material delivery")
	}
	ctx := t.Context()
	o := testBucket(t, "test-assets", "private")
	migrate := func(mode string) error {
		return migrateWorks(ctx, s.app.cfg.DataDir, mode, workBucket, o)
	}
	if err := migrate("inventory"); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(migrate("verify"), os.ErrNotExist) {
		t.Fatal("missing shared object was not detected")
	}
	for _, mode := range []string{"copy", "copy", "verify", "prune", "verify"} {
		if err := migrate(mode); err != nil {
			t.Fatal(err)
		}
	}
	s.app.materials = o
	sendMaterial(t, s, path, s.csrf, "teaching", "课件.png", tinyPNG, 303)
	for _, id := range []int{1, 2} {
		var name string
		if err := s.app.db.QueryRow(`SELECT filename FROM project_materials WHERE id=?`, id).Scan(&name); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(name, "课件") || strings.Contains(name, "地图") {
			t.Fatal("display name leaked into storage key")
		}
		key := fmt.Sprintf("projects/%06d/shared/%s", project, name)
		if _, err := s.app.files.Stat(key); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected no local copy for material %d in OSS mode: %v", id, err)
		}
		if _, err := workBucket.Get(ctx, key); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("material leaked into media bucket")
		}
		reader, err := o.Get(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(reader)
		reader.Close()
		if err != nil || !bytes.Equal(data, tinyPNG) {
			t.Fatal("shared object changed")
		}
		link := fmt.Sprintf("%s/%d", path, id)
		resp, err := s.client.Get(s.server.URL + link)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusTemporaryRedirect || !strings.HasPrefix(resp.Header.Get("Location"), o.Origin()+"/test-assets/"+key) {
			t.Fatal("download did not use the project's private object")
		}
		s.post(t, link+"/remove", nil, 303)
		s.get(t, link, 404)
		if _, err := o.Get(ctx, key); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("withdrawn object not removed")
		}
		if _, err := s.app.files.Stat(key); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("withdrawn local copy not removed")
		}
	}
}
