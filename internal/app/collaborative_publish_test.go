package app

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/identity"
)

func TestCollaborativeScenario03DualUploadAndRestartPersistence(t *testing.T) {
	dir := t.TempDir()
	cfg := testConfig(dir)
	app, err := NewApp(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(app)
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	loginBody, _ := client.Get(srv.URL + "/admin/login")
	rawLogin, _ := io.ReadAll(loginBody.Body)
	loginBody.Body.Close()
	csrf := csrfPattern.FindStringSubmatch(string(rawLogin))[1]
	resp, _ := client.PostForm(srv.URL+"/admin/login", url.Values{"csrf": {csrf}, "username": {"admin"}, "password": {cfg.AdminPassword}})
	resp.Body.Close()

	camp := collaborativeDefaultCampaign(t, app)
	s := &testSite{app: app, server: srv, client: client, csrf: csrf}
	students := collaborativeSeedRoster(t, s, camp.ID, 2)

	// Student upload + idempotent retry + mismatch 409
	reqID := identity.Token()
	batchID := identity.Token()
	code, res, body := collaborativeUploadMultipart(t, client, srv.URL+"/m/"+students[0].Token+"/upload", map[string]string{
		"csrf": csrf, "request_id": reqID, "batch_id": batchID, "title": "手工作品",
	}, "files", "work.png", tinyPNG)
	if code != 200 || res["ok"] != true {
		t.Fatalf("student upload failed: %d %s", code, body)
	}
	code, _, _ = collaborativeUploadMultipart(t, client, srv.URL+"/m/"+students[0].Token+"/upload", map[string]string{
		"csrf": csrf, "request_id": reqID, "batch_id": batchID, "title": "手工作品",
	}, "files", "work.png", tinyPNG)
	if code != 200 {
		t.Fatalf("idempotent retry failed: %d", code)
	}
	code, _, _ = collaborativeUploadMultipart(t, client, srv.URL+"/m/"+students[0].Token+"/upload", map[string]string{
		"csrf": csrf, "request_id": reqID, "batch_id": batchID,
	}, "files", "other.jpg", buildExifRotatedJPEG(t, 20, 10, 1))
	if code != 409 {
		t.Fatalf("hash mismatch expected 409, got %d", code)
	}

	// Teacher 3-way upload: student, group (auto_draft=1), camp
	code, _, body = collaborativeUploadMultipart(t, client, fmt.Sprintf("%s/admin/collaborative/upload?campaign=%d&mode=student", srv.URL, camp.ID), map[string]string{
		"csrf": csrf, "request_id": identity.Token(), "student_id": fmt.Sprintf("%d", students[1].ID), "title": "代传照片",
	}, "files", "p.png", tinyPNG)
	if code != 200 {
		t.Fatalf("teacher student upload failed: %d %s", code, body)
	}
	groups, _ := collaborative.ListGroups(context.Background(), app.db, camp.ID)
	code, _, body = collaborativeUploadMultipart(t, client, fmt.Sprintf("%s/admin/collaborative/upload?campaign=%d&mode=group", srv.URL, camp.ID), map[string]string{
		"csrf": csrf, "request_id": identity.Token(), "group_id": fmt.Sprintf("%d", groups[0].ID), "auto_draft": "1", "title": "小组记录",
	}, "files", "g.png", tinyPNG)
	if code != 200 {
		t.Fatalf("teacher group upload failed: %d %s", code, body)
	}
	code, _, body = collaborativeUploadMultipart(t, client, fmt.Sprintf("%s/admin/collaborative/upload?campaign=%d&mode=camp", srv.URL, camp.ID), map[string]string{
		"csrf": csrf, "request_id": identity.Token(), "body": "永坪全营大合影记录",
	}, "", "", nil)
	if code != 200 {
		t.Fatalf("teacher camp note failed: %d %s", code, body)
	}

	// A stale draft reference must not turn a saved upload into a retry.
	if _, err := app.db.Exec(`UPDATE session_showcases SET draft_items_json='[{"asset_id":999999}]' WHERE station_id=?`, groups[0].StationID); err != nil {
		t.Fatal(err)
	}
	code, warning, _ := collaborativeUploadMultipart(t, client, fmt.Sprintf("%s/admin/collaborative/upload?campaign=%d&mode=group", srv.URL, camp.ID), map[string]string{
		"csrf": csrf, "request_id": identity.Token(), "group_id": fmt.Sprint(groups[0].ID), "auto_draft": "1", "body": "保存到素材箱",
	}, "", "", nil)
	if code != 200 || warning["ok"] != true || warning["draft_warning"] == nil || warning["draft_warning"] == "" {
		t.Fatal("missing partial success warning")
	}

	// Simulate service restart
	srv.Close()
	app.Close()

	app2, err := NewApp(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer app2.Close()
	assetsList, err := collaborative.ListAssets(context.Background(), app2.db, collaborative.AssetFilter{CampaignID: camp.ID})
	if err != nil || len(assetsList) != 5 || assetsList[0].Body != "保存到素材箱" {
		t.Fatalf("expected all 5 assets including the unlinked note after restart, got %d (%v)", len(assetsList), err)
	}
}

func TestCollaborativeEditorsSkipTeachingOnlyFirstStop(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	camp := seedFlexibleCourse(t, s, collaborative.Course{Groups: 1, Stations: 3}, 0)
	group, err := collaborative.GetGroupByNo(t.Context(), s.app.db, camp.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	lesson, err := collaborative.GetStationByNo(t.Context(), s.app.db, camp.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	// A stable station number identifies a course page, not its assigned group.
	for _, pair := range [][2]int{{1, 4}, {2, 1}, {4, 2}} {
		if _, err := s.app.db.Exec(`UPDATE session_stations SET station_no=? WHERE campaign_id=? AND station_no=?`, pair[1], camp.ID, pair[0]); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"inbox", "publish"} {
		body := s.get(t, fmt.Sprintf("/admin/collaborative/%s?campaign=%d", path, camp.ID), 200)
		if strings.Contains(body, lesson.Name) || !strings.Contains(body, group.StationName) {
			t.Fatalf("%s should only offer stations that collect work", path)
		}
	}
}

func TestCollaborativeScenario04DraftPublishWithdrawAndSnapshots(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	students := collaborativeSeedRoster(t, s, camp.ID, 1)

	_, res, _ := collaborativeUploadMultipart(t, s.client, s.server.URL+"/m/"+students[0].Token+"/upload", map[string]string{
		"csrf": s.csrf, "request_id": identity.Token(), "title": "精选照片",
	}, "files", "photo.png", tinyPNG)
	assetID := int64(res["assets"].([]any)[0].(map[string]any)["ID"].(float64))

	st1, _ := collaborative.GetStationByNo(context.Background(), s.app.db, camp.ID, 1)
	sh, _ := collaborative.GetShowcaseByStation(context.Background(), s.app.db, camp.ID, st1.ID)

	// Publish v1
	s.post(t, fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d", camp.ID, st1.ID), url.Values{
		"showcase_id":    {fmt.Sprintf("%d", sh.ID)},
		"draft_version":  {fmt.Sprintf("%d", sh.DraftVersion)},
		"draft_title":    {"第1组公开版v1"},
		"draft_summary":  {"v1简介"},
		"item_asset_id":  {fmt.Sprintf("%d", assetID)},
		"cover_asset_id": {fmt.Sprintf("%d", assetID)},
		"action":         {"publish"},
	}, 303)

	// Edit draft without publishing -> public still shows v1
	sh, _ = collaborative.GetShowcaseByStation(context.Background(), s.app.db, camp.ID, st1.ID)
	s.post(t, fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d", camp.ID, st1.ID), url.Values{
		"showcase_id":   {fmt.Sprintf("%d", sh.ID)},
		"draft_version": {fmt.Sprintf("%d", sh.DraftVersion)},
		"draft_title":   {"第1组未发布草稿v2"},
		"item_asset_id": {fmt.Sprintf("%d", assetID)},
		"action":        {"save_draft"},
	}, 303)
	editor := s.get(t, fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d", camp.ID, st1.ID), 200)
	if !strings.Contains(editor, "第1组公开版v1") || !strings.Contains(editor, "第1组未发布草稿v2") || !strings.Contains(editor, "已发布第1版") {
		t.Fatal("the editor must distinguish the shared publication from the later draft")
	}
	for _, suffix := range []string{"", "/station/1", "/works"} {
		class := s.get(t, fmt.Sprintf("/admin/sessions/collaborative/%d", camp.ID)+suffix, 200)
		if !strings.Contains(class, "第1组公开版v1") || strings.Contains(class, "第1组未发布草稿v2") || strings.Contains(class, students[0].Token) || strings.Contains(class, students[0].Name) {
			t.Errorf("class view %q must show only the published version", suffix)
		}
	}
	pubPage := s.get(t, "/c/"+camp.ShareToken+"/station/1", 200)
	if !strings.Contains(pubPage, "第1组公开版v1") || strings.Contains(pubPage, "第1组未发布草稿v2") {
		t.Fatal("saving draft leaked into public page")
	}

	bookPath := "/c/" + camp.ShareToken + "/book"
	book := s.get(t, bookPath, 200)
	if !strings.Contains(book, "第1组公开版v1") || strings.Contains(book, "第1组未发布草稿v2") || strings.Contains(book, students[0].Token) || strings.Contains(book, students[0].Name) {
		t.Fatal("book must contain only public content")
	}
	if s.get(t, bookPath+"/share.png", 200) != s.get(t, "/admin/collaborative/qr/share?campaign="+fmt.Sprint(camp.ID), 200) {
		t.Fatal("book must link to the same public page as the teacher's share poster")
	}
	s.get(t, "/c/not-a-campaign/book/share.png", 404)

	// Optimistic lock test with stale version
	s.post(t, fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d", camp.ID, st1.ID), url.Values{
		"showcase_id":   {fmt.Sprintf("%d", sh.ID)},
		"draft_version": {fmt.Sprintf("%d", sh.DraftVersion)},
		"draft_title":   {"冲突覆盖"},
		"action":        {"save_draft"},
	}, 409)

	// Student deletes published asset -> soft-deleted, public media STILL works
	ast, _ := collaborative.GetAsset(context.Background(), s.app.db, camp.ID, assetID)
	s.post(t, fmt.Sprintf("/m/%s/assets/%d", students[0].Token, assetID), url.Values{
		"action":        {"delete"},
		"asset_version": {ast.Filename},
	}, 303)
	ver, _ := collaborative.GetPublishedVersion(context.Background(), s.app.db, sh.PublishedVersionID)
	pubID := ver.Items[0].PublicID
	s.get(t, fmt.Sprintf("/c/%s/media/%s", camp.ShareToken, pubID), 200)

	// Withdraw must match the visible publication and invalidate older edit forms.
	publishPath := fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d", camp.ID, st1.ID)
	sh, _ = collaborative.GetShowcaseByStation(context.Background(), s.app.db, camp.ID, st1.ID)
	withdraw := url.Values{"action": {"withdraw"}, "published_version_id": {fmt.Sprint(sh.PublishedVersionID + 1)}}
	s.post(t, publishPath, withdraw, 409)
	withdraw.Set("published_version_id", fmt.Sprint(sh.PublishedVersionID))
	s.post(t, publishPath, withdraw, 303)
	if body := s.get(t, bookPath, 200); strings.Contains(body, "第1组公开版v1") || strings.Contains(body, pubID) {
		t.Fatal("withdrawn publication remains in the book")
	}
	s.post(t, publishPath, url.Values{
		"action": {"publish"}, "draft_version": {fmt.Sprint(sh.DraftVersion)},
		"draft_title": {"旧页面"}, "draft_summary": {"不应重新公开"},
	}, 409)
	afterWithdraw := s.get(t, "/c/"+camp.ShareToken+"/station/1", 200)
	if !strings.Contains(afterWithdraw, "本组成果正在整理") {
		t.Fatal("withdrawn station did not revert to organizing notice")
	}
	s.get(t, fmt.Sprintf("/c/%s/media/%s", camp.ShareToken, pubID), 404)

	// Yongping 4-section finale publish (big_map, group_photo, greeting_card, gallery)
	_, mapRes, _ := collaborativeUploadMultipart(t, s.client, fmt.Sprintf("%s/admin/collaborative/upload?campaign=%d&mode=camp", s.server.URL, camp.ID), map[string]string{
		"csrf": s.csrf, "request_id": identity.Token(), "title": "全营路线大图",
	}, "files", "bigmap.png", tinyPNG)
	mapID := int64(mapRes["assets"].([]any)[0].(map[string]any)["ID"].(float64))
	_, photoRes, _ := collaborativeUploadMultipart(t, s.client, fmt.Sprintf("%s/admin/collaborative/upload?campaign=%d&mode=camp", s.server.URL, camp.ID), map[string]string{
		"csrf": s.csrf, "request_id": identity.Token(), "title": "永坪大合影",
	}, "files", "groupphoto.png", tinyPNG)
	photoID := int64(photoRes["assets"].([]any)[0].(map[string]any)["ID"].(float64))

	st10, _ := collaborative.GetStationByNo(context.Background(), s.app.db, camp.ID, 10)
	sh10, _ := collaborative.GetShowcaseByStation(context.Background(), s.app.db, camp.ID, st10.ID)
	s.post(t, fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d", camp.ID, st10.ID), url.Values{
		"draft_version": {fmt.Sprint(sh10.DraftVersion)}, "draft_title": {"终点草稿"},
		"draft_summary": {"未保存的介绍"}, "add_asset_id": {fmt.Sprint(mapID)},
	}, 303)
	sh10, _ = collaborative.GetShowcaseByStation(context.Background(), s.app.db, camp.ID, st10.ID)
	if sh10.DraftSummary != "未保存的介绍" || sh10.DraftCoverAssetID != mapID {
		t.Fatal("adding a candidate lost current edits or cover")
	}
	s.post(t, fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d", camp.ID, st10.ID), url.Values{
		"showcase_id":                        {fmt.Sprintf("%d", sh10.ID)},
		"draft_version":                      {fmt.Sprintf("%d", sh10.DraftVersion)},
		"draft_title":                        {"永坪会师全营成果"},
		"draft_process":                      {"共同收尾说明正文"},
		"item_asset_id":                      {fmt.Sprintf("%d", mapID), fmt.Sprintf("%d", photoID)},
		fmt.Sprintf("item_role_%d", mapID):   {"big_map"},
		fmt.Sprintf("item_role_%d", photoID): {"group_photo"},
		"action":                             {"publish"},
	}, 303)
	preview := s.get(t, fmt.Sprintf("/admin/collaborative/publish/preview?campaign=%d&station=%d", camp.ID, st10.ID), 200)
	if !strings.Contains(preview, "永坪大合影") || !strings.Contains(preview, "选定的新年贺卡记录") || !strings.Contains(preview, "</html>") {
		t.Error("incomplete finale preview")
	}
	for _, path := range []string{"/station/10", "/present?station=10"} {
		page := s.get(t, "/c/"+camp.ShareToken+path, 200)
		for _, want := range []string{"永坪会师全营成果", "全营成果大地图", "集体合影", "共同收尾说明正文", "全营路线大图", "永坪大合影", "</html>"} {
			if !strings.Contains(page, want) {
				t.Errorf("%s missing %q", path, want)
			}
		}
		if strings.Contains(page, "选定的新年贺卡记录") || strings.Contains(page, "本组") {
			t.Errorf("%s shows an empty section or group wording", path)
		}
	}
}

