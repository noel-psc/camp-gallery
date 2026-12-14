package main

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestCollaborativeCustomCoursePages(t *testing.T) {
	s := newTestSite(t)
	ctx := context.Background()
	tx, err := s.app.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	id, err := seedProjectSession(ctx, tx, "collaborative", "校园植物调查", "2027-04-01", "2027-04-30T12:00:00+08:00", 0, 0, time.Now(), courseSettings{Groups: 2, Stations: 12, Map: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`UPDATE session_stations SET name='标本课',story='观察叶脉',map_x=321,map_y=222 WHERE campaign_id=? AND station_no=11`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`UPDATE session_pages SET title='春季观察日记' WHERE kind='collaborative' AND activity_id=?`, id); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	camp, err := getCollaborativeCampaignByID(ctx, s.app.db, id)
	if err != nil {
		t.Fatal(err)
	}
	share := "/c/" + camp.ShareToken
	check := func(path string, want ...string) string {
		t.Helper()
		page := s.get(t, path, 200)
		for _, word := range []string{"红联", "红色研学", "长征", "永坪", "十站", "九个小组", "三维沙盘", "vendor/map-", "collaborative-map-three.mjs"} {
			if strings.Contains(page, word) {
				t.Errorf("%s: unexpected historical content %q", path, word)
			}
		}
		for _, word := range want {
			if !strings.Contains(page, word) {
				t.Errorf("%s: missing %q", path, word)
			}
		}
		return page
	}
	route := check(share+"?station=11", "春季观察日记", "12 个站点", "2 个学习小组", "站点示意图", `cx="321" cy="222"`, `data-station-panel="11"`, share+"/station/12")
	if strings.Contains(route, `data-station-panel="11" hidden`) {
		t.Error("the requested teaching station was hidden")
	}
	check(share+"/about", "2 个小组，12 个站点", share+"/station/12")
	check(share+"/book", "查看课程站点")
	for _, path := range []string{"/station/11", "/present?station=11"} {
		page := check(share+path, "教学站", "观察叶脉")
		if strings.Contains(page, "成果正在整理") || strings.Contains(page, `id="works"`) {
			t.Errorf("%s: teaching station should not request a submission", path)
		}
	}
	check(share+"/present?station=1", share+"/present?station=12")
	check(share+"/station/12", "全营成果正在整理")
	s.get(t, share+"/station/13", 404)
	if strings.Contains(check(share+"/works", "第1组", "第2组", "全营成果正在整理"), "标本课") {
		t.Error("unassigned lesson counted as a group")
	}
	if _, _, _, err := commitCollaborativeRoster(ctx, s.app.db, id, "一班,001,小明,1", false); err != nil {
		t.Fatal(err)
	}
	students, err := listCollaborativeStudents(ctx, s.app.db, id)
	if err != nil || len(students) != 1 {
		t.Fatalf("expected one student: %v", err)
	}
	check("/m/"+students[0].Token, "春季观察日记", "小明 的个人空间")
	for _, course := range []CollaborativeCampaign{camp, collaborativeDefaultCampaign(t, s.app)} {
		if _, err := s.app.db.Exec(`UPDATE collaborative_sessions SET map_enabled=0 WHERE id=?`, course.ID); err != nil {
			t.Fatal(err)
		}
		path := "/c/" + course.ShareToken
		page := s.get(t, path, 200)
		if strings.Contains(page, "collaborative-map-workspace") || !strings.Contains(page, path+"/station/2") || !strings.Contains(page, "站点快速列表") {
			t.Errorf("%s: map disabled should retain station navigation", path)
		}
	}
}

func TestCollaborativeExhibitProgressAndFilters(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	share := "/c/" + camp.ShareToken
	works := share + "/works"
	for _, path := range []string{works, share + "/station/10", share + "/present?station=10"} {
		page := s.get(t, path, 200)
		if !strings.Contains(page, "全营成果正在整理") || strings.Contains(page, "本组") || strings.Contains(page, "第10组") {
			t.Errorf("%s: incorrect unpublished finale", path)
		}
	}
	page := s.get(t, works, 200)
	if !strings.Contains(page, "站点故事") || strings.Contains(page, "查看完整成果") {
		t.Error("no published groups: direct readers to station stories")
	}
	ctx := context.Background()
	publish := func(no int) {
		t.Helper()
		st, err := getCollaborativeStationByNo(ctx, s.app.db, camp.ID, no)
		if err != nil {
			t.Fatal(err)
		}
		sh, err := getCollaborativeShowcaseByStation(ctx, s.app.db, camp.ID, st.ID)
		if err != nil {
			t.Fatal(err)
		}
		s.post(t, fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d", camp.ID, st.ID), url.Values{
			"showcase_id":      {fmt.Sprint(sh.ID)},
			"draft_version":    {fmt.Sprint(sh.DraftVersion)},
			"draft_title":      {st.Name + "小记"},
			"draft_reflection": {st.Name + "创作心得"},
			"action":           {"publish"},
		}, 303)
	}
	publish(5)
	publish(6)
	page = s.get(t, works, 200)
	if strings.Count(page, "查看完整成果") != 2 || !strings.Contains(page, "正在整理的 7 个小组") ||
		!strings.Contains(page, "静宁创作心得") || strings.Index(page, "静宁小记") >= strings.Index(page, "六盘山小记") {
		t.Error("missing highlights, progress or historical order")
	}
	for _, tc := range []struct {
		query string
		want  bool
	}{
		{"group=6&station=6&kind=note", true},
		{"group=6&station=5", false},
		{"station=6&kind=image", false},
		{"group=6&kind=video", false},
		{"station=6&kind=doc", false},
	} {
		page := s.get(t, works+"?"+tc.query, 200)
		if strings.Contains(page, "静宁小记") != tc.want || strings.Contains(page, "六盘山小记") {
			t.Errorf("incorrect results for %q", tc.query)
		}
	}
	for _, no := range []int{1, 2, 3, 4, 7, 8, 9, 10} {
		publish(no)
	}
	page = s.get(t, works, 200)
	if strings.Count(page, "查看完整成果") != 9 || strings.Contains(page, "正在整理") || !strings.Contains(page, "全营成果：永坪小记") {
		t.Error("completed gallery should separate the finale and omit the progress list")
	}
}
