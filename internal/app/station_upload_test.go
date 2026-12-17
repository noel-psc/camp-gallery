package app

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/identity"
)

func TestStationUploadRejectsStudentProxy(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	camp := seedFlexibleCourse(t, s, collaborative.Course{Historical: true}, 0)
	student := collaborativeSeedRoster(t, s, camp.ID, 1)[0]
	path := fmt.Sprintf("/admin/collaborative/upload?campaign=%d", camp.ID)
	page := s.get(t, path+"&student="+fmt.Sprint(student.ID)+"#teacher-student", 200)
	for _, text := range []string{student.Name, student.Token, "代传", "teacher-student", "student_id", "group-preference"} {
		if text != "" && strings.Contains(page, text) {
			t.Fatal("legacy link exposed a student or a proxy upload control")
		}
	}
	if !strings.Contains(page, "请选择站点") || strings.Contains(page, " selected>") {
		t.Fatal("a student link must require an explicit station choice")
	}
	fields := map[string]string{"csrf": s.csrf, "student_id": fmt.Sprint(student.ID), "request_id": identity.Token()}
	proxy := path + "&mode=student"
	status, result, _ := collaborativeUploadMultipart(t, s.client, s.server.URL+proxy, fields, "files", "旧链接.png", tinyPNG)
	if status != 403 || result["ok"] != false {
		t.Fatalf("student proxy returned %d, %v", status, result)
	}
	c := chunkClient{testSite: s, path: proxy + "&student_id=" + fields["student_id"], id: identity.Token()}
	c.post(t, "status", 0, chunkList(tinyPNG, chunkFile{"旧链接.png", int64(len(tinyPNG))}), 403)
	s.post(t, path+"&mode=group", url.Values{"request_id": {identity.Token()}, "body": {"缺少站点"}}, 400)
	assets, err := collaborative.ListAssets(t.Context(), s.app.db, collaborative.AssetFilter{CampaignID: camp.ID})
	if err != nil || len(assets) != 0 {
		t.Fatal("an invalid destination persisted work", err)
	}
}

func TestStationUploadDestinations(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	// In the second period neither the group nor the station IDs equal their displayed numbers.
	camp := seedFlexibleCourse(t, s, collaborative.Course{Historical: true}, 0)
	path := fmt.Sprintf("/admin/collaborative/upload?campaign=%d", camp.ID)
	if page := s.get(t, path+"&group=5", 200); strings.Contains(page, " selected>") {
		t.Fatal("group ID from another period was treated as a group number")
	}
	var previous url.Values
	for i, place := range []string{"静宁", "六盘山"} {
		group, err := collaborative.GetGroupByNo(t.Context(), s.app.db, camp.ID, i+5)
		if err != nil {
			t.Fatal(err)
		}
		id := fmt.Sprint(group.ID)
		page := s.get(t, path+"&group="+id+"#teacher-group", 200)
		if !strings.Contains(page, fmt.Sprintf(" selected>第%d站 %s · 第%d组", i+5, place, i+5)) {
			t.Fatalf("wrong station selected for %s", place)
		}
		if previous != nil {
			previous.Set("group_id", id)
			s.post(t, path+"&mode=group", previous, 409)
		}
		form := url.Values{"group_id": {id}, "request_id": {identity.Token()}, "body": {place}, "auto_draft": {"1"}}
		s.post(t, path+"&mode=group", form, 303)
		s.post(t, path+"&mode=group", form, 303)
		previous = form
		assets, err := collaborative.ListAssets(t.Context(), s.app.db, collaborative.AssetFilter{CampaignID: camp.ID, GroupID: group.ID})
		if err != nil || len(assets) != 1 || assets[0].StationNo != 6-i || assets[0].StationName != place ||
			assets[0].StudentID != 0 || assets[0].Source != "teacher_group" || assets[0].Title != "站点记录" {
			t.Fatalf("wrong destination or duplicate at %s: %v", place, err)
		}
		draft, err := collaborative.GetShowcaseByStation(t.Context(), s.app.db, camp.ID, group.StationID)
		items := collaborative.DecodeDraftItems(draft.DraftItemsJSON)
		if err != nil || draft.PublishedVersionID != 0 || len(items) != 1 || items[0].AssetID != assets[0].ID {
			t.Fatalf("expected one unpublished item at %s: %v", place, err)
		}
	}
}

func TestStationUploadFinaleAndBackfill(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	camp := seedFlexibleCourse(t, s, collaborative.Course{Historical: true}, 0)
	path := fmt.Sprintf("/admin/collaborative/upload?campaign=%d", camp.ID)
	c := chunkClient{testSite: s, path: path + "&mode=camp", id: identity.Token()}
	data := buildMinimalMP4()
	c.status(t, chunkList(data, chunkFile{"全营活动.mp4", int64(len(data))}), 0)
	c.post(t, "part", 0, data, 200)
	c.post(t, "finish", 0, []byte(`{"auto_draft":"1"}`), 200)
	before, err := collaborative.GetShowcaseByStation(t.Context(), s.app.db, camp.ID, camp.FinaleID)
	if err != nil || before.StationName != "永坪" || before.GroupID != 0 || len(collaborative.DecodeDraftItems(before.DraftItemsJSON)) != 1 || before.PublishedVersionID != 0 {
		t.Fatal("video was not saved to the private camp draft", err)
	}
	if _, err := s.app.db.Exec("UPDATE collaborative_sessions SET archived=1 WHERE id=?", camp.ID); err != nil {
		t.Fatal(err)
	}
	page := s.get(t, path+"#teacher-camp", 200)
	if strings.Contains(page, "auto_draft") || !strings.Contains(page, "确认补录到本期活动") {
		t.Fatal("archived period must offer confirmed backfill only")
	}
	form := url.Values{"body": {"补录全营活动"}, "request_id": {identity.Token()}, "auto_draft": {"1"}}
	s.post(t, c.path, form, 403)
	form.Set("backfill_confirm", "1")
	s.post(t, c.path, form, 303)
	after, err := collaborative.GetShowcaseByStation(t.Context(), s.app.db, camp.ID, camp.FinaleID)
	if err != nil || before != after {
		t.Fatal("backfill changed the camp draft", err)
	}
	assets, err := collaborative.ListAssets(t.Context(), s.app.db, collaborative.AssetFilter{CampaignID: camp.ID, StationID: camp.FinaleID, Source: "teacher_camp"})
	if err != nil || len(assets) != 2 || assets[0].Title != "全营记录" {
		t.Fatal("expected the video and the confirmed backfill at the finale", err)
	}
}
