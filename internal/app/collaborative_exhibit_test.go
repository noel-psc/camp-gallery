package app

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/identity"
	"sweet-camp/internal/project"
)

func TestCollaborativeCustomCoursePages(t *testing.T) {
	s := newTestSite(t)
	ctx := context.Background()
	tx, err := s.app.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	id, err := project.SeedSession(ctx, tx, "collaborative", "校园植物调查", "2027-04-01", "2027-04-30T12:00:00+08:00", 0, 0, time.Now(), collaborative.Course{Groups: 2, Stations: 12, Map: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`UPDATE session_stations SET name='标本课',story='观察叶脉',map_x=321,map_y=222 WHERE campaign_id=? AND station_no=11`, id); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	camp, err := collaborative.GetCampaignByID(ctx, s.app.db, id)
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
	route := check(share+"?station=11", "校园植物调查", "12 个站点", "2 个学习小组", "站点示意图", `cx="321" cy="222"`, `data-station-panel="11"`, share+"/station/12")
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
	if _, _, _, err := collaborative.CommitRoster(ctx, s.app.db, id, "一班,001,小明,1", false); err != nil {
		t.Fatal(err)
	}
	students, err := collaborative.ListStudents(ctx, s.app.db, id)
	if err != nil || len(students) != 1 {
		t.Fatalf("expected one student: %v", err)
	}
	check("/m/"+students[0].Token, students[0].Name, "第1站")
	for _, course := range []collaborative.Campaign{camp, collaborativeDefaultCampaign(t, s.app)} {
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

func seedExhibitCourse(t *testing.T, s *testSite, settings collaborative.Course) collaborative.Campaign {
	t.Helper()
	tx, err := s.app.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	id, err := project.SeedSession(t.Context(), tx, "collaborative", "植物观察", "2027-04-01", "2099-04-30T12:00:00+08:00", 0, 0, s.app.now(), settings)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`UPDATE project_sessions SET task='观察两片不同的叶子' WHERE kind='collaborative' AND activity_id=?`, id); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	camp, err := collaborative.GetCampaignByID(t.Context(), s.app.db, id)
	if err != nil {
		t.Fatal(err)
	}
	return camp
}

func TestCollaborativeGroupsOnlyExhibit(t *testing.T) {
	for _, noFinale := range []bool{true, false} {
		t.Run(fmt.Sprintf("noFinale=%t", noFinale), func(t *testing.T) {
			s := newTestSite(t)
			s.login(t)
			camp := seedExhibitCourse(t, s, collaborative.Course{Groups: 2, GroupsOnly: true, NoFinale: noFinale})
			share := "/c/" + camp.ShareToken
			check := func(path string, want ...string) string {
				t.Helper()
				page := s.get(t, path, 200)
				for _, word := range []string{"站点", "路线", "第1站", "第2站", "地图", "本站", "切站", "终点", "上一站", "下一站", "/station/", "?station=", `name="station"`, `data-mode="history"`, "请向老师确认今天要交什么"} {
					if strings.Contains(page, word) {
						t.Errorf("%s: unexpected %q in group course", path, word)
					}
				}
				if noFinale && (strings.Contains(page, "全营") || strings.Contains(page, "/finale") || strings.Contains(page, `data-mode="finale"`)) {
					t.Errorf("%s: offered a finale", path)
				}
				if strings.HasPrefix(path, share) && strings.Contains(page, "观察两片不同的叶子") {
					t.Errorf("%s: leaked student task", path)
				}
				for _, word := range want {
					if !strings.Contains(page, word) {
						t.Errorf("%s: missing %q", path, word)
					}
				}
				return page
			}
			check(share, "植物观察", share+"/group/1", share+"/group/2")
			check(share+"/about", "2 个小组")
			check(share+"/book", "查看小组作品")
			check(share+"/present?group=2", "本组成果正在整理", share+"/group/2")
			s.get(t, share+"/group/3", 404)
			s.get(t, share+"/present?group=3", 404)
			if noFinale {
				s.get(t, share+"/finale", 404)
				s.get(t, share+"/present?finale=1", 404)
			} else {
				check(share+"/finale", "全营成果正在整理", share+"/present?finale=1")
				check(share+"/present?finale=1", "全营成果正在整理", share+"/present?group=1")
			}
			students := collaborativeSeedRoster(t, s, camp.ID, 2)
			for _, student := range students {
				space := "/m/" + student.Token
				check(space, "观察两片不同的叶子", student.GroupName)
				note := student.GroupName + "的观察记录"
				s.post(t, space+"/upload", url.Values{"request_id": {identity.Token()}, "title": {"叶脉"}, "body": {note}}, 303)
				assets, err := collaborative.ListAssets(t.Context(), s.app.db, collaborative.AssetFilter{CampaignID: camp.ID, StudentID: student.ID})
				if err != nil || len(assets) != 1 || assets[0].GroupID != student.GroupID {
					t.Fatalf("%s: wrong upload target: %v, %v", student.GroupName, assets, err)
				}
				sh := selectStudentAsset(t, s, camp.ID, assets[0].StationID, fmt.Sprint(assets[0].ID))
				s.post(t, fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d", camp.ID, assets[0].StationID), url.Values{
					"action": {"publish"}, "draft_title": {student.GroupName + "的发现"}, "draft_version": {fmt.Sprint(sh.DraftVersion)}, "item_asset_id": {fmt.Sprint(assets[0].ID)},
				}, 303)
				check(space, note, "已入选公开成果")
			}
			check(share, "第1组的发现", "第2组的发现", share+"/group/2#works")
			check(share+"/book", "第1组的观察记录", "第2组的观察记录", share+"/group/2#works")
			for _, path := range []string{"/works?group=2&station=1", "/group/2", "/station/2", "/present?group=2", "/present?station=2"} {
				page := check(share+path, "第2组的发现", "第2组的观察记录")
				if strings.Contains(page, "第1组的观察记录") {
					t.Errorf("%s: mixed group publications", path)
				}
			}
			if !noFinale {
				s.post(t, fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d", camp.ID, camp.FinaleID), url.Values{
					"action": {"publish"}, "draft_title": {"共同标本册"}, "draft_version": {"1"}, "draft_summary": {"全班采集"},
				}, 303)
				check(share, "全营成果：共同标本册", share+"/finale")
				check(share+"/book", "共同标本册", share+"/finale#works")
				check(share+"/present?finale=1", "共同标本册", share+"/finale")
			}
			data := s.get(t, fmt.Sprintf("/admin/collaborative/export?campaign=%d", camp.ID), 200)
			files := exportContents(t, strings.NewReader(data), int64(len(data)))
			for _, name := range []string{"学生名单.csv", "素材与成果关联清单.csv", "发布条目清单.csv"} {
				if !strings.Contains(files[name], "小组号") || strings.Contains(files[name], "站") {
					t.Errorf("%s: expected group metadata, got %s", name, files[name])
				}
			}
			if !strings.Contains(files["已发布成果/第2组/成果说明.txt"], "第2组的发现") || !strings.Contains(files["素材与成果关联清单.csv"], "第2组/v1/") {
				t.Error("missing group snapshot or reference")
			}
			if _, found := files["已发布成果/全营成果/成果说明.txt"]; found == noFinale {
				t.Error("incorrect finale in export")
			}
		})
	}
}

