package app

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/identity"
)

func TestCollaborativeArchiveFreezesRoutineWrites(t *testing.T) {
	s := newStudentSubmissionSite(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	student := collaborativeSeedRoster(t, s, camp.ID, 1)[0]
	group, err := collaborative.GetGroupByNo(context.Background(), s.app.db, camp.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	query := "?campaign=" + fmt.Sprint(camp.ID)
	code, res, body := collaborativeUploadMultipart(t, s.client, s.server.URL+"/admin/collaborative/upload"+query+"&mode=group", map[string]string{
		"csrf": s.csrf, "request_id": identity.Token(), "group_id": fmt.Sprint(group.ID), "title": "原图",
	}, "files", "before.png", tinyPNG)
	if code != 200 {
		t.Fatalf("upload: %d %s", code, body)
	}
	assetID := fmt.Sprint(int64(res["assets"].([]any)[0].(map[string]any)["ID"].(float64)))
	showcase := func() collaborative.Showcase {
		sh, err := collaborative.GetShowcaseByStation(context.Background(), s.app.db, camp.ID, group.StationID)
		if err != nil {
			t.Fatal(err)
		}
		return sh
	}
	publishQuery := query + "&station=" + fmt.Sprint(group.StationID)
	publish := "/admin/collaborative/publish" + publishQuery
	s.post(t, publish, url.Values{
		"action": {"publish"}, "draft_title": {"归档前的成果"}, "draft_version": {fmt.Sprint(showcase().DraftVersion)}, "item_asset_id": {assetID},
	}, 303)
	before := showcase()
	s.post(t, "/admin/collaborative/campaigns"+query, url.Values{"action": {"archive"}}, 303)
	for _, tc := range []struct {
		path string
		form url.Values
	}{
		{"campaigns", url.Values{"action": {"save"}, "title": {"误改"}, "deadline": {camp.DeadlineInput()}}},
		{"campaigns", url.Values{"action": {"archive"}}},
		{"stations", url.Values{"station_id": {fmt.Sprint(group.StationID)}, "name": {"误改站点"}, "history_order": {"1"}, "map_x": {"40"}, "map_y": {"40"}}},
		{"groups", url.Values{"group_id": {fmt.Sprint(group.ID)}, "name": {"误改小组"}, "action": {"restore"}}},
		{"students", url.Values{"action": {"add_one"}, "class_name": {"一班"}, "name": {"新同学"}, "student_code": {"123"}, "group_no": {"2"}}},
		{"students", url.Values{"action": {"update_student"}, "student_id": {fmt.Sprint(student.ID)}, "name": {"误改学生"}, "group_no": {"2"}}},
		{"students", url.Values{"action": {"reset_token"}, "student_id": {fmt.Sprint(student.ID)}}},
		{"assets/" + assetID, url.Values{"action": {"delete"}}},
		{"inbox/add-to-draft", url.Values{"asset_id": {assetID}}},
		{"inbox/add-to-draft", url.Values{"asset_id": {assetID}, "batch": {"1"}}},
	} {
		if body := s.post(t, "/admin/collaborative/"+tc.path+query, tc.form, 403); !strings.Contains(body, "已归档") {
			t.Errorf("%s: archived write rejected without reason", tc.path)
		}
	}
	for _, action := range []string{"save_draft", "save_and_preview", "publish", "", "unknown"} {
		s.post(t, publish, url.Values{
			"action": {action}, "draft_title": {"误改草稿"}, "draft_version": {fmt.Sprint(before.DraftVersion)},
			"add_asset_id": {assetID}, "item_asset_id": {assetID},
		}, 403)
	}
	for _, tc := range []struct {
		action string
		status int
	}{{"preview", 200}, {"commit", 403}} {
		code, _, _ := collaborativeUploadMultipart(t, s.client, s.server.URL+"/admin/collaborative/students"+query,
			map[string]string{"csrf": s.csrf, "action": tc.action}, "roster_file", "list.csv", []byte("一班,012,预览学生,2"))
		if code != tc.status {
			t.Fatalf("roster %s: %d", tc.action, code)
		}
	}
	if after := showcase(); after != before {
		t.Fatal("blocked requests changed the draft or publication")
	}
	s.get(t, "/m/"+student.Token, 200)
	s.get(t, "/admin/collaborative/assets/"+assetID+"/file"+query, 200)
	s.get(t, "/admin/collaborative/publish/preview"+publishQuery, 200)
	s.get(t, "/admin/collaborative/export"+query, 200)
	publicPath := "/c/" + camp.ShareToken + "/station/1"
	if !strings.Contains(s.get(t, publicPath, 200), "归档前的成果") {
		t.Fatal("archive hid an existing publication")
	}
	s.post(t, publish, url.Values{"action": {"withdraw"}, "published_version_id": {fmt.Sprint(before.PublishedVersionID + 1)}}, 409)
	s.post(t, publish, url.Values{"action": {"withdraw"}, "published_version_id": {fmt.Sprint(before.PublishedVersionID)}}, 303)
	if strings.Contains(s.get(t, publicPath, 200), "归档前的成果") || !collaborativeDefaultCampaign(t, s.app).Archived {
		t.Fatal("emergency withdrawal should hide the publication without reopening the campaign")
	}
}

func TestCollaborativeArchiveTeacherBackfill(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	group, err := collaborative.GetGroupByNo(context.Background(), s.app.db, camp.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	query := "?campaign=" + fmt.Sprint(camp.ID)
	s.post(t, "/admin/collaborative/campaigns"+query, url.Values{"action": {"archive"}}, 303)
	page := s.get(t, "/admin/collaborative/upload"+query, 200)
	if strings.Count(page, `name="backfill_confirm"`) != 2 || strings.Contains(page, `name="auto_draft"`) || !strings.Contains(page, "不会自动加入草稿") {
		t.Fatal("teacher forms must offer confirmed backfill only")
	}
	before, err := collaborative.ListShowcases(context.Background(), s.app.db, camp.ID)
	if err != nil {
		t.Fatal(err)
	}
	groupPath := "/admin/collaborative/upload" + query + "&mode=group"
	form := url.Values{"group_id": {fmt.Sprint(group.ID)}, "auto_draft": {"1"}, "body": {"确认补录的文字"}}
	s.post(t, groupPath+"&backfill_confirm=1", form, 403)
	form.Set("backfill_confirm", "1")
	if body := s.post(t, groupPath, form, 400); !strings.Contains(body, "请刷新页面后重试") {
		t.Fatal("missing upload identifier must explain how to resubmit")
	}
	form.Set("request_id", identity.Token())
	s.post(t, groupPath, form, 303)
	s.post(t, groupPath, form, 303)
	code, _, body := collaborativeUploadMultipart(t, s.client, s.server.URL+"/admin/collaborative/upload"+query+"&mode=camp", map[string]string{
		"csrf": s.csrf, "request_id": identity.Token(), "backfill_confirm": "1", "auto_draft": "1", "title": "确认补录的照片",
	}, "files", "backfill.png", tinyPNG)
	if code != 200 {
		t.Fatalf("backfill: %d %s", code, body)
	}
	assets, err := collaborative.ListAssets(context.Background(), s.app.db, collaborative.AssetFilter{CampaignID: camp.ID})
	if err != nil || len(assets) != 2 {
		t.Fatalf("want exactly two confirmed assets, got %d: %v", len(assets), err)
	}
	after, err := collaborative.ListShowcases(context.Background(), s.app.db, camp.ID)
	if err != nil || len(after) != len(before) {
		t.Fatalf("reading drafts after backfill: %v", err)
	}
	for i := range before {
		if after[i] != before[i] {
			t.Fatalf("backfill changed station %d draft", before[i].StationNo)
		}
	}
}

func TestCollaborativeArchiveCampaignManagement(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	path := "/admin/collaborative/campaigns?campaign=" + fmt.Sprint(camp.ID)
	s.post(t, path, url.Values{"action": {"archive"}}, 303)
	s.post(t, path, url.Values{"action": {"create"}, "is_default": {"1"}, "title": {"新一期"}, "deadline": {"2099-12-01T12:00:00"}}, 303)
	if other := collaborativeDefaultCampaign(t, s.app); other.ID == camp.ID || other.Archived {
		t.Fatal("new campaign must be independent of the archived one")
	}
	page := s.get(t, path, 200)
	if strings.Contains(page, "保存设置") || !strings.Contains(page, "恢复本期") || !strings.Contains(page, `value="set_default"`) {
		t.Fatal("archived campaign management offers the wrong actions")
	}
	s.post(t, path, url.Values{"action": {"set_default"}}, 303)
	if selected := collaborativeDefaultCampaign(t, s.app); selected.ID != camp.ID || !selected.Archived {
		t.Fatal("setting the default must preserve archive state")
	}
	save := url.Values{"action": {"save"}, "title": {"重新开放后修改"}, "deadline": {"2000-01-01T00:00:00"}}
	s.post(t, "/admin/collaborative/campaigns", save, 403)
	s.post(t, path, url.Values{"action": {"restore"}}, 303)
	s.post(t, path, save, 303)
	if restored := collaborativeDefaultCampaign(t, s.app); restored.Title != save.Get("title") || restored.Archived {
		t.Fatal("restoring did not re-enable edits")
	}
	if !strings.Contains(s.get(t, "/admin/collaborative/upload", 200), `name="auto_draft"`) {
		t.Fatal("student deadline must not block teacher draft uploads")
	}
}
