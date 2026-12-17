package app

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/database"
	"sweet-camp/internal/identity"
	"sweet-camp/internal/project"
)

func seedFlexibleCourse(t *testing.T, s *testSite, course collaborative.Course, source int64) collaborative.Campaign {
	t.Helper()
	ctx := context.Background()
	tx, err := s.app.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	id, err := project.SeedSession(ctx, tx, "collaborative", "植物观察", "2027-04-01", "2099-04-30T12:00:00+08:00", source, 0, s.app.now(), course)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	camp, err := collaborative.GetCampaignByID(ctx, s.app.db, id)
	if err != nil {
		t.Fatal(err)
	}
	return camp
}

func TestFlexibleCourseDefaultsUpgrade(t *testing.T) {
	s := newTestSite(t)
	ctx := context.Background()
	old := collaborativeDefaultCampaign(t, s.app)
	tx, err := s.app.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DROP TABLE course_defaults; ALTER TABLE collaborative_sessions DROP COLUMN groups_only;`); err != nil {
		t.Fatal(err)
	}
	if err := database.MigrateProjectDefaults(tx); err != nil {
		t.Fatal(err)
	}
	var projectID int64
	if err := tx.QueryRow(`SELECT project_id FROM project_sessions WHERE kind='collaborative' AND activity_id=?`, old.ID).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`UPDATE course_defaults SET groups_count=3,stations_count=7,historical=0 WHERE project_id=?`, projectID); err != nil {
		t.Fatal(err)
	}
	if err := database.MigrateFlexibleCourses(tx); err != nil {
		t.Fatal(err)
	}
	got, err := project.LoadCourse(ctx, tx, projectID)
	if err != nil || got != (collaborative.Course{Groups: 3, Stations: 7, Map: true}) {
		t.Fatalf("overwrote defaults with first session: %+v, %v", got, err)
	}
	settings, err := readCourse(url.Values{"course": {"groups"}, "groups": {"2"}, "no_finale": {"1"}, "map": {"1"}}, got)
	if err != nil {
		t.Fatal(err)
	}
	if err := project.SaveCourse(ctx, tx, projectID, settings); err != nil {
		t.Fatal(err)
	}
	if err := database.MigrateFlexibleCourses(tx); err != nil {
		t.Fatal(err)
	}
	got, err = project.LoadCourse(ctx, tx, projectID)
	if err != nil || got != (collaborative.Course{Groups: 2, Stations: 2, GroupsOnly: true, NoFinale: true}) {
		t.Fatalf("failed to retain a mapless course: %+v, %v", got, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if current, err := collaborative.GetCampaignByShare(ctx, s.app.db, old.ShareToken); err != nil || current != old {
		t.Fatalf("original public course changed: %+v, %v", current, err)
	}
}

func TestGroupsOnlyIndependentDraftsAndPublication(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	ctx := context.Background()
	camp := seedFlexibleCourse(t, s, collaborative.Course{Groups: 2, GroupsOnly: true, NoFinale: true, Map: true}, 0)
	path := func(route string) string { return fmt.Sprintf("/admin/collaborative%s?campaign=%d", route, camp.ID) }
	if _, err := s.app.db.Exec(`UPDATE project_sessions SET task='观察叶脉' WHERE kind='collaborative' AND activity_id=?`, camp.ID); err != nil {
		t.Fatal(err)
	}
	students := collaborativeSeedRoster(t, s, camp.ID, 2)
	s.post(t, path("/groups"), url.Values{"group_id": {fmt.Sprint(students[0].GroupID)}, "name": {"银杏组"}}, 303)
	s.post(t, path("/campaigns"), url.Values{"action": {"save"}, "title": {camp.Title}, "deadline": {"2099-04-30T12:00"}, "map_enabled": {"1"}}, 303)
	s.post(t, path("/stations"), url.Values{"name": {"不应修改"}, "station_id": {fmt.Sprint(inboxStationID(t, s, students[0]))}, "history_order": {"1"}}, 400)
	s.get(t, path("/stations"), 303)
	first := collaborativeInboxAsset(t, s, camp, students[0], "银杏叶")
	second := collaborativeInboxAsset(t, s, camp, students[1], "枫叶")
	s.post(t, path("/upload")+"&mode=camp", url.Values{"body": {"不应保存"}, "request_id": {identity.Token()}}, 400)
	s.post(t, path("/inbox/add-to-draft"), url.Values{"asset_id": {second}, "role": {"greeting_card"}, "station_no": {"2"}}, 400)
	s.post(t, path("/inbox/add-to-draft"), url.Values{"asset_id": {first, second}}, 303)
	list := func(c collaborative.Campaign) []collaborative.Showcase {
		t.Helper()
		drafts, err := collaborative.ListShowcases(ctx, s.app.db, c.ID)
		if err != nil || len(drafts) != 2 {
			t.Fatalf("two separate drafts expected: %+v, %v", drafts, err)
		}
		return drafts
	}
	drafts := list(camp)
	for i, id := range []string{first, second} {
		items := collaborative.DecodeDraftItems(drafts[i].DraftItemsJSON)
		if drafts[i].GroupID != students[i].GroupID || len(items) != 1 || fmt.Sprint(items[0].AssetID) != id || items[0].Role != "gallery" {
			t.Fatalf("wrong draft owner or role: %+v", drafts[i])
		}
	}
	if drafts[0].DraftTitle != "银杏组成果" {
		t.Fatalf("group name not reflected in draft: %q", drafts[0].DraftTitle)
	}
	s.get(t, path(""), 303)
	for _, route := range []string{"/campaigns", "/groups", "/students", "/upload", "/inbox", "/publish", "/publish/preview"} {
		body := s.get(t, path(route), 200)
		if route == "/students" && !strings.Contains(body, "/admin/collaborative/qr-zip") {
			t.Fatal("missing student QR download")
		}
		if !strings.Contains(body, "</html>") || (route == "/campaigns" && !strings.Contains(body, "观察叶脉")) {
			t.Fatalf("incomplete page: %s", route)
		}
		for _, word := range []string{"站点", "第1站", "第2站", "本站", "全营", "贺卡", "课程地图", "教师代传及小组/", "银杏组 · 银杏组"} {
			if strings.Contains(body, word) {
				t.Errorf("%s: unexpected %q", route, word)
			}
		}
	}
	publish := path("/publish") + "&station=" + fmt.Sprint(drafts[0].StationID)
	form := url.Values{"action": {"publish"}, "draft_version": {fmt.Sprint(drafts[0].DraftVersion)}, "draft_title": {"叶脉记录"}, "item_asset_id": {first}}
	form.Set("item_role_"+first, "greeting_card")
	s.post(t, publish, form, 400)
	form.Del("item_role_" + first)
	s.post(t, publish, form, 303)
	after := list(camp)
	if after[0].PublishedVersionID == 0 || after[1] != drafts[1] {
		t.Fatal("publishing one group changed another group's draft or publication")
	}
	clone := seedFlexibleCourse(t, s, collaborative.Course{Historical: true}, camp.ID)
	copied := list(clone)
	if !clone.GroupsOnly || !clone.NoFinale || clone.MapEnabled || copied[0].GroupName != "银杏组" || copied[0].StationName != "银杏组" || copied[0].PublishedVersionID != 0 || copied[0].DraftTitle != "" {
		t.Fatalf("incorrect copied configuration: %+v, %+v", clone, copied)
	}
}

func TestFlexibleCourseFinaleTargets(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	ctx := context.Background()
	for _, form := range []url.Values{
		{"course": {"custom"}, "groups": {"1"}, "stations": {"1"}, "no_finale": {"1"}},
		{"course": {"custom"}, "groups": {"2"}, "stations": {"4"}, "no_finale": {"1"}},
		{"course": {"history"}, "no_finale": {"1"}},
	} {
		course, err := readCourse(form, collaborative.Course{})
		if err != nil {
			t.Fatal(err)
		}
		camp := seedFlexibleCourse(t, s, course, 0)
		drafts, err := collaborative.ListShowcases(ctx, s.app.db, camp.ID)
		if err != nil || !camp.NoFinale || len(drafts) != course.Groups {
			t.Fatalf("unexpected camp target: %+v, %v", camp, err)
		}
		last, err := collaborative.GetStationByNo(ctx, s.app.db, camp.ID, course.Stations)
		if err != nil || last.IsFinale || (camp.Historical && (last.Name != "永坪" || strings.Contains(last.TaskSummary, "贺卡"))) {
			t.Fatalf("incorrect final lesson: %+v, %v", last, err)
		}
		target := collaborativeUploadTarget{IsTeacher: true, Scope: "camp", Campaign: camp}
		if code, _ := s.app.resolveCollaborativeUploadTarget(ctx, &target, form.Get); code != 400 {
			t.Fatalf("accepted a camp upload without a finale: %v", form)
		}
	}
	for _, course := range []collaborative.Course{{GroupsOnly: true, Groups: 2}, {Groups: 2, Stations: 4}} {
		camp := seedFlexibleCourse(t, s, course, 0)
		if !course.GroupsOnly {
			// The highest-numbered station is a lesson, not the finale.
			if _, err := s.app.db.Exec(`UPDATE session_stations SET station_no=5 WHERE campaign_id=? AND station_no=3`, camp.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := s.app.db.Exec(`UPDATE session_stations SET station_no=3 WHERE id=?`, camp.FinaleID); err != nil {
				t.Fatal(err)
			}
			if _, err := s.app.db.Exec(`UPDATE session_stations SET station_no=4 WHERE campaign_id=? AND station_no=5`, camp.ID); err != nil {
				t.Fatal(err)
			}
		}
		path := fmt.Sprintf("/admin/collaborative/upload?campaign=%d", camp.ID)
		body := s.get(t, path, 200)
		if !strings.Contains(body, "全营上传") || (course.GroupsOnly && strings.Contains(body, "全营成果 · 第")) || (!course.GroupsOnly && !strings.Contains(body, "全营成果 · 第 4 站")) {
			t.Fatal("wrong teacher upload target")
		}
		s.post(t, path+"&mode=camp", url.Values{"body": {"观察总结"}, "request_id": {identity.Token()}, "auto_draft": {"1"}}, 303)
		draft, err := collaborative.GetShowcaseByStation(ctx, s.app.db, camp.ID, camp.FinaleID)
		if err != nil || draft.Scope != "camp" || len(collaborative.DecodeDraftItems(draft.DraftItemsJSON)) != 1 || (course.GroupsOnly && draft.DraftTitle != "全营成果") {
			t.Fatalf("camp upload not in the actual finale: %+v, %v", draft, err)
		}
	}
}
