package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/identity"
	"sweet-camp/internal/individual"
)

type chunkClient struct {
	*testSite
	path, key, id string
}

func (c chunkClient) post(t *testing.T, op string, offset int, data []byte, want int) map[string]any {
	t.Helper()
	path, query, _ := strings.Cut(c.path, "?")
	u := c.server.URL + path + "/chunks/" + op
	if query != "" {
		u += "?" + query
	}
	r, err := http.NewRequest("POST", u, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Accept", "application/json")
	r.Header.Set("X-CSRF-Token", c.csrf)
	r.Header.Set("X-Upload-Key", c.key)
	r.Header.Set("X-Upload-ID", c.id)
	r.Header.Set("X-Upload-Offset", fmt.Sprint(offset))
	resp, err := c.client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	var result map[string]any
	if err != nil || resp.StatusCode != want || json.Unmarshal(body, &result) != nil || result["ok"] != (want == 200) {
		t.Fatalf("%s: want %d, got %d %s (%v)", op, want, resp.StatusCode, body, err)
	}
	return result
}

func chunkList(data []byte, files ...chunkFile) []byte {
	m := chunkManifest{Files: files}
	for len(data) != 0 {
		n := min(chunkBytes, len(data))
		m.Hashes = append(m.Hashes, fmt.Sprintf("%x", sha256.Sum256(data[:n])))
		data = data[n:]
	}
	raw, _ := json.Marshal(m)
	return raw
}

func (c *chunkClient) status(t *testing.T, manifest []byte, offset int) string {
	t.Helper()
	result := c.post(t, "status", 0, manifest, 200)
	if result["offset"] != float64(offset) {
		t.Fatalf("resume offset = %v, want %d", result["offset"], offset)
	}
	c.key = result["key"].(string)
	return filepath.Join(c.app.chunks.root(), result["session"].(string))
}

func TestChunksIndividualResumeMultipleFiles(t *testing.T) {
	s := newTestSite(t)
	s.seed(t, 2)
	c := chunkClient{testSite: s, path: "/s/token-0", id: identity.Token()}
	data := make([]byte, chunkBytes+128)
	copy(data, tinyPNG)
	copy(data[chunkBytes-8:], buildMinimalMP4())
	manifest := chunkList(data, chunkFile{"照片.png", chunkBytes - 8}, chunkFile{"片段.mp4", 136})
	dir := c.status(t, manifest, 0)
	c.post(t, "part", 0, data[:chunkBytes], 200)
	c.post(t, "finish", 0, []byte(`{}`), 409)
	c.post(t, "part", 0, data[:chunkBytes], 409)
	c.post(t, "part", chunkBytes, data[chunkBytes+1:], 400)
	c.post(t, "part", chunkBytes, make([]byte, 128), 400)
	other := c
	other.path = "/s/token-1"
	other.post(t, "part", chunkBytes, data[chunkBytes:], 409)
	other.status(t, manifest, 0)
	if s.workCount(t) != 0 {
		t.Fatal("partial upload published works")
	}
	// Simulate the on-disk tail left by process exit during the second write.
	if err := os.Truncate(filepath.Join(dir, "data"), chunkBytes+17); err != nil {
		t.Fatal(err)
	}
	// A fresh page supplies a new request ID, not a new content identity.
	c.id = identity.Token()
	c.status(t, manifest, chunkBytes)
	c.post(t, "part", chunkBytes, data[chunkBytes:], 200)
	c.status(t, manifest, len(data))
	fields := []byte(`{"title":"课堂记录","article":"第一天"}`)
	c.post(t, "finish", 0, fields, 200)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("successful upload left a spool: %v", err)
	}
	works, err := individual.ListWorks(context.Background(), s.app.db, 1)
	if err != nil || len(works) != 3 {
		t.Fatalf("published works = %d, err = %v", len(works), err)
	}
	prefix := testWorkPrefix(t, s.app, "individual", 1)
	for _, work := range works {
		if work.Title != "课堂记录" {
			t.Fatalf("lost title %q", work.Title)
		}
		if work.IsArticle() {
			if s.app.articleText(t.Context(), prefix, work) != "第一天" {
				t.Fatal("lost article")
			}
			continue
		}
		want := map[string][]byte{"照片.png": data[:chunkBytes-8], "片段.mp4": data[chunkBytes-8:]}[work.OriginalName]
		got, err := s.app.files.ReadFile(prefix.key(workFile{name: work.Filename}))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("changed file bytes for %s: %v", work.OriginalName, err)
		}
	}
	// A lost final receipt must not turn a retry into a second submission.
	c.status(t, manifest, 0)
	c.post(t, "part", 0, data[:chunkBytes], 200)
	c.post(t, "part", chunkBytes, data[chunkBytes:], 200)
	c.post(t, "finish", 0, fields, 200)
	if s.workCount(t) != 3 {
		t.Fatal("retry duplicated saved works")
	}
}

