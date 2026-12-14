package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func buildExifRotatedJPEG(t *testing.T, w, h, orient int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 188, G: 56, B: 52, A: 255})
		}
	}
	var raw bytes.Buffer
	if err := jpeg.Encode(&raw, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	b := raw.Bytes()
	app1 := []byte{
		0xFF, 0xE1, 0x00, 0x22,
		'E', 'x', 'i', 'f', 0x00, 0x00,
		'I', 'I', 0x2A, 0x00, 0x08, 0x00, 0x00, 0x00,
		0x01, 0x00,
		0x12, 0x01, 0x03, 0x00, 0x01, 0x00, 0x00, 0x00, byte(orient), 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00,
	}
	var out bytes.Buffer
	out.Write(b[:2])
	out.Write(app1)
	out.Write(b[2:])
	return out.Bytes()
}

func buildMinimalWebP() []byte {
	return []byte("RIFF\x0c\x00\x00\x00WEBPVP8 \x00\x00\x00\x00")
}

func buildMinimalMP4() []byte {
	return []byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 0, 1, 'i', 's', 'o', 'm', 'a', 'v', 'c', '1'}
}

func collaborativeDefaultCampaign(t *testing.T, app *App) CollaborativeCampaign {
	t.Helper()
	camp, err := getDefaultCollaborativeCampaign(context.Background(), app.db)
	if err != nil {
		t.Fatal(err)
	}
	return camp
}

func collaborativeSeedRoster(t *testing.T, s *testSite, campID int64, count int) []CollaborativeStudent {
	t.Helper()
	camp, err := getCollaborativeCampaignByID(context.Background(), s.app.db, campID)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for i := 1; i <= count; i++ {
		groupNo := ((i - 1) % camp.GroupCount) + 1
		lines = append(lines, fmt.Sprintf("四年级1班,%03d,红联学生%02d,%d", i, i, groupNo))
	}
	added, _, _, err := commitCollaborativeRoster(context.Background(), s.app.db, campID, strings.Join(lines, "\n"), false)
	if err != nil {
		t.Fatal(err)
	}
	if added != count {
		t.Fatalf("added = %d, want %d", added, count)
	}
	students, err := listCollaborativeStudents(context.Background(), s.app.db, campID)
	if err != nil {
		t.Fatal(err)
	}
	return students
}

