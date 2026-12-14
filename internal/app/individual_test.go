package app

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"sweet-camp/internal/identity"
	"sweet-camp/internal/individual"
)

func TestRosterIsolationAndStableTokens(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	values := url.Values{"class_name": {"一班"}, "names": {"001 小明\n002,小红"}}
	s.post(t, "/admin?activity=1", values, 303)
	children, _ := individual.ListStudents(context.Background(), s.app.db, 1)
	token := children[0].Token
	s.post(t, "/admin?activity=1", values, 303)
	children, _ = individual.ListStudents(context.Background(), s.app.db, 1)
	if len(children) != 2 || children[0].Token != token {
		t.Fatal("reimport changed printed QR")
	}
	s.post(t, "/admin?activity=1", url.Values{"class_name": {"一班"}, "names": {"003 新同学\n001 其他人"}}, 400)
	children, _ = individual.ListStudents(context.Background(), s.app.db, 1)
	if len(children) != 2 {
		t.Fatal("failed import partially persisted")
	}
	s.post(t, "/admin/activities", url.Values{"title": {"下一期活动"}, "deadline": {"2099-12-01T12:00"}}, 303)
	s.post(t, "/admin?activity=2", url.Values{"class_name": {"一班"}, "names": {"001 新学生"}}, 303)
	newChildren, _ := individual.ListStudents(context.Background(), s.app.db, 2)
	if len(newChildren) != 1 || newChildren[0].Token == token {
		t.Fatal("activities share spaces")
	}
	s.get(t, "/s/"+token, 200)
}
func TestUploadIdempotencyAndEditing(t *testing.T) {
	s := newTestSite(t)
	s.seed(t, 2)
	id := identity.Token()
	s.upload(t, "token-0", id, "我的创作", "图片.png", tinyPNG, 200)
	s.upload(t, "token-0", id, "我的创作", "图片.png", tinyPNG, 200)
	if s.workCount(t) != 1 {
		t.Fatal("retry duplicated work")
	}
	s.upload(t, "token-0", id, "改了名称", "图片.png", tinyPNG, 409)
	if s.workCount(t) != 1 {
		t.Fatal("conflicting retry mutated work")
	}
	s.assertClean(t)
	view := s.get(t, "/s/token-0", 200)
	if strings.Contains(view, "id=\"upload-form\"") || !strings.Contains(view, "编辑作品") {
		t.Fatal("default must show gallery")
	}
	s.get(t, "/s/token-0?edit=1", 200)
	works, _ := individual.ListWorks(context.Background(), s.app.db, 1)
	idPath := fmt.Sprintf("/s/token-0/work/%d", works[0].ID)
	s.post(t, fmt.Sprintf("/s/token-1/work/%d", works[0].ID), url.Values{"action": {"delete"}}, 404)
	s.post(t, idPath, url.Values{"action": {"save"}, "title": {"新名称"}, "work_version": {works[0].Filename}}, 303)
	s.get(t, "/s/token-0", 200)
	request, _ := http.NewRequest("GET", s.server.URL+fmt.Sprintf("/s/token-0/file/%d", works[0].ID), nil)
	request.Header.Set("Range", "bytes=0-7")
	response, err := s.client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != 206 || !bytes.Equal(data, tinyPNG[:8]) {
		t.Fatal("video/image range requests unsupported")
	}
	s.post(t, idPath, url.Values{"action": {"delete"}, "work_version": {works[0].Filename}}, 303)
	if s.workCount(t) != 0 {
		t.Fatal("delete failed")
	}
	prefix := testWorkPrefix(t, s.app, "individual", 1)
	if _, err := s.app.files.Stat(prefix.key(workFile{name: works[0].Filename})); !os.IsNotExist(err) {
		t.Fatal("deleted file leaked")
	}
}
func TestUploadValidationCleanupAndLimits(t *testing.T) {
	s := newTestSite(t)
	s.seed(t, 1)
	s.upload(t, "token-0", identity.Token(), "", "假图片.png", []byte("<script>alert(1)</script>"), 400)
	s.upload(t, "token-0", identity.Token(), "", "程序.txt", tinyPNG, 400)
	csrf := s.csrf
	s.csrf = "invalid"
	s.upload(t, "token-0", identity.Token(), "", "图片.png", tinyPNG, 403)
	s.csrf = csrf
	big := append(append([]byte{}, tinyPNG...), make([]byte, 8<<20)...)
	s.upload(t, "token-0", identity.Token(), "", "大图.png", big, 413)
	if s.workCount(t) != 0 {
		t.Fatal("invalid uploads persisted")
	}
	s.assertClean(t)
	body, typ := multipartBody(s.csrf, identity.Token(), "", "图.png", tinyPNG)
	body = body[:len(body)-20]
	request, _ := http.NewRequest("POST", s.server.URL+"/s/token-0", bytes.NewReader(body))
	request.Header.Set("Content-Type", typ)
	request.Header.Set("Accept", "application/json")
	response, err := s.client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 400 {
		t.Fatal("truncated multipart accepted")
	}
	s.assertClean(t)
	s.app.cfg.MinFreeBytes = 1 << 62
	s.upload(t, "token-0", identity.Token(), "", "图.png", tinyPNG, 507)
	s.assertClean(t)
}
func TestDeadlineAndArchive(t *testing.T) {
	s := newTestSite(t)
	s.seed(t, 1)
	s.upload(t, "token-0", identity.Token(), "", "图.png", tinyPNG, 200)
	s.login(t)
	s.post(t, "/admin/activities/1", url.Values{"action": {"archive"}}, 303)
	s.upload(t, "token-0", identity.Token(), "", "图.png", tinyPNG, 403)
	page := s.get(t, "/s/token-0?edit=1", 200)
	if strings.Contains(page, "upload-form") {
		t.Fatal("archived activity permits editing")
	}
	s.post(t, "/admin/activities/1", url.Values{"action": {"restore"}}, 303)
	s.post(t, "/admin/activities/1", url.Values{"action": {"save"}, "title": {"旧活动"}, "deadline": {"2000-01-01T00:00"}}, 303)
	s.upload(t, "token-0", identity.Token(), "", "图.png", tinyPNG, 403)
	s.get(t, "/s/token-0", 200)
}
func TestExportOriginalBytesAndSafePaths(t *testing.T) {
	s := newTestSite(t)
	s.seed(t, 2)
	s.upload(t, "token-0", identity.Token(), "原始作品", "原图.png", tinyPNG, 200)
	s.login(t)
	s.app.db.Exec("UPDATE students SET class_name='../一班',name='../../名字' WHERE id=1")
	response, err := s.client.Get(s.server.URL + "/admin/export?activity=1")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatal(response.StatusCode, string(data))
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	photos := 0
	manifest := ""
	for _, entry := range archive.File {
		if strings.HasPrefix(entry.Name, "/") || strings.Contains(entry.Name, "/../") {
			t.Fatal("unsafe archive path")
		}
		file, _ := entry.Open()
		contents, _ := io.ReadAll(file)
		file.Close()
		if strings.HasSuffix(entry.Name, ".png") {
			photos++
			if !bytes.Equal(contents, tinyPNG) {
				t.Fatal("original bytes changed")
			}
		}
		if entry.Name == "作品清单.csv" {
			manifest = string(contents)
		}
	}
	if photos != 1 || !strings.Contains(manifest, "尚未上传") || !strings.Contains(manifest, "旧研学营") {
		t.Fatalf("incomplete export: %d %s", photos, manifest)
	}
}