func (c chunkClient) putStaged(t *testing.T, offset int, data []byte) string {
	t.Helper()
	signed := c.post(t, "sign", offset, nil, 200)["url"].(string)
	r, err := http.NewRequest("PUT", signed, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	_, name, ok := strings.Cut(r.URL.Path, "/staging/")
	if !strings.Contains(r.URL.Query().Get("x-oss-additional-headers"), "content-length") {
		t.Fatal("upload signature must bind length")
	}
	if !ok || !chunkDigest.MatchString(name) || strings.Contains(signed, c.csrf) || strings.Contains(signed, c.key) {
		t.Fatal("expected an opaque staging URL with no application credentials")
	}
	r.Header.Set("Content-Type", "application/octet-stream")
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		t.Fatalf("staging PUT returned %d", resp.StatusCode)
	}
	return "staging/" + name
}

func TestChunksDirectResume(t *testing.T) {
	s := newTestSite(t)
	s.app.objects = testWorkObjects(t)
	s.seed(t, 2)
	c := chunkClient{testSite: s, path: "/s/token-0", id: identity.Token()}
	data := make([]byte, chunkBytes+1)
	copy(data, tinyPNG)
	data[chunkBytes] = 42
	manifest := chunkList(data, chunkFile{"合影.png", int64(len(data))})
	status := c.post(t, "status", 0, manifest, 200)
	if status["direct"] != true || status["offset"] != float64(0) {
		t.Fatal("missing initial direct upload state")
	}
	c.key = status["key"].(string)
	c.post(t, "sign", chunkBytes, nil, 409)
	c.post(t, "confirm", 0, nil, 409)
	first := c.putStaged(t, 0, data[:chunkBytes])
	other := c
	other.path = "/s/token-1"
	other.post(t, "sign", 0, nil, 409)
	other.post(t, "confirm", 0, nil, 409)
	c.post(t, "finish", 0, []byte(`{}`), 409)
	c.post(t, "confirm", 0, nil, 200)
	if body, err := s.app.objects.Get(context.Background(), first); !errors.Is(err, os.ErrNotExist) {
		if body != nil {
			body.Close()
		}
		t.Fatalf("staging cleanup: %v", err)
	}
	// A lost acknowledgement must not append the same bytes twice.
	c.post(t, "confirm", 0, nil, 409)
	c.status(t, manifest, chunkBytes)
	if c.putStaged(t, chunkBytes, data[chunkBytes:]) == first {
		t.Fatal("different offsets shared a staging key")
	}
	c.post(t, "confirm", chunkBytes, nil, 200)
	c.status(t, manifest, len(data))
	if s.workCount(t) != 0 {
		t.Fatal("confirmation published a work without finish")
	}
	c.post(t, "finish", 0, []byte(`{"title":"活动合影"}`), 200)
	works, err := individual.ListWorks(context.Background(), s.app.db, 1)
	if err != nil || len(works) != 1 || works[0].Title != "活动合影" {
		t.Fatalf("published works = %d, err = %v", len(works), err)
	}
	prefix := testWorkPrefix(t, s.app, "individual", 1)
	key := prefix.key(workFile{name: works[0].Filename})
	if _, err := s.app.files.Stat(key); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no local original copy in OSS mode, got %v", err)
	}
	body, err := s.app.objects.Get(t.Context(), key)
	if err != nil {
		t.Fatalf("missing remote original: %v", err)
	}
	got, err := io.ReadAll(body)
	body.Close()
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("stored bytes differ after resume: %v", err)
	}
}