func collaborativeUploadMultipart(t *testing.T, client *http.Client, urlStr string, fields map[string]string, fileField, fileName string, fileBytes []byte) (int, map[string]any, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	if fileName != "" {
		fw, err := mw.CreateFormFile(fileField, fileName)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(fileBytes); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, urlStr, &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Accept", "application/json")
	if rid := fields["request_id"]; rid != "" {
		req.Header.Set("X-Upload-ID", rid)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var parsed map[string]any
	_ = json.Unmarshal(raw, &parsed)
	return resp.StatusCode, parsed, string(raw)
}

func TestCollaborativeScenario01StationsGroupsAndYongping(t *testing.T) {
	s := newTestSite(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	stations, err := listCollaborativeStationsByHistory(context.Background(), s.app.db, camp.ID)
	if err != nil || len(stations) != 10 {
		t.Fatalf("stations=%d err=%v", len(stations), err)
	}
	groups, err := listCollaborativeGroups(context.Background(), s.app.db, camp.ID)
	if err != nil || len(groups) != 9 {
		t.Fatalf("groups=%d err=%v", len(groups), err)
	}
	for _, g := range groups {
		if g.GroupNo == 10 {
			t.Fatal("Yongping must not create group 10")
		}
	}

	// Historical order check: 4(两当) -> 6(静宁) -> 5(六盘山) -> 7(四坡村)
	if stations[4].StationNo != 6 || stations[4].Name != "静宁" || stations[5].StationNo != 5 || stations[5].Name != "六盘山" {
		t.Fatalf("unexpected historical order at 5/6: %+v %+v", stations[4], stations[5])
	}

	share := "/c/" + camp.ShareToken
	// /collaborative redirects to share URL
	resp, err := s.client.Get(s.server.URL + "/collaborative")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 303 || resp.Header.Get("Location") != share {
		t.Fatalf("/collaborative = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}

	// Station 4 next is 静宁 (station 6), Station 6 prev is 两当 (4) and next is 六盘山 (5)
	st4 := s.get(t, share+"/station/4", 200)
	if !strings.Contains(st4, share+"/station/6") {
		t.Fatal("station 4 should point next to station 6 (静宁)")
	}
	st6 := s.get(t, share+"/station/6", 200)
	if !strings.Contains(st6, share+"/station/4") || !strings.Contains(st6, share+"/station/5") {
		t.Fatal("station 6 neighbors mismatch")
	}
	if !strings.Contains(st6, "本组成果正在整理") || strings.Contains(st6, "<video") {
		t.Fatal("unpublished station must show placeholder without blank video player")
	}
	if !strings.Contains(st6, "1935年8月") || !strings.Contains(st6, "红二十五军渡过渭河") || !strings.Contains(st6, collaborativeGansuURL) {
		t.Fatal("Jingning must show the Red 25th Army's August march and source")
	}
	for i, name := range []string{"何家冲", "独树镇", "庾家河", "两当", "静宁", "六盘山", "四坡村", "安口窑", "永宁山", "永坪"} {
		if stations[i].Name != name || stations[i].SourceURL == "" {
			t.Fatalf("route stop %d: %s without source or out of sequence", i+1, stations[i].Name)
		}
	}
}

func TestCollaborativeDepartureUpgrade(t *testing.T) {
	cfg := testConfig(t.TempDir())
	db, _, err := openStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`PRAGMA user_version=5;
		UPDATE session_stations SET story='红二十五军的两千九百多名指战员在何家冲整装出发。第二天，队伍从信阳城南越过平汉铁路，进入桐柏山区。',source_label='中国军网《红二十五军长征》',source_url='http://www.81.cn/yljnt_208627/lsda_208656/16499156.html' WHERE station_no=1;
		UPDATE session_stations SET story='红二十五军行至独树镇，遇上寒潮和雨雪。部队当夜改道，27日拂晓进入伏牛山东麓，突破了包围。',source_url='https://example.org/course' WHERE station_no=2;`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	db, backup, err := openStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := listCollaborativeStationsByHistory(context.Background(), db, 1)
	if err != nil || len(rows) != 10 || backup == "" {
		t.Fatalf("upgrade: %v, %d stations, backup %q", err, len(rows), backup)
	}
	if !strings.Contains(rows[0].Story, "随后进入桐柏山区") || !strings.Contains(rows[0].SourceURL, "dswxyjy") {
		t.Fatal("departure date and citation not updated together")
	}
	if rows[1].SourceURL != "https://example.org/course" || !strings.Contains(rows[1].Story, "行至独树镇") {
		t.Fatal("teacher's citation should protect the entire record")
	}
}

func TestCollaborativeRouteHistoryUpgrade(t *testing.T) {
	cfg := testConfig(t.TempDir())
	db, _, err := openStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`PRAGMA user_version=4;
		UPDATE session_stations SET hist_time='1935年',location='陕西省永寿县/陕甘沿线四坡村',
		story='队伍穿行陕甘黄土高原村落，与当地群众鱼水相依、互帮互助。',source_label='地方志资料（待项目组核定）',source_url='',task_summary='观察地形' WHERE station_no=7;
		UPDATE session_stations SET hist_time='1935年10月',location='甘肃省静宁县',story='老师核定正文',
		source_label='长征路线资料（待项目组核定）',source_url='' WHERE station_no=6;`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	db, backup, err := openStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if info, err := os.Stat(backup); err != nil || info.Size() == 0 {
		t.Fatal("missing backup of original course")
	}
	stations, err := listCollaborativeStationsByHistory(context.Background(), db, 1)
	if err != nil {
		t.Fatal(err)
	}
	if s := stations[6]; !strings.Contains(s.Location, "泾川") || s.HistTime != "1935年8月21日" || s.TaskSummary != "观察地形" {
		t.Fatalf("incorrect historical correction: %+v", s)
	}
	if s := stations[4]; s.Story != "老师核定正文" || s.SourceURL != "" || s.StationNo != 6 {
		t.Fatalf("teacher's record changed: %+v", s)
	}
}

func TestCollaborativeRosterSource(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	s.seed(t, 1)
	if _, err := s.app.db.Exec(`UPDATE activities SET archived=1;
		INSERT INTO activities(title,deadline,created_at) SELECT title,deadline,created_at FROM activities WHERE id=1;
		INSERT INTO activities(title,deadline,created_at) SELECT title,deadline,created_at FROM activities WHERE id=1;
		INSERT INTO students(activity_id,class_name,name,student_number,token) VALUES(2,'二班','另期学生','002','another')`); err != nil {
		t.Fatal(err)
	}
	const path = "/admin/collaborative/students?campaign=1"
	prefill := func(id string, status int) string {
		return s.post(t, path, url.Values{"action": {"prefill"}, "source_activity": {id}}, status)
	}
	body := prefill("1", 200)
	if !strings.Contains(body, "一班\t000\t学生0\t") || strings.Contains(body, "另期学生") || strings.Contains(body, "token-0") {
		t.Fatal("expected only the archived roster, with leading zeros and no personal code")
	}
	if !strings.Contains(prefill("2", 200), "另期学生") || !strings.Contains(prefill("3", 400), "暂无学生") {
		t.Fatal("source selection did not distinguish same-title activities")
	}
	prefill("", 400)
	prefill("999", 400)
	if strings.Contains(s.get(t, path, 200), "学生0") {
		t.Fatal("cancelled draft persisted")
	}
	if _, err := s.app.db.Exec("UPDATE collaborative_sessions SET archived=1"); err != nil {
		t.Fatal(err)
	}
	prefill("1", 403)
}

func TestCollaborativeScenario02RosterImportTokensAndQR(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)

	badCSV := "班级,学号,姓名,小组\n四年级1班,001,张三,10\n四年级1班,,李四,2\n"
	prev, err := previewCollaborativeRoster(context.Background(), s.app.db, camp.ID, badCSV)
	if err != nil {
		t.Fatal(err)
	}
	if prev.ErrorCount != 2 {
		t.Fatalf("expected 2 errors (group 10 & empty code), got %d", prev.ErrorCount)
	}
	if _, _, _, err := commitCollaborativeRoster(context.Background(), s.app.db, camp.ID, badCSV, false); err == nil {
		t.Fatal("invalid roster must be rejected")
	}

	// Import 81 students preserving leading zeros
	students := collaborativeSeedRoster(t, s, camp.ID, 81)
	if students[0].StudentCode != "001" {
		t.Fatalf("leading zero stripped: %q", students[0].StudentCode)
	}
	origToken := students[0].Token

	// Re-import with name/group change triggers conflict; requires explicit confirm, keeps token
	conflictCSV := "四年级1班,001,红联学生01改名,2"
	prev, err = previewCollaborativeRoster(context.Background(), s.app.db, camp.ID, conflictCSV)
	if err != nil || prev.ConflictCount != 1 {
		t.Fatalf("expected 1 conflict, got %+v %v", prev, err)
	}
	if _, _, _, err := commitCollaborativeRoster(context.Background(), s.app.db, camp.ID, conflictCSV, false); err == nil {
		t.Fatal("conflict must not silently overwrite")
	}
	_, updated, _, err := commitCollaborativeRoster(context.Background(), s.app.db, camp.ID, conflictCSV, true)
	if err != nil || updated != 1 {
		t.Fatalf("confirmed update failed: %d %v", updated, err)
	}
	reloaded, err := getCollaborativeStudentByID(context.Background(), s.app.db, camp.ID, students[0].ID)
	if err != nil || reloaded.Token != origToken || reloaded.Name != "红联学生01改名" || reloaded.GroupNo != 2 {
		t.Fatalf("student update broke token or fields: %+v %v", reloaded, err)
	}

	// Upload one work, then reset token -> old token 404, new token preserves work
	_, _, raw := collaborativeUploadMultipart(t, s.client, s.server.URL+"/m/"+origToken+"/upload", map[string]string{
		"csrf": s.csrf, "request_id": randomID(), "title": "重设前作品",
	}, "files", "a.png", tinyPNG)
	_ = raw
	s.post(t, fmt.Sprintf("/admin/collaborative/students?campaign=%d", camp.ID), url.Values{
		"action":     {"reset_token"},
		"student_id": {fmt.Sprintf("%d", reloaded.ID)},
	}, 303)
	s.get(t, "/m/"+origToken, 404)
	afterReset, err := getCollaborativeStudentByID(context.Background(), s.app.db, camp.ID, reloaded.ID)
	if err != nil || afterReset.Token == origToken {
		t.Fatal("token was not rotated")
	}
	newSpace := s.get(t, "/m/"+afterReset.Token, 200)
	if !strings.Contains(newSpace, "重设前作品") {
		t.Fatal("work lost after token reset")
	}

	// QR ZIP download check
	qrClient := *s.client
	qrClient.Timeout = 45 * time.Second
	qrResp, err := qrClient.Get(fmt.Sprintf("%s/admin/collaborative/qr-zip?campaign=%d", s.server.URL, camp.ID))
	if err != nil {
		t.Fatal(err)
	}
	zipBytes, readErr := io.ReadAll(qrResp.Body)
	qrResp.Body.Close()
	if readErr != nil {
		t.Fatalf("read qr-zip body: %v", readErr)
	}
	if qrResp.StatusCode != 200 {
		t.Fatalf("qr-zip = %d", qrResp.StatusCode)
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatal(err)
	}
	var hasShare, hasStudent bool
	for _, f := range zr.File {
		if f.Name == "全班公开只读分享码.png" {
			hasShare = true
		}
		if strings.HasPrefix(f.Name, "第2组-独树镇/四年级1班-001-") {
			hasStudent = true
		}
	}
	if !hasShare || !hasStudent {
		t.Fatalf("qr zip missing expected entries: share=%v student=%v", hasShare, hasStudent)
	}
}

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
	resp, _ := client.PostForm(srv.URL+"/admin/login", url.Values{"csrf": {csrf}, "password": {cfg.AdminPassword}})
	resp.Body.Close()

	camp := collaborativeDefaultCampaign(t, app)
	s := &testSite{app: app, server: srv, client: client, csrf: csrf}
	students := collaborativeSeedRoster(t, s, camp.ID, 2)

	// Student upload + idempotent retry + mismatch 409
	reqID := randomID()
	batchID := randomID()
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
		"csrf": csrf, "request_id": randomID(), "student_id": fmt.Sprintf("%d", students[1].ID), "title": "代传照片",
	}, "files", "p.png", tinyPNG)
	if code != 200 {
		t.Fatalf("teacher student upload failed: %d %s", code, body)
	}
	groups, _ := listCollaborativeGroups(context.Background(), app.db, camp.ID)
	code, _, body = collaborativeUploadMultipart(t, client, fmt.Sprintf("%s/admin/collaborative/upload?campaign=%d&mode=group", srv.URL, camp.ID), map[string]string{
		"csrf": csrf, "request_id": randomID(), "group_id": fmt.Sprintf("%d", groups[0].ID), "auto_draft": "1", "title": "小组记录",
	}, "files", "g.png", tinyPNG)
	if code != 200 {
		t.Fatalf("teacher group upload failed: %d %s", code, body)
	}
	code, _, body = collaborativeUploadMultipart(t, client, fmt.Sprintf("%s/admin/collaborative/upload?campaign=%d&mode=camp", srv.URL, camp.ID), map[string]string{
		"csrf": csrf, "request_id": randomID(), "body": "永坪全营大合影记录",
	}, "", "", nil)
	if code != 200 {
		t.Fatalf("teacher camp note failed: %d %s", code, body)
	}

	// A stale draft reference must not turn a saved upload into a retry.
	if _, err := app.db.Exec(`UPDATE session_showcases SET draft_items_json='[{"asset_id":999999}]' WHERE station_id=?`, groups[0].StationID); err != nil {
		t.Fatal(err)
	}
	code, warning, _ := collaborativeUploadMultipart(t, client, fmt.Sprintf("%s/admin/collaborative/upload?campaign=%d&mode=group", srv.URL, camp.ID), map[string]string{
		"csrf": csrf, "request_id": randomID(), "group_id": fmt.Sprint(groups[0].ID), "auto_draft": "1", "body": "保存到素材箱",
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
	assetsList, err := listCollaborativeAssets(context.Background(), app2.db, CollaborativeAssetFilter{CampaignID: camp.ID})
	if err != nil || len(assetsList) != 5 || assetsList[0].Body != "保存到素材箱" {
		t.Fatalf("expected all 5 assets including the unlinked note after restart, got %d (%v)", len(assetsList), err)
	}
}

func TestCollaborativeScenario04DraftPublishWithdrawAndSnapshots(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	students := collaborativeSeedRoster(t, s, camp.ID, 1)

	_, res, _ := collaborativeUploadMultipart(t, s.client, s.server.URL+"/m/"+students[0].Token+"/upload", map[string]string{
		"csrf": s.csrf, "request_id": randomID(), "title": "精选照片",
	}, "files", "photo.png", tinyPNG)
	assetID := int64(res["assets"].([]any)[0].(map[string]any)["ID"].(float64))

	st1, _ := getCollaborativeStationByNo(context.Background(), s.app.db, camp.ID, 1)
	sh, _ := getCollaborativeShowcaseByStation(context.Background(), s.app.db, camp.ID, st1.ID)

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
	sh, _ = getCollaborativeShowcaseByStation(context.Background(), s.app.db, camp.ID, st1.ID)
	s.post(t, fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d", camp.ID, st1.ID), url.Values{
		"showcase_id":   {fmt.Sprintf("%d", sh.ID)},
		"draft_version": {fmt.Sprintf("%d", sh.DraftVersion)},
		"draft_title":   {"第1组未发布草稿v2"},
		"item_asset_id": {fmt.Sprintf("%d", assetID)},
		"action":        {"save_draft"},
	}, 303)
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
	ast, _ := getCollaborativeAsset(context.Background(), s.app.db, camp.ID, assetID)
	s.post(t, fmt.Sprintf("/m/%s/assets/%d", students[0].Token, assetID), url.Values{
		"action":        {"delete"},
		"asset_version": {ast.Filename},
	}, 303)
	ver, _ := getCollaborativePublishedVersion(context.Background(), s.app.db, sh.PublishedVersionID)
	pubID := ver.Items[0].PublicID
	s.get(t, fmt.Sprintf("/c/%s/media/%s", camp.ShareToken, pubID), 200)

	// Withdraw must match the visible publication and invalidate older edit forms.
	publishPath := fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d", camp.ID, st1.ID)
	sh, _ = getCollaborativeShowcaseByStation(context.Background(), s.app.db, camp.ID, st1.ID)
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
		"csrf": s.csrf, "request_id": randomID(), "title": "全营路线大图",
	}, "files", "bigmap.png", tinyPNG)
	mapID := int64(mapRes["assets"].([]any)[0].(map[string]any)["ID"].(float64))
	_, photoRes, _ := collaborativeUploadMultipart(t, s.client, fmt.Sprintf("%s/admin/collaborative/upload?campaign=%d&mode=camp", s.server.URL, camp.ID), map[string]string{
		"csrf": s.csrf, "request_id": randomID(), "title": "永坪大合影",
	}, "files", "groupphoto.png", tinyPNG)
	photoID := int64(photoRes["assets"].([]any)[0].(map[string]any)["ID"].(float64))

	st10, _ := getCollaborativeStationByNo(context.Background(), s.app.db, camp.ID, 10)
	sh10, _ := getCollaborativeShowcaseByStation(context.Background(), s.app.db, camp.ID, st10.ID)
	s.post(t, fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d", camp.ID, st10.ID), url.Values{
		"draft_version": {fmt.Sprint(sh10.DraftVersion)}, "draft_title": {"终点草稿"},
		"draft_summary": {"未保存的介绍"}, "add_asset_id": {fmt.Sprint(mapID)},
	}, 303)
	sh10, _ = getCollaborativeShowcaseByStation(context.Background(), s.app.db, camp.ID, st10.ID)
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
		"csrf": {s.csrf}, "password": {"test-password"}, "next": {"/admin/collaborative"},
	})
	if err != nil {
		t.Fatal(err)
	}
	loginResp.Body.Close()
	if loginResp.StatusCode != 303 || loginResp.Header.Get("Location") != "/admin/collaborative" {
		t.Fatalf("next redirect = %d %q", loginResp.StatusCode, loginResp.Header.Get("Location"))
	}
	if safeAdminNext("//evil.com/admin") != "/admin" || safeAdminNext("/s/abc") != "/admin" {
		t.Fatal("open redirect accepted")
	}

	// Projection page NEVER exposes admin nav or student tokens even while logged in as admin
	present := s.get(t, "/c/"+camp.ShareToken+"/present", 200)
	if strings.Contains(present, students[0].Token) || strings.Contains(present, "SWEET少年后台") || strings.Contains(present, "红联学生01") {
		t.Fatal("projection mode leaked private/admin content")
	}

	// Student A uploads, Student B cannot read/delete
	_, res, _ := collaborativeUploadMultipart(t, s.client, s.server.URL+"/m/"+students[0].Token+"/upload", map[string]string{
		"csrf": s.csrf, "request_id": randomID(), "title": "A私密作品",
	}, "files", "a.png", tinyPNG)
	assetAID := int64(res["assets"].([]any)[0].(map[string]any)["ID"].(float64))
	s.get(t, fmt.Sprintf("/m/%s/media/%d", students[1].Token, assetAID), 404)
	s.post(t, fmt.Sprintf("/m/%s/assets/%d", students[1].Token, assetAID), url.Values{"action": {"delete"}, "asset_version": {"x"}}, 404)

	// Expired deadline blocks student upload/edit
	if _, err := s.app.db.Exec("UPDATE collaborative_sessions SET deadline='2000-01-01T00:00:00+08:00' WHERE id=?", camp.ID); err != nil {
		t.Fatal(err)
	}
	code, _, _ := collaborativeUploadMultipart(t, s.client, s.server.URL+"/m/"+students[0].Token+"/upload", map[string]string{
		"csrf": s.csrf, "request_id": randomID(), "body": "超时补传",
	}, "", "", nil)
	if code != 403 {
		t.Fatalf("expired upload expected 403, got %d", code)
	}

	// Archived requires explicit backfill_confirm=1 for teacher upload
	if _, err := s.app.db.Exec("UPDATE collaborative_sessions SET archived=1 WHERE id=?", camp.ID); err != nil {
		t.Fatal(err)
	}
	code, _, _ = collaborativeUploadMultipart(t, s.client, fmt.Sprintf("%s/admin/collaborative/upload?campaign=%d&mode=student", s.server.URL, camp.ID), map[string]string{
		"csrf": s.csrf, "request_id": randomID(), "student_id": fmt.Sprintf("%d", students[0].ID), "body": "未确认补录",
	}, "", "", nil)
	if code != 403 {
		t.Fatalf("archived upload without confirm expected 403, got %d", code)
	}
	code, _, _ = collaborativeUploadMultipart(t, s.client, fmt.Sprintf("%s/admin/collaborative/upload?campaign=%d&mode=student", s.server.URL, camp.ID), map[string]string{
		"csrf": s.csrf, "request_id": randomID(), "student_id": fmt.Sprintf("%d", students[0].ID), "backfill_confirm": "1", "body": "已确认补录",
	}, "", "", nil)
	if code != 200 {
		t.Fatalf("archived explicit backfill expected 200, got %d", code)
	}
}