func TestCollaborativeGroupsOnlyChunkTransfer(t *testing.T) {
	s := newTestSite(t)
	camp := seedExhibitCourse(t, s, collaborative.Course{Groups: 2, GroupsOnly: true, NoFinale: true})
	student := collaborativeSeedRoster(t, s, camp.ID, 1)[0]
	c := chunkClient{testSite: s, path: "/m/" + student.Token + "/upload", id: identity.Token()}
	manifest := chunkList(tinyPNG, chunkFile{"叶片.png", int64(len(tinyPNG))})
	c.status(t, manifest, 0)
	c.post(t, "part", 0, tinyPNG, 200)
	roster := fmt.Sprintf("%s,%s,%s,2", student.ClassName, student.StudentCode, student.Name)
	if _, updated, _, err := collaborative.CommitRoster(t.Context(), s.app.db, camp.ID, roster, true); err != nil || updated != 1 {
		t.Fatal(updated, err)
	}
	c.post(t, "finish", 0, []byte(`{}`), 409)
	c.status(t, manifest, 0)
	c.post(t, "part", 0, tinyPNG, 200)
	c.post(t, "finish", 0, []byte(`{}`), 200)
	assets, err := collaborative.ListAssets(t.Context(), s.app.db, collaborative.AssetFilter{CampaignID: camp.ID, StudentID: student.ID})
	if err != nil || len(assets) != 1 || assets[0].GroupNo != 2 || assets[0].StationNo != 2 {
		t.Fatalf("resumed student upload did not follow group transfer: %v, %v", assets, err)
	}
}