func TestChunksDirectSmallFileIntegrity(t *testing.T) {
	s := newTestSite(t)
	s.app.objects = testWorkObjects(t)
	s.seed(t, 1)
	c := chunkClient{testSite: s, path: "/s/token-0", id: identity.Token()}
	manifest := chunkList(tinyPNG, chunkFile{"课堂.png", int64(len(tinyPNG))})
	c.status(t, manifest, 0)
	for _, bad := range [][]byte{tinyPNG[1:], make([]byte, len(tinyPNG)), append(bytes.Clone(tinyPNG), 0)} {
		c.putStaged(t, 0, bad)
		c.post(t, "confirm", 0, nil, 400)
		c.status(t, manifest, 0)
		c.post(t, "confirm", 0, nil, 409)
		c.post(t, "finish", 0, []byte(`{}`), 409)
	}
	c.putStaged(t, 0, tinyPNG)
	c.post(t, "confirm", 0, nil, 200)
	c.post(t, "finish", 0, []byte(`{}`), 200)
	if s.workCount(t) != 1 {
		t.Fatal("small direct upload did not publish exactly once")
	}
}

func TestChunksCollaborativeStudentTeacherIsolation(t *testing.T) {
	s := newStudentSubmissionSite(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	students := collaborativeSeedRoster(t, s, camp.ID, 2)
	data := buildMinimalMP4()
	manifest := chunkList(data, chunkFile{"全营记录.mp4", int64(len(data))})
	c := chunkClient{testSite: s, path: "/m/" + students[0].Token + "/upload", id: identity.Token()}
	c.status(t, manifest, 0)
	c.post(t, "part", 0, data, 200)
	other := c
	other.path = "/m/" + students[1].Token + "/upload"
	other.post(t, "finish", 0, []byte(`{}`), 409)
	other.path = "/admin/collaborative/upload?campaign=1&mode=student&student_id=" + fmt.Sprint(students[0].ID)
	other.post(t, "finish", 0, []byte(`{}`), 401)
	s.login(t)
	other.post(t, "finish", 0, []byte(`{}`), 409)
	c.post(t, "finish", 0, []byte(`{}`), 200)
	other.id = identity.Token()
	other.status(t, manifest, 0)
	other.post(t, "part", 0, data, 200)
	wrong := other
	wrong.path = "/admin/collaborative/upload?campaign=1&mode=student&student_id=" + fmt.Sprint(students[1].ID)
	wrong.post(t, "finish", 0, []byte(`{}`), 409)
	wrong.path = "/admin/collaborative/upload?campaign=1&mode=camp"
	wrong.post(t, "finish", 0, []byte(`{}`), 409)
	other.post(t, "finish", 0, []byte(fmt.Sprintf(`{"student_id":"%d"}`, students[1].ID)), 200)
	assets, err := collaborative.ListAssets(context.Background(), s.app.db, collaborative.AssetFilter{CampaignID: camp.ID})
	if err != nil || len(assets) != 2 || assets[0].StudentID != students[0].ID || assets[1].StudentID != students[0].ID || assets[0].Source == assets[1].Source {
		t.Fatal("student and teacher submissions were mixed or moved to a different student")
	}
}

func TestChunksCollaborativeTeacherMembershipAndCampaign(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	s.post(t, "/admin/collaborative/campaigns?campaign=1", url.Values{"action": {"create"}, "title": {"第二期"}, "deadline": {"2099-12-01T12:00"}}, 303)
	password := identity.Token()
	s.post(t, "/admin/team", url.Values{"action": {"create"}, "username": {"leader"}, "password": {password}}, 303)
	assign := func(role string) {
		s.post(t, "/admin/team", url.Values{"action": {role}, "username": {"leader"}, "kind": {"collaborative"}, "activity_id": {"1"}}, 303)
	}
	assign("assistant")
	teacher := teamBrowser(t, s)
	teacher.post(t, "/admin/login", url.Values{"username": {"leader"}, "password": {password}}, 303)
	c := chunkClient{testSite: teacher, path: "/admin/collaborative/upload?campaign=1&mode=camp", id: identity.Token()}
	data := buildMinimalMP4()
	manifest := chunkList(data, chunkFile{"全营.mp4", int64(len(data))})
	c.status(t, manifest, 0)
	c.post(t, "part", 0, data, 200)
	admin := c
	admin.testSite = s
	admin.post(t, "finish", 0, []byte(`{}`), 409)
	assign("remove")
	c.post(t, "finish", 0, []byte(`{}`), 403)
	admin.status(t, manifest, 0)
	admin.post(t, "part", 0, data, 200)
	switched := c
	switched.testSite = s
	switched.post(t, "finish", 0, []byte(`{}`), 409)
	other := admin
	other.path = "/admin/collaborative/upload?campaign=2&mode=camp"
	other.post(t, "finish", 0, []byte(`{}`), 409)
	if _, err := s.app.db.Exec("UPDATE collaborative_sessions SET archived=1 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	admin.post(t, "finish", 0, []byte(`{"backfill_confirm":"1"}`), 403)
	admin.path += "&backfill_confirm=1"
	admin.post(t, "finish", 0, []byte(`{}`), 200)
}

func TestChunksLimitsAndCleanup(t *testing.T) {
	s := newTestSite(t)
	s.seed(t, 1)
	c := chunkClient{testSite: s, path: "/s/token-0", id: identity.Token()}
	bad := []byte("not a video")
	manifest := chunkList(bad, chunkFile{"课堂.mp4", int64(len(bad))})
	c.post(t, "status", 0, chunkList(bad, chunkFile{"large.mp4", s.app.cfg.MaxUploadBytes + 1}), 413)
	c.post(t, "status", 0, chunkList(bad, chunkFile{"a\r\nvalue.mp4", int64(len(bad))}), 400)
	c.post(t, "status", 0, []byte(`{"files":[{"name":"a.mp4","size":1}],"hashes":[]}`), 400)
	c.key = "../other"
	c.post(t, "part", 0, bad, 400)
	csrf := s.csrf
	s.csrf = identity.Token()
	c.post(t, "status", 0, manifest, 403)
	s.csrf = csrf
	dir := c.status(t, manifest, 0)
	for len(s.app.uploadQueue) < cap(s.app.uploadQueue) {
		s.app.uploadQueue <- struct{}{}
	}
	if retry := c.post(t, "part", 0, bad, 429)["retry_after"]; retry != float64(5) {
		t.Fatalf("missing retry interval: %v", retry)
	}
	for len(s.app.uploadQueue) > 0 {
		<-s.app.uploadQueue
	}
	s.app.cfg.MinFreeBytes = 1 << 60
	c.post(t, "part", 0, bad, 507)
	s.app.cfg.MinFreeBytes = 0
	c.post(t, "part", 0, bad, 200)
	c.post(t, "finish", 0, []byte(`{}`), 400)
	if s.workCount(t) != 0 {
		t.Fatal("invalid content bypassed normal multipart validation")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("permanently rejected content was left in the spool")
	}
	c.status(t, manifest, 0)
	c.post(t, "part", 0, bad, 200)
	old := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "data"), old, old); err != nil {
		t.Fatal(err)
	}
	fresh := c.status(t, chunkList(tinyPNG, chunkFile{"ok.png", int64(len(tinyPNG))}), 0)
	s.app.cleanChunks(context.Background())
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("expired spool not removed: %v", err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("cleanup removed fresh session: %v", err)
	}
	if _, err := s.app.db.Exec("UPDATE activities SET archived=1 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	c.post(t, "part", 0, tinyPNG, 403)
}