func awaitCollaborativeImage(t *testing.T, s *testSite, campaignID, assetID int64) CollaborativeAsset {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		asset, err := getCollaborativeAsset(t.Context(), s.app.db, campaignID, assetID)
		if err != nil {
			t.Fatal(err)
		}
		if asset.PreviewFilename != "" {
			return asset
		}
		if time.Now().After(deadline) {
			t.Fatalf("background JPEG preview not ready for asset %d", assetID)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestCollaborativeScenario06LimitsThumbnailsAnd81Concurrency(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	students := collaborativeSeedRoster(t, s, camp.ID, 81)
	// EXIF rotated JPEG thumbnail check (40x20 with Orientation=6 -> 20x40)
	exifJPG := buildExifRotatedJPEG(t, 40, 20, 6)
	code, res, _ := collaborativeUploadMultipart(t, s.client, s.server.URL+"/m/"+students[0].Token+"/upload", map[string]string{
		"csrf": s.csrf, "request_id": randomID(), "title": "竖图纠偏",
	}, "files", "portrait.jpg", exifJPG)
	if code != 200 {
		t.Fatalf("exif jpg upload failed: %d", code)
	}
	exifAssetID := int64(res["assets"].([]any)[0].(map[string]any)["ID"].(float64))
	exifAsset := awaitCollaborativeImage(t, s, camp.ID, exifAssetID)
	prefix := testWorkPrefix(t, s.app, "collaborative", camp.ID)
	thumbFile, err := s.app.files.Open(prefix.key(workFile{exifAsset.PreviewFilename, true}))
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, err := image.DecodeConfig(thumbFile)
	thumbFile.Close()
	if err != nil || cfg.Width != 20 || cfg.Height != 40 {
		t.Fatalf("EXIF orientation not applied to thumb: %dx%d err=%v", cfg.Width, cfg.Height, err)
	}

	// WebP upload succeeds cleanly (skips thumbnail, serves image/webp) and .mov serves video/quicktime
	code, res, _ = collaborativeUploadMultipart(t, s.client, s.server.URL+"/m/"+students[0].Token+"/upload", map[string]string{
		"csrf": s.csrf, "request_id": randomID(),
	}, "files", "pic.webp", buildMinimalWebP())
	if code != 200 {
		t.Fatalf("webp upload failed: %d", code)
	}
	webpID := int64(res["assets"].([]any)[0].(map[string]any)["ID"].(float64))
	wResp, _ := s.client.Get(fmt.Sprintf("%s/m/%s/media/%d", s.server.URL, students[0].Token, webpID))
	wResp.Body.Close()
	if wResp.Header.Get("Content-Type") != "image/webp" {
		t.Fatalf("webp content type = %q", wResp.Header.Get("Content-Type"))
	}

	code, res, _ = collaborativeUploadMultipart(t, s.client, s.server.URL+"/m/"+students[0].Token+"/upload", map[string]string{
		"csrf": s.csrf, "request_id": randomID(),
	}, "files", "clip.mov", buildMinimalMP4())
	if code != 200 {
		t.Fatalf("mov upload failed: %d", code)
	}
	movID := int64(res["assets"].([]any)[0].(map[string]any)["ID"].(float64))
	mResp, _ := s.client.Get(fmt.Sprintf("%s/m/%s/media/%d", s.server.URL, students[0].Token, movID))
	mResp.Body.Close()
	if mResp.Header.Get("Content-Type") != "video/quicktime" {
		t.Fatalf("mov content type = %q", mResp.Header.Get("Content-Type"))
	}

	// Oversized image limit check (set max_image_mb=1, send 1.5MB PNG -> 413)
	_, _ = s.app.db.Exec("UPDATE collaborative_sessions SET max_image_mb=1 WHERE id=?", camp.ID)
	bigPNG := append(append([]byte{}, tinyPNG...), make([]byte, (3<<20)/2)...)
	code, _, _ = collaborativeUploadMultipart(t, s.client, s.server.URL+"/m/"+students[0].Token+"/upload", map[string]string{
		"csrf": s.csrf, "request_id": randomID(),
	}, "files", "big.png", bigPNG)
	if code != 413 {
		t.Fatalf("oversized image expected 413, got %d", code)
	}
	_, _ = s.app.db.Exec("UPDATE collaborative_sessions SET max_image_mb=10 WHERE id=?", camp.ID)

	if testing.Short() {
		return
	}
	// Manual load check: 9 teacher groups and 81 students.
	groups, err := listCollaborativeGroups(context.Background(), s.app.db, camp.ID)
	if err != nil {
		t.Fatal(err)
	}
	studentImg := append(append([]byte{}, tinyPNG...), make([]byte, 2<<20)...)

	var wg sync.WaitGroup
	var errCount atomic.Int64
	for g := range groups {
		wg.Add(1)
		go func(grp CollaborativeGroup) {
			defer wg.Done()
			c, _, _ := collaborativeUploadMultipart(t, s.client, fmt.Sprintf("%s/admin/collaborative/upload?campaign=%d&mode=group", s.server.URL, camp.ID), map[string]string{
				"csrf": s.csrf, "request_id": randomID(), "group_id": fmt.Sprintf("%d", grp.ID), "title": grp.Name + "并发",
			}, "files", "grp.png", tinyPNG)
			if c != 200 {
				errCount.Add(1)
			}
		}(groups[g])
	}
	for i := range students {
		wg.Add(1)
		go func(st CollaborativeStudent) {
			defer wg.Done()
			c, _, _ := collaborativeUploadMultipart(t, s.client, s.server.URL+"/m/"+st.Token+"/upload", map[string]string{
				"csrf": s.csrf, "request_id": randomID(), "title": st.Name,
			}, "files", "stu.png", studentImg)
			if c != 200 {
				errCount.Add(1)
			}
		}(students[i])
	}
	// Concurrent public/admin/healthz/legacy access during upload storm
	for _, p := range []string{"/", "/healthz", "/c/" + camp.ShareToken, "/admin/collaborative"} {
		s.get(t, p, 200)
	}
	wg.Wait()
	if errCount.Load() != 0 {
		t.Fatalf("concurrent upload failures = %d", errCount.Load())
	}

	allAssets, err := listCollaborativeAssets(context.Background(), s.app.db, CollaborativeAssetFilter{CampaignID: camp.ID})
	if err != nil {
		t.Fatal(err)
	}
	// 3 earlier (exif+webp+mov) + 9 group + 81 student = 93 assets
	if len(allAssets) != 93 {
		t.Fatalf("expected 93 assets, got %d", len(allAssets))
	}
}

func TestCollaborativeScenario07ExportAndLegacyZeroRegression(t *testing.T) {
	s := newTestSite(t)
	s.seed(t, 1)
	s.login(t)

	// Legacy SWEET camp still works completely untouched
	s.upload(t, "token-0", randomID(), "旧营照片", "legacy.png", tinyPNG, 200)
	if !strings.Contains(s.get(t, "/s/token-0", 200), "旧营照片") {
		t.Fatal("legacy student space broken")
	}

	camp := collaborativeDefaultCampaign(t, s.app)
	students := collaborativeSeedRoster(t, s, camp.ID, 1)
	_, res, _ := collaborativeUploadMultipart(t, s.client, s.server.URL+"/m/"+students[0].Token+"/upload", map[string]string{
		"csrf": s.csrf, "request_id": randomID(), "title": "导出测试图",
	}, "files", "exp.png", tinyPNG)
	assetID := int64(res["assets"].([]any)[0].(map[string]any)["ID"].(float64))

	individual := testWorkPrefix(t, s.app, "individual", 1)
	collaborative := testWorkPrefix(t, s.app, "collaborative", camp.ID)
	for _, prefix := range []workPrefix{individual, collaborative} {
		files, err := filepath.Glob(filepath.Join(s.app.cfg.DataDir, "uploads", string(prefix), "originals", "*.png"))
		if err != nil || len(files) != 1 || individual == collaborative {
			t.Fatalf("storage isolation broken: %s files=%v err=%v", prefix, files, err)
		}
	}

	st1, _ := getCollaborativeStationByNo(context.Background(), s.app.db, camp.ID, 1)
	sh, _ := getCollaborativeShowcaseByStation(context.Background(), s.app.db, camp.ID, st1.ID)
	s.post(t, fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d", camp.ID, st1.ID), url.Values{
		"showcase_id":   {fmt.Sprintf("%d", sh.ID)},
		"draft_version": {fmt.Sprintf("%d", sh.DraftVersion)},
		"draft_title":   {"导出已发布成果"},
		"item_asset_id": {fmt.Sprintf("%d", assetID)},
		"action":        {"publish"},
	}, 303)

	expResp, err := s.client.Get(fmt.Sprintf("%s/admin/collaborative/export?campaign=%d", s.server.URL, camp.ID))
	if err != nil {
		t.Fatal(err)
	}
	zipBytes, _ := io.ReadAll(expResp.Body)
	expResp.Body.Close()
	if expResp.StatusCode != 200 {
		t.Fatalf("export = %d", expResp.StatusCode)
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatal(err)
	}
	var hasRoster, hasManifest, hasRaw, hasPub bool
	for _, f := range zr.File {
		switch {
		case f.Name == "学生名单.csv":
			hasRoster = true
		case f.Name == "素材与成果关联清单.csv":
			hasManifest = true
		case strings.HasPrefix(f.Name, "原始素材/"):
			hasRaw = true
		case strings.HasPrefix(f.Name, "已发布成果/"):
			hasPub = true
		}
	}
	if !hasRoster || !hasManifest || !hasRaw || !hasPub {
		t.Fatalf("export missing sections: roster=%v manifest=%v raw=%v pub=%v", hasRoster, hasManifest, hasRaw, hasPub)
	}
}

func TestCollaborativeVendor3DAssetsServed(t *testing.T) {
	s := newTestSite(t)
	if s.app.assetHashes["vendor/map-region.geo.json"] == "" {
		t.Fatal("missing precomputed hash for nested vendor/map-region.geo.json")
	}
	if s.app.assetHashes["vendor/map-dem.bin"] == "" {
		t.Fatal("missing precomputed hash for nested vendor/map-dem.bin")
	}
	if s.app.assetHashes["vendor/map-satellite.webp"] == "" {
		t.Fatal("missing precomputed hash for nested vendor/map-satellite.webp")
	}
	if s.app.assetHashes["vendor/map-normal.webp"] == "" {
		t.Fatal("missing precomputed hash for nested vendor/map-normal.webp")
	}

	checks := []struct {
		path   string
		substr string
	}{
		{"/static/collaborative-map-three.mjs", "javascript"},
		{"/static/collaborative-terrain.mjs", "javascript"},
		{"/static/vendor/map-terrain.bin", "octet-stream"},
		{"/static/vendor/map-region.geo.json", "json"},
		{"/static/vendor/map-dem.bin", "octet-stream"},
		{"/static/vendor/map-satellite.webp", "webp"},
		{"/static/vendor/map-normal.webp", "webp"},
		{"/static/vendor/three.module.min.mjs", "javascript"},
		{"/static/vendor/OrbitControls.mjs", "javascript"},
	}
	for _, tc := range checks {
		resp, err := s.client.Get(s.server.URL + tc.path)
		if err != nil {
			t.Fatalf("GET %s failed: %v", tc.path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || len(body) == 0 {
			t.Fatalf("GET %s = %d len=%d", tc.path, resp.StatusCode, len(body))
		}
		ct := strings.ToLower(resp.Header.Get("Content-Type"))
		if !strings.Contains(ct, tc.substr) {
			t.Fatalf("GET %s Content-Type = %q, want substring %q", tc.path, ct, tc.substr)
		}
	}

	for _, removed := range []string{
		"/static/vendor/echarts.min.js",
		"/static/vendor/echarts-gl.min.js",
		"/static/vendor/map-satellite.jpg",
		"/static/collaborative-map-compare.mjs",
		"/static/collaborative-map-echarts.mjs",
	} {
		resp, err := s.client.Get(s.server.URL + removed)
		if err != nil {
			t.Fatalf("GET %s failed: %v", removed, err)
		}
		resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Fatalf("GET removed asset %s = %d, want 404", removed, resp.StatusCode)
		}
	}

	camp := collaborativeDefaultCampaign(t, s.app)
	routeHTML := s.get(t, "/c/"+camp.ShareToken, 200)
	for _, want := range []string{
		`collaborative-map-three.mjs?v=`,
		`vendor/map-region.geo.json?v=`,
		`vendor/map-dem.bin?v=`,
		`vendor/map-satellite.webp?v=`,
		`vendor/map-normal.webp?v=`,
		`vendor/map-terrain.bin?v=`,
		`id="collaborative-mode-cloud"`,
		`id="collaborative-mode-model"`,
		`id="collaborative-texture-retry"`,
		`id="collaborative-toggle-contours"`,
	} {
		if !strings.Contains(routeHTML, want) {
			t.Fatalf("route page missing %q", want)
		}
	}
	if strings.Contains(routeHTML, "data-map-engine") {
		t.Fatal("route page should not expose temporary engine comparison switcher")
	}
}

func TestCollaborativeJPEGExifAfterXMP(t *testing.T) {
	exifJPEG := buildExifRotatedJPEG(t, 32, 24, 6)
	xmpPayload := []byte("http://ns.adobe.com/xap/1.0/\x00<x:xmpmeta/>")
	xmpSegLen := 2 + len(xmpPayload)
	var withXMPFirst bytes.Buffer
	withXMPFirst.Write(exifJPEG[:2]) // SOI
	withXMPFirst.Write([]byte{0xFF, 0xE1, byte(xmpSegLen >> 8), byte(xmpSegLen)})
	withXMPFirst.Write(xmpPayload)
	withXMPFirst.Write(exifJPEG[2:])

	if got := readJPEGExifOrientation(bytes.NewReader(withXMPFirst.Bytes())); got != 6 {
		t.Fatalf("readJPEGExifOrientation with XMP before Exif = %d, want 6", got)
	}
}

func TestCollaborativeRevokedStudentTokenRejected(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	students := collaborativeSeedRoster(t, s, camp.ID, 1)
	st := students[0]

	if _, err := s.app.db.Exec("UPDATE session_students SET token=? WHERE id=?", "rotated-new-token", st.ID); err != nil {
		t.Fatal(err)
	}
	code, _, _ := collaborativeUploadMultipart(t, s.client, s.server.URL+"/m/"+st.Token+"/upload", map[string]string{
		"csrf":       s.csrf,
		"request_id": randomID(),
		"title":      "已失效链接提交",
	}, "files", "photo.png", tinyPNG)
	if code != 403 && code != 404 {
		t.Fatalf("upload with revoked student token = %d, want 403 or 404", code)
	}

	st1, err := getCollaborativeStationByNo(context.Background(), s.app.db, camp.ID, st.StationNo)
	if err != nil {
		t.Fatal(err)
	}
	ast := CollaborativeAsset{
		CampaignID:  camp.ID,
		Scope:       "student",
		StudentID:   st.ID,
		GroupID:     st.GroupID,
		StationID:   st1.ID,
		Source:      "student",
		Kind:        "note",
		Title:       "并发撤回测试",
		Body:        "正文",
		BatchID:     randomID(),
		RequestID:   randomID(),
		ContentHash: "abc123",
		CreatedAt:   time.Now().UTC().Format(time.RFC3339),
	}
	err = insertCollaborativeAssetForTarget(context.Background(), s.app.db, collaborativeUploadTarget{
		Campaign:     camp,
		Scope:        "student",
		StudentID:    st.ID,
		GroupID:      st.GroupID,
		StationID:    st1.ID,
		Source:       "student",
		StudentToken: st.Token,
	}, &ast, time.Now().UTC())
	if !errors.Is(err, errCollaborativeUploadClosed) {
		t.Fatalf("insertCollaborativeAssetForTarget with stale StudentToken err = %v, want errCollaborativeUploadClosed", err)
	}
}

func TestCollaborativeAssetSequenceMigrationAndDeletion(t *testing.T) {
	cfg := testConfig(t.TempDir())
	db, _, err := openStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate v3 with a live item and a higher deleted ID still referenced in a draft.
	_, err = db.Exec(`DROP TABLE group_asset_sequence; PRAGMA user_version=3;
		INSERT INTO group_assets(id,campaign_id,scope,station_id,source,kind,title,created_at)
		VALUES(42,1,'camp',10,'teacher_camp','note','旧作','');
		UPDATE session_showcases SET draft_items_json='[{"asset_id":42},{"asset_id":1000000001}]' WHERE station_id=10`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	db, backup, err := openStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if info, err := os.Stat(backup); err != nil || info.Size() == 0 {
		t.Fatal("missing migration backup")
	}
	ctx := context.Background()
	camp, err := getDefaultCollaborativeCampaign(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	target := collaborativeUploadTarget{IsTeacher: true, Campaign: camp, Scope: "camp", StationID: 10}
	ast := CollaborativeAsset{CampaignID: camp.ID, Scope: "camp", Source: "teacher_camp", Kind: "note", StationID: 10, Title: "新作"}
	if err := insertCollaborativeAssetForTarget(ctx, db, target, &ast, time.Now()); err != nil || ast.ID <= 1000000001 {
		t.Fatalf("reused draft identity: %d (%v)", ast.ID, err)
	}
	deletedID := ast.ID
	if _, err := db.Exec("DELETE FROM group_assets WHERE id=?", deletedID); err != nil {
		t.Fatal(err)
	}
	if err := insertCollaborativeAssetForTarget(ctx, db, target, &ast, time.Now()); err != nil || ast.ID <= deletedID {
		t.Fatalf("reused deleted identity: %d (%v)", ast.ID, err)
	}
	sh, err := getCollaborativeShowcaseByStation(ctx, db, camp.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := (&App{db: db}).buildCollaborativeDraftEntries(ctx, camp.ID, sh)
	if err != nil || len(entries) != 2 || entries[0].Asset.Title != "旧作" || !entries[1].Missing {
		t.Fatalf("draft identity changed: %v", err)
	}
	if _, err := db.Exec("UPDATE collaborative_sessions SET archived=1"); err != nil {
		t.Fatal(err)
	}
	if err := insertCollaborativeAssetForTarget(ctx, db, target, &ast, time.Now()); !errors.Is(err, errCollaborativeUploadClosed) {
		t.Fatalf("in-flight teacher upload after archive: %v", err)
	}
}

func TestCollaborativeFailedPublishDoesNotBumpDraftVersion(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	students := collaborativeSeedRoster(t, s, camp.ID, 1)

	_, res, _ := collaborativeUploadMultipart(t, s.client, s.server.URL+"/m/"+students[0].Token+"/upload", map[string]string{
		"csrf": s.csrf, "request_id": randomID(), "title": "候选图",
	}, "files", "photo.png", tinyPNG)
	assetID := int64(res["assets"].([]any)[0].(map[string]any)["ID"].(float64))

	st1, _ := getCollaborativeStationByNo(context.Background(), s.app.db, camp.ID, 1)
	sh, _ := getCollaborativeShowcaseByStation(context.Background(), s.app.db, camp.ID, st1.ID)

	path := fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d", camp.ID, st1.ID)
	for _, form := range []url.Values{
		{"action": {"unknown"}}, {}, {"action": {"save_draft", "publish"}},
		{"action": {"publish"}, "add_asset_id": {fmt.Sprint(assetID)}},
		{"action": {"save_draft"}, "item_asset_id": {"bad"}},
		{"action": {"save_and_preview"}, "cover_asset_id": {"bad"}},
	} {
		form.Set("draft_version", fmt.Sprint(sh.DraftVersion))
		form.Set("draft_title", "无效操作不能改标题")
		s.post(t, path, form, 400)
	}
	s.post(t, path, url.Values{"showcase_id": {"999"}, "action": {"save_draft"}, "draft_version": {fmt.Sprint(sh.DraftVersion)}}, 409)
	after, err := getCollaborativeShowcaseByStation(t.Context(), s.app.db, camp.ID, st1.ID)
	if err != nil || after.DraftVersion != sh.DraftVersion || after.DraftTitle != sh.DraftTitle || after.PublishedVersionID != sh.PublishedVersionID {
		t.Fatal("invalid request changed the draft or publication", err)
	}

	// Invalid publish (empty title) returns 400 and must NOT bump draft_version.
	s.post(t, fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d", camp.ID, st1.ID), url.Values{
		"showcase_id":   {fmt.Sprintf("%d", sh.ID)},
		"draft_version": {fmt.Sprintf("%d", sh.DraftVersion)},
		"draft_title":   {""},
		"action":        {"publish"},
	}, 400)

	// Resubmitting valid publish with the same draft_version succeeds without 409 conflict.
	s.post(t, fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d", camp.ID, st1.ID), url.Values{
		"showcase_id":    {fmt.Sprintf("%d", sh.ID)},
		"draft_version":  {fmt.Sprintf("%d", sh.DraftVersion)},
		"draft_title":    {"校验恢复后直接发布"},
		"item_asset_id":  {fmt.Sprintf("%d", assetID)},
		"cover_asset_id": {fmt.Sprintf("%d", assetID)},
		"action":         {"publish"},
	}, 303)
}

func TestCollaborativePreviewETagDistinctFromOriginal(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	students := collaborativeSeedRoster(t, s, camp.ID, 1)

	_, res, _ := collaborativeUploadMultipart(t, s.client, s.server.URL+"/m/"+students[0].Token+"/upload", map[string]string{
		"csrf": s.csrf, "request_id": randomID(), "title": "缩略图ETag检查",
	}, "files", "photo.jpg", buildExifRotatedJPEG(t, 40, 30, 1))
	assetID := int64(res["assets"].([]any)[0].(map[string]any)["ID"].(float64))
	awaitCollaborativeImage(t, s, camp.ID, assetID)

	origResp, err := s.client.Get(fmt.Sprintf("%s/m/%s/media/%d", s.server.URL, students[0].Token, assetID))
	if err != nil {
		t.Fatal(err)
	}
	origResp.Body.Close()
	prevResp, err := s.client.Get(fmt.Sprintf("%s/m/%s/media/%d?size=preview", s.server.URL, students[0].Token, assetID))
	if err != nil {
		t.Fatal(err)
	}
	prevResp.Body.Close()
	if origResp.StatusCode != 200 || prevResp.StatusCode != 200 {
		t.Fatalf("media status orig=%d preview=%d", origResp.StatusCode, prevResp.StatusCode)
	}
	origETag := origResp.Header.Get("ETag")
	prevETag := prevResp.Header.Get("ETag")
	if origETag == "" || prevETag == "" || origETag == prevETag {
		t.Fatalf("expected distinct non-empty ETags, got orig=%q preview=%q", origETag, prevETag)
	}
}
