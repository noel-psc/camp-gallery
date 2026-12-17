package app

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/submission"
)

func inboxStationID(t *testing.T, s *testSite, student collaborative.Student) int64 {
	t.Helper()
	station, err := collaborative.GetStationByNo(context.Background(), s.app.db, student.CampaignID, student.StationNo)
	if err != nil {
		t.Fatal(err)
	}
	return station.ID
}

func collaborativeInboxAsset(t *testing.T, s *testSite, camp collaborative.Campaign, st collaborative.Student, title string) string {
	t.Helper()
	a := collaborative.Asset{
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
	s := newStudentSubmissionSite(t)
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
	finale, err := collaborative.GetStationByNo(context.Background(), s.app.db, camp.ID, 10)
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

func TestCollaborativeReassignmentDraftAndPublication(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	students := collaborativeSeedRoster(t, s, camp.ID, 2)
	first, second := students[0], students[1]
	oldID, newID := inboxStationID(t, s, first), inboxStationID(t, s, second)
	photo := collaborativeInboxAsset(t, s, camp, first, "已公开的照片")
	unpublished := collaborativeInboxAsset(t, s, camp, first, "未公开的照片")
	add := fmt.Sprintf("/admin/collaborative/inbox/add-to-draft?campaign=%d", camp.ID)
	publish := fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=", camp.ID)
	oldPage, newPage := publish+fmt.Sprint(oldID), publish+fmt.Sprint(newID)
	sh := selectStudentAsset(t, s, camp.ID, oldID, photo)
	s.post(t, oldPage, url.Values{
		"action": {"publish"}, "draft_version": {fmt.Sprint(sh.DraftVersion)}, "draft_title": {"原组成果"}, "item_asset_id": {photo},
	}, 303)
	s.post(t, add, url.Values{"asset_id": {unpublished}}, 303)
	s.post(t, add, url.Values{"asset_id": {photo}, "station_id": {fmt.Sprint(camp.FinaleID)}, "role": {"greeting_card"}}, 303)
	s.post(t, fmt.Sprintf("/admin/collaborative/students?campaign=%d", camp.ID), url.Values{
		"action": {"update_student"}, "student_id": {fmt.Sprint(first.ID)}, "name": {first.Name}, "group_no": {fmt.Sprint(second.GroupNo)},
		"original_name": {first.Name}, "original_group_no": {fmt.Sprint(first.GroupNo)},
	}, 303)

	ctx := t.Context()
	progress, err := submission.ByGroup(ctx, s.app.db, camp.ID)
	if err != nil || progress[first.GroupID] != (submission.Progress{}) || progress[second.GroupID] != (submission.Progress{Submitted: 1, Assets: 2}) {
		t.Fatalf("progress after transfer: %v, %v", progress, err)
	}
	check := func(groupID, stationID int64, want int) {
		t.Helper()
		f := collaborative.AssetFilter{CampaignID: camp.ID, GroupID: groupID, StationID: stationID, StudentID: first.ID}
		p, err := paginateCollaborativeInbox(ctx, s.app.db, f, "1")
		if err != nil || p.Total != want {
			t.Fatalf("count for %+v = %d, want %d: %v", f, p.Total, want, err)
		}
		assets, err := collaborative.ListAssets(ctx, s.app.db, f)
		if err != nil || len(assets) != want {
			t.Fatalf("assets for %+v = %v, want %d: %v", f, assets, want, err)
		}
		for _, a := range assets {
			if a.GroupID != second.GroupID || a.StationID != newID || a.GroupName != second.GroupName || a.StationName != second.StationName {
				t.Fatalf("mixed upload and current locations: %+v", a)
			}
		}
	}
	check(first.GroupID, 0, 0)
	check(0, oldID, 0)
	check(second.GroupID, newID, 2)
	inbox := s.get(t, fmt.Sprintf("/admin/collaborative/inbox?campaign=%d", camp.ID), 200)
	for _, row := range []struct {
		student collaborative.Student
		assets  int
	}{{first, 0}, {second, 2}} {
		st := row.student
		if !strings.Contains(inbox, fmt.Sprintf("%s · 第%d站 %s · %d 件", st.GroupName, st.HistoryOrder, st.StationName, row.assets)) {
			t.Fatal("station picker counts still reflect the original upload location")
		}
	}
	var group, station int64
	if err := s.app.db.QueryRow("SELECT group_id,station_id FROM group_assets WHERE id=?", photo).Scan(&group, &station); err != nil || group != first.GroupID || station != oldID {
		t.Fatalf("upload history changed: group=%d station=%d err=%v", group, station, err)
	}
	if body := s.get(t, oldPage, 200); strings.Contains(body, `name="item_asset_id"`) || strings.Contains(body, "未公开的照片") || !strings.Contains(body, "确认后重新保存草稿") {
		t.Fatal("previous group must review stale items without resubmitting them")
	}
	if body := s.get(t, publish+fmt.Sprint(camp.FinaleID), 200); !strings.Contains(body, `name="item_asset_id" value="`+photo+`"`) {
		t.Fatal("a group transfer must not remove an intentional camp selection")
	}
	old, err := collaborative.GetShowcaseByStation(ctx, s.app.db, camp.ID, oldID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := collaborative.SaveAndPublishShowcase(ctx, s.app.db, camp, old, old.DraftVersion, collaborative.DecodeDraftItems(old.DraftItemsJSON), s.app.now()); !errors.Is(err, collaborative.ErrAssetMissing) {
		t.Fatalf("publishing a stale saved draft: %v", err)
	}
	s.post(t, add, url.Values{"asset_id": {photo}, "station_id": {fmt.Sprint(oldID)}}, 409)
	for _, action := range []string{"save_draft", "publish"} {
		s.post(t, oldPage, url.Values{
			"action": {action}, "draft_version": {fmt.Sprint(old.DraftVersion)}, "draft_title": {"过期草稿"}, "item_asset_id": {unpublished},
		}, 409)
	}
	s.post(t, oldPage, url.Values{"action": {"save_draft"}, "draft_version": {fmt.Sprint(old.DraftVersion)}, "draft_title": {"重新整理"}}, 303)
	s.post(t, add, url.Values{"asset_id": {photo, unpublished}}, 303)
	if body := s.get(t, newPage, 200); strings.Count(body, `name="item_asset_id"`) != 2 || !strings.Contains(body, `name="cover_asset_id" value="`+photo+`" checked`) {
		t.Fatal("new group did not receive both selections in order")
	}
	s.post(t, newPage, url.Values{
		"action": {"publish"}, "draft_version": {"2"}, "draft_title": {"新组精选"}, "item_asset_id": {unpublished},
	}, 303)
	for _, tc := range []struct {
		id    int64
		title string
	}{{oldID, "已公开的照片"}, {newID, "未公开的照片"}} {
		sh, err := collaborative.GetShowcaseByStation(ctx, s.app.db, camp.ID, tc.id)
		if err != nil || tc.id == oldID && sh.PublishedVersionID != old.PublishedVersionID {
			t.Fatalf("wrong publication for %d: %+v %v", tc.id, sh, err)
		}
		version, err := collaborative.GetPublishedVersion(ctx, s.app.db, sh.PublishedVersionID)
		if err != nil || len(version.Items) != 1 || version.Items[0].Title != tc.title {
			t.Fatalf("wrong published snapshot: %+v, %v", version, err)
		}
	}
}

func TestCollaborativeInboxRejectsOtherSessionOwnership(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	first := collaborativeSeedRoster(t, s, camp.ID, 1)[0]
	s.post(t, fmt.Sprintf("/admin/collaborative/campaigns?campaign=%d", camp.ID), url.Values{
		"action": {"create"}, "is_default": {"1"}, "title": {"另一期"}, "deadline": {"2099-12-01T12:00:00"},
	}, 303)
	other := collaborativeDefaultCampaign(t, s.app)
	student := collaborativeSeedRoster(t, s, other.ID, 1)[0]
	foreign := collaborativeInboxAsset(t, s, other, student, "另一期照片")
	// An imported record with a mismatched student must not fall back to the
	// original group, even though both numeric references exist.
	bad := collaborativeInboxAsset(t, s, camp, first, "归属异常")
	if _, err := s.app.db.Exec("UPDATE group_assets SET student_id=? WHERE id=?", student.ID, bad); err != nil {
		t.Fatal(err)
	}
	assets, err := collaborative.ListAssets(t.Context(), s.app.db, collaborative.AssetFilter{CampaignID: camp.ID})
	if err != nil || len(assets) != 0 {
		t.Fatalf("other session's student appeared in inbox: %v, %v", assets, err)
	}
	counts, err := submission.ByGroup(t.Context(), s.app.db, camp.ID)
	if err != nil || len(counts) != 0 {
		t.Fatalf("other session's student counted as a submission: %v, %v", counts, err)
	}
	for _, id := range []string{bad, foreign} {
		s.post(t, fmt.Sprintf("/admin/collaborative/inbox/add-to-draft?campaign=%d", camp.ID), url.Values{"asset_id": {id}}, 404)
		s.post(t, fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d", camp.ID, camp.FinaleID), url.Values{
			"action": {"publish"}, "draft_title": {"全营成果"}, "draft_version": {"1"}, "item_asset_id": {id},
		}, 409)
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
