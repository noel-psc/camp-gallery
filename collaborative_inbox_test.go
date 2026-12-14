package main

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"
)

func inboxStationID(t *testing.T, s *testSite, student CollaborativeStudent) int64 {
	t.Helper()
	station, err := getCollaborativeStationByNo(context.Background(), s.app.db, student.CampaignID, student.StationNo)
	if err != nil {
		t.Fatal(err)
	}
	return station.ID
}

func collaborativeInboxAsset(t *testing.T, s *testSite, camp CollaborativeCampaign, st CollaborativeStudent, title string) string {
	t.Helper()
	a := CollaborativeAsset{
		CampaignID: camp.ID, StudentID: st.ID, GroupID: st.GroupID, StationID: inboxStationID(t, s, st),
		Scope: "student", Source: "teacher_for_student", Kind: "image", Title: title,
	}
	target := collaborativeUploadTarget{Campaign: camp, IsTeacher: true, Source: a.Source, Scope: a.Scope}
	if err := insertCollaborativeAssetForTarget(context.Background(), s.app.db, target, &a, s.app.now()); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprint(a.ID)
}

func TestCollaborativeInboxFilterPageAndReturn(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	students := collaborativeSeedRoster(t, s, camp.ID, 2)
	st := students[0]
	first := collaborativeInboxAsset(t, s, camp, st, "最早的照片")
	for range collaborativeInboxPageSize {
		collaborativeInboxAsset(t, s, camp, st, "较新的照片")
	}
	collaborativeInboxAsset(t, s, camp, students[1], "另一位学生的照片")
	filter := fmt.Sprintf("/admin/collaborative/inbox?campaign=%d&group=%d&kind=image&page=", camp.ID, st.GroupID)
	rest := fmt.Sprintf("&source=teacher_for_student&station=%d&student=%d", inboxStationID(t, s, st), st.ID)
	page1, page2 := filter+"1"+rest, filter+"2"+rest
	escape := func(path string) string { return strings.ReplaceAll(path, "&", "&amp;") }
	body := s.get(t, page1, 200)
	if !strings.Contains(body, `href="`+escape(page2)+`"`) || strings.Contains(body, "最早的照片") ||
		strings.Contains(body, "另一位学生的照片") || strings.Count(body, `class="collaborative-media-item"`) != collaborativeInboxPageSize {
		t.Fatal("first page does not contain only the latest matching assets and a filtered next link")
	}
	body = s.get(t, page2+"&notice=old", 200)
	if !strings.Contains(body, `href="`+escape(page1)+`"`) || !strings.Contains(body, "最早的照片") || strings.Contains(body, "较新的照片") {
		t.Fatal("incorrect second page or previous link")
	}
	// Batch add, single add, greeting card and delete must all return to the same filtered page.
	if strings.Count(body, `name="return_to" value="`+escape(page2)+`"`) != 4 {
		t.Fatal("actions lost filters/page or carried over an old notice")
	}
	for _, path := range []string{"/admin/collaborative/inbox/add-to-draft", "/admin/collaborative/assets/" + first} {
		resp, err := s.client.PostForm(s.server.URL+path+"?campaign="+fmt.Sprint(camp.ID), url.Values{
			"csrf": {s.csrf}, "return_to": {page2}, "asset_id": {first}, "action": {"delete"},
		})
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 303 || !strings.HasPrefix(resp.Header.Get("Location"), page2+"&notice=") {
			t.Fatalf("unexpected return after %s: %d %s", path, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
	body = s.get(t, page2, 200)
	if !strings.Contains(body, "较新的照片") || strings.Contains(body, "最早的照片") || strings.Contains(body, "上一页") {
		t.Fatal("deleting the only item on the last page should show the last remaining page")
	}
}

func TestCollaborativeInboxBatchGroupsAndKeepsDraft(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	students := collaborativeSeedRoster(t, s, camp.ID, 2)
	first := collaborativeInboxAsset(t, s, camp, students[0], "原封面")
	second := collaborativeInboxAsset(t, s, camp, students[1], "另一站")
	third := collaborativeInboxAsset(t, s, camp, students[0], "新照片")
	fourth := collaborativeInboxAsset(t, s, camp, students[0], "另一张新照片")
	add := fmt.Sprintf("/admin/collaborative/inbox/add-to-draft?campaign=%d", camp.ID)
	publish := fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=", camp.ID)
	station1 := publish + fmt.Sprint(inboxStationID(t, s, students[0]))
	station2 := publish + fmt.Sprint(inboxStationID(t, s, students[1]))
	s.post(t, station1, url.Values{
		"action": {"save_draft"}, "draft_title": {"原始标题"}, "draft_version": {"1"},
		"item_asset_id": {first}, "cover_asset_id": {first}, "item_caption_" + first: {"保留这条说明"},
	}, 303)
	batch := url.Values{
		"batch": {"1"}, "asset_id": {fourth, first, second, third, second, fourth},
		"station_no": {"10"}, "role": {"greeting_card"},
	}
	s.post(t, add, batch, 303)
	s.post(t, add, batch, 303)
	item := func(id string) string { return `name="item_asset_id" value="` + id + `"` }
	body := s.get(t, station1, 200)
	if strings.Count(body, `name="item_asset_id"`) != 3 || !strings.Contains(body, `name="draft_version" value="3"`) ||
		!strings.Contains(body, `value="原始标题"`) || !strings.Contains(body, `value="保留这条说明"`) ||
		!strings.Contains(body, `name="cover_asset_id" value="`+first+`" checked`) ||
		strings.Index(body, item(first)) < 0 || strings.Index(body, item(fourth)) <= strings.Index(body, item(first)) ||
		strings.Index(body, item(third)) <= strings.Index(body, item(fourth)) {
		t.Fatal("repeated batch must keep original order, cover and caption, and append new items only once in request order")
	}
	body = s.get(t, station2, 200)
	if strings.Count(body, `name="item_asset_id"`) != 1 || !strings.Contains(body, item(second)) ||
		!strings.Contains(body, `name="cover_asset_id" value="`+second+`" checked`) {
		t.Fatal("second station did not get its own draft and cover")
	}
	finale, err := getCollaborativeStationByNo(context.Background(), s.app.db, camp.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	finalePage := publish + fmt.Sprint(finale.ID)
	if strings.Contains(s.get(t, finalePage, 200), `name="item_asset_id"`) {
		t.Fatal("batch must not redirect assets to a supplied station")
	}
	s.post(t, add, url.Values{"asset_id": {first}, "station_no": {"10"}, "role": {"greeting_card"}}, 303)
	body = s.get(t, finalePage, 200)
	if !strings.Contains(body, item(first)) || !strings.Contains(body, `value="greeting_card" selected`) {
		t.Fatal("single-item greeting card operation lost")
	}
}

func TestCollaborativeInboxMissingAssetAndAtomicity(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	students := collaborativeSeedRoster(t, s, camp.ID, 2)
	one := collaborativeInboxAsset(t, s, camp, students[0], "第一站")
	two := collaborativeInboxAsset(t, s, camp, students[1], "第二站")
	lost := collaborativeInboxAsset(t, s, camp, students[1], "待移除")
	kept := collaborativeInboxAsset(t, s, camp, students[1], "保留")
	add := fmt.Sprintf("/admin/collaborative/inbox/add-to-draft?campaign=%d", camp.ID)
	s.post(t, add, url.Values{"asset_id": {lost, kept}}, 303)
	s.post(t, fmt.Sprintf("/admin/collaborative/assets/%s?campaign=%d", lost, camp.ID), url.Values{"action": {"delete"}}, 303)
	s.post(t, add, url.Values{"batch": {"1"}}, 400)
	s.post(t, add, url.Values{"asset_id": {one, "bad"}}, 400)
	s.post(t, add, url.Values{"asset_id": {one, lost}}, 404)
	s.post(t, add, url.Values{"asset_id": {one, two}}, 409)
	publish := fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=", camp.ID)
	if strings.Contains(s.get(t, publish+fmt.Sprint(inboxStationID(t, s, students[0])), 200), `name="item_asset_id"`) {
		t.Fatal("a failed batch must roll back the first station")
	}
	body := s.get(t, publish+fmt.Sprint(inboxStationID(t, s, students[1])), 200)
	if !strings.Contains(body, "确认后重新保存草稿") || strings.Contains(body, `name="item_asset_id" value="`+lost+`"`) ||
		strings.Contains(body, `name="item_caption_`+lost+`"`) || strings.Contains(body, `name="cover_asset_id" value="`+lost+`"`) ||
		!strings.Contains(body, `name="item_asset_id" value="`+kept+`"`) || !strings.Contains(body, `data-draft-num>1.</span> 保留`) {
		t.Fatal("missing entries should warn without submitting stale data or disturbing remaining rows")
	}
}
