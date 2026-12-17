package app

import (
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/credentials"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/storage"
)

func signedMediaLocation(t *testing.T, s *testSite, method, path, key string) url.Values {
	t.Helper()
	req, err := http.NewRequest(method, s.server.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if method == http.MethodGet {
		req.Header.Set("Range", "bytes=5-15")
	}
	resp, err := s.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusTemporaryRedirect || len(body) != 0 {
		t.Fatalf("media redirect: status=%d body bytes=%d err=%v", resp.StatusCode, len(body), err)
	}
	if !strings.Contains(resp.Header.Get("Cache-Control"), "no-store") || resp.Header.Get("Referrer-Policy") != "no-referrer" || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("media redirect must be private and suppress the referrer")
	}
	u, err := resp.Location()
	if err != nil || !strings.HasSuffix(u.Path, "/"+key) {
		t.Fatalf("incorrect redirect for %s", key)
	}
	q := u.Query()
	if q.Has("response-content-type") {
		t.Fatal("OSS rejects signed Content-Type overrides with HTTP 400")
	}
	if q.Get("x-oss-signature") == "" || q.Get("x-oss-expires") != "300" || strings.Contains(q.Get("x-oss-additional-headers"), "range") {
		t.Fatal("expected a short-lived media signature usable with different ranges")
	}
	if method == http.MethodGet && !strings.Contains(q.Get("response-cache-control"), "no-store") {
		t.Fatal("object response must not be cached")
	}
	return q
}

func TestIndividualSignedMedia(t *testing.T) {
	s := newTestSite(t)
	s.app.objects = testWorkObjects(t)
	s.seed(t, 2)
	assignTestWorkSession(t, s.app, "individual", 1)
	_, err := s.app.db.Exec(`INSERT INTO works(student_id,filename,original_name,preview_filename,title,created_at) VALUES
		(1,'clip.mp4','录像.mp4','','录像',''), (1,'page.docx','报告.docx','','报告',''),
		(1,'photo.png','照片.png','photo-small.jpg','照片','')`)
	if err != nil {
		t.Fatal(err)
	}
	s.get(t, "/s/token-1/file/1", 404)
	s.get(t, "/s/token-0/file/1?v=old.mp4", 404)
	path := "/s/token-0/file/1?v=clip.mp4"
	q := signedMediaLocation(t, s, "GET", path, testWorkRoot+"originals/clip.mp4")
	if !strings.HasPrefix(q.Get("response-content-disposition"), "inline") {
		t.Fatal("video should play inline")
	}
	head := signedMediaLocation(t, s, "HEAD", path, testWorkRoot+"originals/clip.mp4")
	if head.Get("x-oss-signature") == q.Get("x-oss-signature") {
		t.Fatal("HEAD reused the GET signature")
	}
	q = signedMediaLocation(t, s, "GET", "/s/token-0/file/2", testWorkRoot+"originals/page.docx")
	if !strings.HasPrefix(q.Get("response-content-disposition"), "attachment") {
		t.Fatal("documents must download")
	}
	signedMediaLocation(t, s, "GET", "/s/token-0/file/3?size=medium", testWorkRoot+"previews/photo-large.jpg")
	signedMediaLocation(t, s, "GET", "/s/token-0/file/3?size=medium&download=1", testWorkRoot+"originals/photo.png")
}

func TestMediaSigningUnavailable(t *testing.T) {
	for _, key := range []string{"OSS_ACCESS_KEY_ID", "OSS_ACCESS_KEY_SECRET", "OSS_SESSION_TOKEN"} {
		t.Setenv(key, "")
	}
	s := newTestSite(t)
	s.seed(t, 1)
	client := oss.NewClient(oss.LoadDefaultConfig().WithRegion("cn-shanghai").WithCredentialsProvider(credentials.NewEnvironmentVariableCredentialsProvider()))
	s.app.objects = storage.WithClient("test-media", "", client)
	if _, err := s.app.db.Exec(`INSERT INTO works(student_id,filename,original_name,title,created_at) VALUES(1,'clip.mp4','录像.mp4','录像','')`); err != nil {
		t.Fatal(err)
	}
	resp, err := s.client.Get(s.server.URL + "/s/token-0/file/1")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Location") != "" || !strings.Contains(resp.Header.Get("Cache-Control"), "no-store") {
		t.Fatalf("signing failure should return a non-cacheable error, got %d", resp.StatusCode)
	}
}

func TestCollaborativeSignedMedia(t *testing.T) {
	s := newTestSite(t)
	s.app.objects = testWorkObjects(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	assignTestWorkSession(t, s.app, "collaborative", camp.ID)
	students := collaborativeSeedRoster(t, s, camp.ID, 2)
	station, err := collaborative.GetStationByNo(t.Context(), s.app.db, camp.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.app.db.Exec(`INSERT INTO group_assets(id,campaign_id,scope,student_id,station_id,source,kind,filename,preview_filename,original_name,mime_type,created_at)
		VALUES(1,?,'student',?,?,'student','image','photo.png','photo-small.jpg','照片.png','image/png','')`, camp.ID, students[0].ID, station.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.get(t, "/m/"+students[1].Token+"/media/1", 404)
	s.get(t, "/m/"+students[0].Token+"/media/1?v=old.png", 404)
	s.login(t)
	sh := selectStudentAsset(t, s, camp.ID, station.ID, "1")
	s.post(t, fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d", camp.ID, station.ID), url.Values{
		"action": {"publish"}, "draft_title": {"精选"}, "draft_version": {fmt.Sprint(sh.DraftVersion)}, "item_asset_id": {"1"},
	}, 303)
	var publicID string
	if err := s.app.db.QueryRow(`SELECT public_id FROM session_publish_items WHERE source_asset_id=1`).Scan(&publicID); err != nil {
		t.Fatal(err)
	}
	s.get(t, "/c/wrong/media/"+publicID, 404)
	for _, path := range []string{
		"/m/" + students[0].Token + "/media/1?",
		fmt.Sprintf("/admin/collaborative/assets/1/file?campaign=%d&", camp.ID),
		"/c/" + camp.ShareToken + "/media/" + publicID + "?",
	} {
		signedMediaLocation(t, s, "GET", path+"size=preview", testWorkRoot+"previews/photo-small.jpg")
		q := signedMediaLocation(t, s, "GET", path+"size=preview&download=1", testWorkRoot+"originals/photo.png")
		disposition, params, err := mime.ParseMediaType(q.Get("response-content-disposition"))
		if err != nil || disposition != "attachment" || params["filename"] != "照片.png" {
			t.Fatal("download must preserve the original name and type")
		}
	}
}
