package app

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/database"
	"sweet-camp/internal/project"
)

func TestSeedProjectSessionIsolation(t *testing.T) {
	db, _, err := openStore(testConfig(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	seed := func(kind string, config, roster int64) int64 {
		t.Helper()
		id, err := project.SeedSession(context.Background(), tx, kind, "新一期", "2027-04-01", "2027-04-30T12:00:00+08:00", config, roster, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	check := func(query string, args ...any) {
		t.Helper()
		var ok int
		if err := tx.QueryRow(query, args...).Scan(&ok); err != nil || ok != 1 {
			t.Fatalf("%s %v: result=%d err=%v", query, args, ok, err)
		}
	}
	if _, err := tx.Exec(`INSERT INTO students(activity_id,class_name,name,student_number,token) VALUES(1,'一班','甲','001','original');
		UPDATE collaborative_sessions SET archived=1,about_method='定制方法',max_video_mb=37 WHERE id=1;
		UPDATE session_stations SET history_order=-history_order WHERE campaign_id=1;
		UPDATE session_stations SET history_order=11+history_order,task_summary='课堂任务' WHERE campaign_id=1;
		UPDATE session_groups SET name='探索组' WHERE campaign_id=1 AND group_no=3;
		UPDATE session_showcases SET draft_title='旧稿' WHERE campaign_id=1;
		INSERT INTO session_students(campaign_id,class_name,student_code,name,group_id,token,created_at)
		SELECT 1,'一班','002','乙',id,'old-collaborative','' FROM session_groups WHERE campaign_id=1 AND group_no=3`); err != nil {
		t.Fatal(err)
	}
	individual := seed("individual", 0, 1)
	check(`SELECT count(*) FROM students WHERE activity_id=? AND name='甲' AND student_number='001' AND token NOT IN ('','original')`, individual)
	check(`SELECT count(*)=0 FROM students WHERE activity_id=?`, seed("individual", 1, 0))

	configOnly := seed("collaborative", 1, 0)
	check(`SELECT count(*)=0 FROM session_students WHERE campaign_id=?`, configOnly)
	check(`SELECT count(*) FROM collaborative_sessions c JOIN collaborative_sessions src ON src.id=1 WHERE c.id=?
		AND c.title='新一期' AND c.activity_date='2027-04-01' AND c.deadline='2027-04-30T12:00:00+08:00'
		AND c.archived=0 AND c.is_default=0 AND src.is_default=1 AND c.share_token<>src.share_token
		AND c.historical=1 AND c.map_enabled=1
		AND c.slug<>src.slug AND c.about_method='定制方法' AND c.max_video_mb=37`, configOnly)
	check(`SELECT count(*)=10 FROM session_stations s JOIN session_stations src ON src.campaign_id=1 AND src.station_no=s.station_no
		WHERE s.campaign_id=? AND s.history_order=src.history_order AND s.task_summary='课堂任务'`, configOnly)
	check(`SELECT count(*)=10 FROM session_showcases WHERE campaign_id=? AND draft_title='' AND published_version_id IS NULL`, configOnly)

	rosterOnly := seed("collaborative", 0, 1)
	check(`SELECT count(*) FROM collaborative_sessions WHERE id=? AND historical=0 AND map_enabled=0 AND intro=''`, rosterOnly)
	check(`SELECT count(*) FROM session_students s JOIN session_groups g ON g.id=s.group_id AND g.campaign_id=s.campaign_id
		WHERE s.campaign_id=? AND g.group_no=3 AND g.name<>'探索组' AND s.name='乙' AND s.student_code='002'
		AND s.token NOT IN ('','old-collaborative')`, rosterOnly)
	both := seed("collaborative", configOnly, rosterOnly)
	check(`SELECT count(*) FROM session_students s JOIN session_groups g ON g.id=s.group_id AND g.campaign_id=s.campaign_id
		JOIN session_showcases sh ON sh.group_id=g.id AND sh.station_id=g.station_id AND sh.campaign_id=g.campaign_id
		WHERE s.campaign_id=? AND g.name='探索组' AND s.name='乙'`, both)
}

func TestCollaborativeCourseUpgrade(t *testing.T) {
	db, _, err := openStore(testConfig(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`ALTER TABLE collaborative_sessions DROP COLUMN map_enabled;
		ALTER TABLE collaborative_sessions DROP COLUMN historical;
		UPDATE collaborative_sessions SET archived=1,subtitle='保留原副标题';
		UPDATE session_stations SET task_summary='旧任务' WHERE station_no=2`); err != nil {
		t.Fatal(err)
	}
	if err := database.MigrateCourses(tx); err != nil {
		t.Fatal(err)
	}
	read := func() collaborative.Campaign {
		t.Helper()
		camp, err := collaborative.ScanCampaign(tx.QueryRow("SELECT " + collaborative.CampaignColumns + " FROM collaborative_sessions WHERE id=1"))
		if err != nil {
			t.Fatal(err)
		}
		return camp
	}
	camp := read()
	if !camp.Historical || !camp.MapEnabled || !camp.Archived || camp.Subtitle != "保留原副标题" {
		t.Fatal("the old course should retain its map, settings and content")
	}
	if _, err := tx.Exec("UPDATE collaborative_sessions SET map_enabled=0"); err != nil {
		t.Fatal(err)
	}
	if err := database.MigrateCourses(tx); err != nil {
		t.Fatal(err)
	}
	var task string
	if err := tx.QueryRow("SELECT task_summary FROM session_stations WHERE campaign_id=1 AND station_no=2").Scan(&task); err != nil || task != "旧任务" || read().MapEnabled {
		t.Fatalf("reapplying migration overwrote course settings: %q, %v", task, err)
	}
}

func TestCollaborativeCourseScaleAndRosterCopy(t *testing.T) {
	s := newTestSite(t)
	ctx := context.Background()
	seed := func(course collaborative.Course, source, roster int64) (int64, error) {
		t.Helper()
		tx, err := s.app.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		id, err := project.SeedSession(ctx, tx, "collaborative", "课堂实践", "2027-04-01", "2027-04-30T12:00:00+08:00", source, roster, s.app.now(), course)
		if err != nil {
			return 0, err
		}
		return id, tx.Commit()
	}
	for _, bad := range []collaborative.Course{{Groups: 0, Stations: 2}, {Groups: 31, Stations: 32}, {Groups: 2, Stations: 2}, {Groups: 1, Stations: 51}} {
		if _, err := seed(bad, 0, 0); err == nil {
			t.Fatalf("accepted invalid structure: %+v", bad)
		}
	}
	historical, err := seed(collaborative.Course{Historical: true}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	camp, err := collaborative.GetCampaignByID(ctx, s.app.db, historical)
	if err != nil || !camp.Historical || camp.MapEnabled || camp.GroupCount != 9 || camp.StationCount != 10 || !strings.Contains(camp.Intro, "何家冲") {
		t.Fatalf("named template did not preserve the course independently of the map: %+v %v", camp, err)
	}
	id, err := seed(collaborative.Course{Groups: 30, Stations: 50, Map: true}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := collaborative.CommitRoster(ctx, s.app.db, id, "一班,001,甲,1\n一班,030,乙,第30组", false); err != nil {
		t.Fatal(err)
	}
	if _, err := seed(collaborative.Course{Groups: 1, Stations: 2}, 0, id); !errors.Is(err, project.ErrRosterGroups) {
		t.Fatalf("a roster that cannot fit should not be silently truncated: %v", err)
	}
	if _, err := s.app.db.Exec(`UPDATE session_stations SET task_summary='绘制图表',story='观察记录',map_x=417 WHERE campaign_id=? AND station_no=49`, id); err != nil {
		t.Fatal(err)
	}
	copyID, err := seed(collaborative.Course{Historical: true}, id, id)
	if err != nil {
		t.Fatal(err)
	}
	camp, err = collaborative.GetCampaignByID(ctx, s.app.db, copyID)
	if err != nil || camp.Historical || !camp.MapEnabled || camp.GroupCount != 30 || camp.StationCount != 50 {
		t.Fatalf("source settings did not take precedence: %+v %v", camp, err)
	}
	lesson, err := collaborative.GetStationByNo(ctx, s.app.db, copyID, 49)
	if err != nil || lesson.IsFinale || lesson.TaskSummary != "绘制图表" || lesson.Story != "观察记录" || lesson.MapX != 417 {
		t.Fatalf("copied teaching station: %+v %v", lesson, err)
	}
	students, err := collaborative.ListStudents(ctx, s.app.db, copyID)
	if err != nil || len(students) != 2 || students[1].GroupNo != 30 || students[1].StudentCode != "030" {
		t.Fatalf("copied students: %+v %v", students, err)
	}
	drafts, err := collaborative.ListShowcases(ctx, s.app.db, copyID)
	if err != nil || len(drafts) != 31 || drafts[29].GroupID != students[1].GroupID || drafts[30].StationNo != 50 || !drafts[30].IsFinale || drafts[30].Scope != "camp" || drafts[30].GroupID != 0 {
		t.Fatalf("expected 30 group drafts plus one final showcase: %d drafts, %v", len(drafts), err)
	}
}

func TestCollaborativeCourseAdmin(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	ctx := context.Background()
	tx, err := s.app.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	id, err := project.SeedSession(ctx, tx, "collaborative", "春季观察", "2027-04-01", "2099-04-30T12:00:00+08:00", 0, 0, s.app.now(), collaborative.Course{Groups: 1, Stations: 13})
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	path := func(route string) string { return fmt.Sprintf("/admin/collaborative%s?campaign=%d", route, id) }
	s.get(t, path(""), 303)
	for _, route := range []string{"/campaigns", "/groups", "/students", "/stations", "/upload", "/inbox", "/publish"} {
		body := s.get(t, path(route), 200)
		if route == "/students" && strings.Contains(body, "/admin/collaborative/qr-zip") {
			t.Fatal("empty roster offered a QR download")
		}
		if !strings.Contains(body, "</html>") {
			t.Fatalf("%s: incomplete page for a course with teaching stations", route)
		}
		for _, text := range []string{"红联", "长征", "何家冲", "永坪", "十站", "九组", "安口窑", "新年贺卡"} {
			if strings.Contains(body, text) {
				t.Errorf("%s: unrelated historical content %q", route, text)
			}
		}
		if route == "/stations" && strings.Contains(body, `name="map_x"`) {
			t.Error("coordinates should not be required for a course without a map")
		}
	}
	csv := s.get(t, path("/students/template.csv"), 200)
	if prev, err := collaborative.PreviewRoster(ctx, s.app.db, id, csv); err != nil || prev.ErrorCount != 0 || prev.NewCount != 2 {
		t.Fatalf("one-group template cannot be imported: %+v %v", prev, err)
	}
	if prev, err := collaborative.PreviewRoster(ctx, s.app.db, id, "一班,001,小明,2"); err != nil || prev.ErrorCount != 1 {
		t.Fatalf("preview accepted a nonexistent group: %+v %v", prev, err)
	}
	s.post(t, path("/students"), url.Values{"action": {"add_one"}, "student_code": {"001"}, "class_name": {"一班"}, "name": {"小明"}, "group_no": {"2"}}, 400)
	lesson, err := collaborative.GetStationByNo(ctx, s.app.db, id, 12)
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{"station_id": {fmt.Sprint(lesson.ID)}, "name": {"叶脉观察"}, "history_order": {"14"}, "story": {"认识叶片"}, "task_summary": {"记录叶脉方向"}}
	s.post(t, path("/stations"), form, 400)
	form.Set("history_order", "11")
	s.post(t, path("/stations"), form, 303)
	updated, err := collaborative.GetStationByNo(ctx, s.app.db, id, 12)
	if err != nil || updated.HistoryOrder != 11 || updated.MapX != lesson.MapX || updated.MapY != lesson.MapY || updated.TaskSummary != "记录叶脉方向" {
		t.Fatalf("editing without map controls lost station data: %+v %v", updated, err)
	}
	if !strings.Contains(s.get(t, path("/stations"), 200), "叶脉观察") || strings.Contains(s.get(t, path("/publish"), 200), "叶脉观察") {
		t.Fatal("teaching stations belong in the course settings but not in the draft chooser")
	}
	s.post(t, path("/campaigns"), url.Values{"action": {"save"}, "title": {"春季观察"}, "deadline": {"2099-04-30T12:00"}, "map_enabled": {"1"}}, 303)
	if !strings.Contains(s.get(t, path("/stations"), 200), `name="map_x"`) {
		t.Fatal("map settings were not enabled for this course")
	}
	camp, err := collaborative.GetCampaignByID(ctx, s.app.db, id)
	if err != nil {
		t.Fatal(err)
	}
	student := collaborativeSeedRoster(t, s, id, 1)[0]
	asset := collaborativeInboxAsset(t, s, camp, student, "记录图")
	s.post(t, path("/inbox/add-to-draft"), url.Values{"asset_id": {asset}, "station_no": {"13"}}, 303)
	finale, err := collaborative.GetStationByNo(ctx, s.app.db, id, 13)
	if err != nil {
		t.Fatal(err)
	}
	body := s.get(t, path("/publish")+"&station="+fmt.Sprint(finale.ID), 200)
	if !strings.Contains(body, "记录图") || strings.Contains(body, "新年贺卡") {
		t.Fatal("the final showcase did not receive the selected image as a regular work")
	}
}