func TestCollaborativeRouteWithoutFinale(t *testing.T) {
	s := newTestSite(t)
	for _, settings := range []collaborative.Course{
		{Groups: 2, Stations: 2, Map: true, NoFinale: true},
		{Historical: true, Map: true, NoFinale: true},
	} {
		camp := seedExhibitCourse(t, s, settings)
		share := "/c/" + camp.ShareToken
		last := fmt.Sprint(camp.StationCount)
		for _, path := range []string{"", "/works", "/book", "/about", "/station/" + last, "/present?station=" + last} {
			page := s.get(t, share+path, 200)
			if strings.Contains(page, "全营") || strings.Contains(page, `data-mode="finale"`) || strings.Contains(page, "永坪终点") {
				t.Errorf("%s: unexpected finale", path)
			}
			if path == "" && !strings.Contains(page, share+"/station/"+last) {
				t.Error("missing last lesson")
			}
			if strings.HasPrefix(path, "/station/") || strings.HasPrefix(path, "/present") {
				if settings.Historical && (!strings.Contains(page, "教学站") || !strings.Contains(page, "永坪") || strings.Contains(page, "成果正在整理")) {
					t.Errorf("%s: historical lesson misclassified", path)
				}
				if !settings.Historical && !strings.Contains(page, "本组成果正在整理") {
					t.Errorf("%s: last group missing", path)
				}
			}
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
	if !strings.Contains(page, "站点故事") || strings.Contains(page, `#works"`) {
		t.Error("no published groups: direct readers to station stories")
	}
	ctx := context.Background()
	publish := func(no int) {
		t.Helper()
		st, err := collaborative.GetStationByNo(ctx, s.app.db, camp.ID, no)
		if err != nil {
			t.Fatal(err)
		}
		sh, err := collaborative.GetShowcaseByStation(ctx, s.app.db, camp.ID, st.ID)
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
	if strings.Count(page, `#works"`) != 2 || !strings.Contains(page, "正在整理的 7 个小组") ||
		!strings.Contains(page, "静宁创作心得") || strings.Index(page, "静宁小记") >= strings.Index(page, "六盘山小记") {
		t.Error("missing highlights, progress or historical order")
	}
	for _, tc := range []struct {
		query string
		want  string
	}{
		{"group=5&station=6&kind=note", "静宁"},
		{"group=6&station=5&kind=note", "六盘山"},
		{"group=5&station=5", ""},
		{"group=6&station=6", ""},
		{"station=6&kind=image", ""},
		{"group=6&kind=video", ""},
		{"station=6&kind=doc", ""},
	} {
		page := s.get(t, works+"?"+tc.query, 200)
		if strings.Contains(page, "静宁小记") != (tc.want == "静宁") || strings.Contains(page, "六盘山小记") != (tc.want == "六盘山") {
			t.Errorf("incorrect results for %q", tc.query)
		}
	}
	for _, no := range []int{1, 2, 3, 4, 7, 8, 9, 10} {
		publish(no)
	}
	page = s.get(t, works, 200)
	if strings.Count(page, `#works"`) != 9 || strings.Contains(page, "正在整理") || !strings.Contains(page, "全营成果：永坪小记") {
		t.Error("completed gallery should separate the finale and omit the progress list")
	}
}
