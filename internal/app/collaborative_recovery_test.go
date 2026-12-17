package app

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/identity"
)

func TestCollaborativeRevokedStudentTokenRejected(t *testing.T) {
	s := newStudentSubmissionSite(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	students := collaborativeSeedRoster(t, s, camp.ID, 1)
	st := students[0]

	if _, err := s.app.db.Exec("UPDATE session_students SET token=? WHERE id=?", "rotated-new-token", st.ID); err != nil {
		t.Fatal(err)
	}
	code, _, _ := collaborativeUploadMultipart(t, s.client, s.server.URL+"/m/"+st.Token+"/upload", map[string]string{
		"csrf":       s.csrf,
		"request_id": identity.Token(),
		"title":      "已失效链接提交",
	}, "files", "photo.png", tinyPNG)
	if code != 403 && code != 404 {
		t.Fatalf("upload with revoked student token = %d, want 403 or 404", code)
	}

	st1, err := collaborative.GetStationByNo(context.Background(), s.app.db, camp.ID, st.StationNo)
	if err != nil {
		t.Fatal(err)
	}
	ast := collaborative.Asset{
		CampaignID:  camp.ID,
		Scope:       "student",
		StudentID:   st.ID,
		GroupID:     st.GroupID,
		StationID:   st1.ID,
		Source:      "student",
		Kind:        "note",
		Title:       "并发撤回测试",
		Body:        "正文",
		BatchID:     identity.Token(),
		RequestID:   identity.Token(),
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
	camp, err := collaborative.GetDefaultCampaign(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	target := collaborativeUploadTarget{IsTeacher: true, Campaign: camp, Scope: "camp", StationID: 10}
	ast := collaborative.Asset{CampaignID: camp.ID, Scope: "camp", Source: "teacher_camp", Kind: "note", StationID: 10, Title: "新作"}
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
	sh, err := collaborative.GetShowcaseByStation(ctx, db, camp.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := (&App{db: db}).buildCollaborativeDraftEntries(ctx, &camp, sh)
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
	s := newStudentSubmissionSite(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	students := collaborativeSeedRoster(t, s, camp.ID, 1)

	_, res, _ := collaborativeUploadMultipart(t, s.client, s.server.URL+"/m/"+students[0].Token+"/upload", map[string]string{
		"csrf": s.csrf, "request_id": identity.Token(), "title": "候选图",
	}, "files", "photo.png", tinyPNG)
	assetID := int64(res["assets"].([]any)[0].(map[string]any)["ID"].(float64))

	st1, _ := collaborative.GetStationByNo(context.Background(), s.app.db, camp.ID, 1)
	sh := selectStudentAsset(t, s, camp.ID, st1.ID, fmt.Sprint(assetID))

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
	after, err := collaborative.GetShowcaseByStation(t.Context(), s.app.db, camp.ID, st1.ID)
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
	s := newStudentSubmissionSite(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	students := collaborativeSeedRoster(t, s, camp.ID, 1)

	_, res, _ := collaborativeUploadMultipart(t, s.client, s.server.URL+"/m/"+students[0].Token+"/upload", map[string]string{
		"csrf": s.csrf, "request_id": identity.Token(), "title": "缩略图ETag检查",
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