func TestCollaborativeScenario05AuthIDORAndLifecycle(t *testing.T) {
	s := newTestSite(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	students := collaborativeSeedRoster(t, s, camp.ID, 2)

	// Login ?next=/admin/collaborative and open-redirect protection
	loginResp, err := s.client.PostForm(s.server.URL+"/admin/login", url.Values{
		"csrf": {s.csrf}, "username": {"admin"}, "password": {"test-password"}, "next": {"/admin/collaborative"},
	})
	if err != nil {
		t.Fatal(err)
	}
	loginResp.Body.Close()
	if loginResp.StatusCode != 303 || loginResp.Header.Get("Location") != "/admin/collaborative" {
		t.Fatalf("next redirect = %d %q", loginResp.StatusCode, loginResp.Header.Get("Location"))
	}
	if safeAdminNext("//evil.com/admin") != "/admin/projects" || safeAdminNext("/s/abc") != "/admin/projects" {
		t.Fatal("open redirect accepted")
	}

	// Projection page NEVER exposes admin nav or student tokens even while logged in as admin
	present := s.get(t, "/c/"+camp.ShareToken+"/present", 200)
	if strings.Contains(present, students[0].Token) || strings.Contains(present, "SWEET少年后台") || strings.Contains(present, "红联学生01") {
		t.Fatal("projection mode leaked private/admin content")
	}

	// Student A uploads, Student B cannot read/delete
	_, res, _ := collaborativeUploadMultipart(t, s.client, s.server.URL+"/m/"+students[0].Token+"/upload", map[string]string{
		"csrf": s.csrf, "request_id": identity.Token(), "title": "A私密作品",
	}, "files", "a.png", tinyPNG)
	assetAID := int64(res["assets"].([]any)[0].(map[string]any)["ID"].(float64))
	s.get(t, fmt.Sprintf("/m/%s/media/%d", students[1].Token, assetAID), 404)
	s.post(t, fmt.Sprintf("/m/%s/assets/%d", students[1].Token, assetAID), url.Values{"action": {"delete"}, "asset_version": {"x"}}, 404)

	// Expired deadline blocks student upload/edit
	if _, err := s.app.db.Exec("UPDATE collaborative_sessions SET deadline='2000-01-01T00:00:00+08:00' WHERE id=?", camp.ID); err != nil {
		t.Fatal(err)
	}
	code, _, _ := collaborativeUploadMultipart(t, s.client, s.server.URL+"/m/"+students[0].Token+"/upload", map[string]string{
		"csrf": s.csrf, "request_id": identity.Token(), "body": "超时补传",
	}, "", "", nil)
	if code != 403 {
		t.Fatalf("expired upload expected 403, got %d", code)
	}

	// Archived requires explicit backfill_confirm=1 for teacher upload
	if _, err := s.app.db.Exec("UPDATE collaborative_sessions SET archived=1 WHERE id=?", camp.ID); err != nil {
		t.Fatal(err)
	}
	code, _, _ = collaborativeUploadMultipart(t, s.client, fmt.Sprintf("%s/admin/collaborative/upload?campaign=%d&mode=student", s.server.URL, camp.ID), map[string]string{
		"csrf": s.csrf, "request_id": identity.Token(), "student_id": fmt.Sprintf("%d", students[0].ID), "body": "未确认补录",
	}, "", "", nil)
	if code != 403 {
		t.Fatalf("archived upload without confirm expected 403, got %d", code)
	}
	code, _, _ = collaborativeUploadMultipart(t, s.client, fmt.Sprintf("%s/admin/collaborative/upload?campaign=%d&mode=student", s.server.URL, camp.ID), map[string]string{
		"csrf": s.csrf, "request_id": identity.Token(), "student_id": fmt.Sprintf("%d", students[0].ID), "backfill_confirm": "1", "body": "已确认补录",
	}, "", "", nil)
	if code != 200 {
		t.Fatalf("archived explicit backfill expected 200, got %d", code)
	}
}
