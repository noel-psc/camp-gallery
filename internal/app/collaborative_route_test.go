package app

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/identity"
)

func TestCollaborativeScenario01StationsGroupsAndYongping(t *testing.T) {
	s := newTestSite(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	stations, err := collaborative.ListStationsByHistory(context.Background(), s.app.db, camp.ID)
	if err != nil || len(stations) != 10 {
		t.Fatalf("stations=%d err=%v", len(stations), err)
	}
	groups, err := collaborative.ListGroups(context.Background(), s.app.db, camp.ID)
	if err != nil || len(groups) != 9 {
		t.Fatalf("groups=%d err=%v", len(groups), err)
	}
	for i, g := range groups {
		if g.GroupNo != i+1 || g.StationID != stations[i].ID || g.HistoryOrder != g.GroupNo {
			t.Fatalf("group %d assigned to %s at %d", g.GroupNo, g.StationName, g.HistoryOrder)
		}
	}
	if !stations[9].IsFinale || stations[9].ID != camp.FinaleID {
		t.Fatal("Yongping must remain the shared destination")
	}

	// Public links and geography use the original keys, not group numbers.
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

	// Walk forwards and backwards through the original links.
	st4 := s.get(t, share+"/station/4", 200)
	if !strings.Contains(st4, share+"/station/6") {
		t.Fatal("station 4 should point next to station 6 (静宁)")
	}
	st6 := s.get(t, share+"/station/6", 200)
	if !strings.Contains(st6, share+"/station/4") || !strings.Contains(st6, share+"/station/5") {
		t.Fatal("station 6 neighbors mismatch")
	}
	st5 := s.get(t, share+"/station/5", 200)
	if !strings.Contains(st5, share+"/station/6") || !strings.Contains(st5, share+"/station/7") ||
		!strings.Contains(s.get(t, share+"/station/7", 200), share+"/station/5") {
		t.Fatal("Liupanshan must follow Jingning and precede Sipo")
	}
	for _, tc := range []struct{ body, name, number string }{{st6, "静宁", "5"}, {st5, "六盘山", "6"}} {
		if !strings.Contains(tc.body, "<title>第"+tc.number+"站 "+tc.name+" · 追寻长征烽火迹，AI激扬少年志</title>") ||
			!strings.Contains(tc.body, "第"+tc.number+"组负责") || strings.Contains(tc.body, "活动第") {
			t.Errorf("incorrect public identity for %s", tc.name)
		}
	}
	if !strings.Contains(st6, "本组成果正在整理") || strings.Contains(st6, "<video") {
		t.Fatal("unpublished station must show placeholder without blank video player")
	}
	if !strings.Contains(st6, "1935年8月") || !strings.Contains(st6, "红二十五军渡过渭河") || !strings.Contains(st6, collaborative.GansuURL) {
		t.Fatal("Jingning must show the Red 25th Army's August march and source")
	}
	for i, name := range []string{"何家冲", "独树镇", "庾家河", "两当", "静宁", "六盘山", "四坡村", "安口窑", "永宁山", "永坪"} {
		if stations[i].Name != name || stations[i].SourceURL == "" {
			t.Fatalf("route stop %d: %s without source or out of sequence", i+1, stations[i].Name)
		}
	}
}

// Restore the old relation by logical numbers, not insertion order or row ID.
const legacyMarchRoute = `PRAGMA user_version=15;
	UPDATE session_groups SET station_id=(SELECT id FROM session_stations st
		WHERE st.campaign_id=session_groups.campaign_id AND st.station_no=session_groups.group_no)
		WHERE group_no IN (5,6) AND campaign_id IN (SELECT id FROM collaborative_sessions WHERE historical=1);
	UPDATE session_showcases SET group_id=(SELECT id FROM session_groups g WHERE g.station_id=session_showcases.station_id)
		WHERE scope='group' AND campaign_id IN (SELECT id FROM collaborative_sessions WHERE historical=1);
	UPDATE projects SET title='沪皖红联少年长征记' WHERE id IN (SELECT project_id FROM project_sessions WHERE kind='collaborative' AND activity_id=1);
	UPDATE collaborative_sessions SET title='沪皖红联 · 少年长征记',about_bg=replace(about_bg,'追寻长征烽火迹，AI激扬少年志','沪皖红联 · 少年长征记') WHERE id=1;
	UPDATE session_stations SET task_summary='记录第6组在历史第5站节点的研究创作与体会。' WHERE campaign_id=1 AND station_no=6;
	UPDATE session_stations SET task_summary='围绕翻越难关主题提交第5组作品、视频或感想。' WHERE campaign_id=1 AND station_no=5;`

func TestCollaborativeMarchUpgradeAndNewPeriods(t *testing.T) {
	dir := t.TempDir()
	var original collaborative.Campaign
	var projectID, customID, archivedID int64
	var students []collaborative.Student
	var codes [2]string
	t.Run("before", func(t *testing.T) {
		s := newTestSiteAt(t, dir)
		s.login(t)
		original = collaborativeDefaultCampaign(t, s.app)
		customID = seedFlexibleCourse(t, s, collaborative.Course{Groups: 6, Stations: 7}, 0).ID
		archivedID = seedFlexibleCourse(t, s, collaborative.Course{Historical: true}, 0).ID
		if _, err := s.app.db.Exec(legacyMarchRoute + `
			UPDATE session_stations SET story='老师补记：沪皖红联少年长征记在这里会师。' WHERE campaign_id=1 AND station_no=10;
			UPDATE session_stations SET map_x=240,story='保留老师的静宁故事' WHERE campaign_id=1 AND station_no=6;
			UPDATE collaborative_sessions SET title='少年长征记',about_bg='校本课程' WHERE historical=0;
			UPDATE collaborative_sessions SET archived=1,title='沪皖红联·少年长征记 · 第1期',about_bg='沪皖红联主办，老师补记：少年长征记。' WHERE historical=1 AND id<>1;
			UPDATE session_stations SET task_summary='老师定制任务' WHERE campaign_id<>1 AND station_no=5;`); err != nil {
			t.Fatal(err)
		}
		if err := s.app.db.QueryRow(`SELECT project_id FROM project_sessions WHERE kind='collaborative' AND activity_id=1`).Scan(&projectID); err != nil {
			t.Fatal(err)
		}
		students = collaborativeSeedRoster(t, s, original.ID, 6)[4:]
		for i, student := range students {
			codes[i] = s.get(t, "/admin/collaborative/qr/"+student.Token, 200)
		}
	})
	if t.Failed() {
		return
	}
	s := newTestSiteAt(t, dir)
	s.login(t)
	ctx := t.Context()
	const theme = "追寻长征烽火迹，AI激扬少年志"
	if backups, err := filepath.Glob(filepath.Join(dir, "backups", "*.sqlite3")); err != nil || len(backups) != 1 {
		t.Fatalf("missing pre-upgrade backup: %v", err)
	}
	custom, err := collaborative.GetCampaignByID(ctx, s.app.db, customID)
	if err != nil || custom.Title != "少年长征记" || custom.AboutBG != "校本课程" {
		t.Fatal("changed an unrelated course", err)
	}
	archived, err := collaborative.GetCampaignByID(ctx, s.app.db, archivedID)
	if err != nil || !archived.Archived || archived.Title != theme || archived.AboutBG != "沪皖红联主办，老师补记："+theme+"。" {
		t.Fatal("incorrect archived course copy", err)
	}
	lesson, err := collaborative.GetStationByNo(ctx, s.app.db, archivedID, 5)
	if err != nil || lesson.TaskSummary != "老师定制任务" {
		t.Fatal("changed a custom assignment", err)
	}
	for period := 1; period <= 3; period++ {
		if period > 1 {
			form := url.Values{"action": {"session"}, "number": {fmt.Sprint(period)}, "school": {"示例小学"}, "held_on": {"2027-01-01"}, "deadline": {"2099-01-01T12:00"}}
			if period == 3 {
				form.Set("config_period", "1")
			}
			s.post(t, fmt.Sprintf("/admin/projects/%d", projectID), form, 303)
		}
		var id int64
		if err := s.app.db.QueryRow(`SELECT activity_id FROM project_sessions WHERE project_id=? AND session_no=?`, projectID, period).Scan(&id); err != nil {
			t.Fatal(err)
		}
		camp, err := collaborative.GetCampaignByID(ctx, s.app.db, id)
		if err != nil || camp.Title != theme || camp.AboutBG != original.AboutBG || camp.Intro != original.Intro || camp.Subtitle != original.Subtitle || !camp.MapEnabled {
			t.Fatalf("period %d: theme or course settings changed: %v", period, err)
		}
		if period == 1 && (camp.ShareToken != original.ShareToken || camp.ActivityDate != original.ActivityDate) {
			t.Fatal("changed share link or date")
		}
		share := "/c/" + camp.ShareToken
		for _, path := range []string{share, share + "/about", share + "/works", share + "/book", share + "/present?station=6", share + "/station/10", fmt.Sprintf("/admin/collaborative/campaigns?campaign=%d", id)} {
			body := s.get(t, path, 200)
			if !strings.Contains(body, theme) || strings.Contains(body, "少年长征记") {
				t.Errorf("period %d: wrong theme on %s", period, strings.TrimPrefix(path, share))
			}
		}
		for i, name := range []string{"静宁", "六盘山"} {
			st, err := collaborative.GetStationByNo(ctx, s.app.db, id, 6-i)
			if err != nil || st.Name != name || st.HistoryOrder != i+5 || !strings.Contains(st.TaskSummary, fmt.Sprintf("第%d组", i+5)) {
				t.Fatalf("period %d: incorrect lesson %s: %v", period, name, err)
			}
			if i == 0 && period != 2 && (st.Story != "保留老师的静宁故事" || st.MapX != 240) {
				t.Fatal("edited story or label position lost")
			}
			g, err := collaborative.GetGroupByNo(ctx, s.app.db, id, i+5)
			if err != nil || g.StationID != st.ID {
				t.Fatalf("period %d: missing group at %s: %v", period, name, err)
			}
			sh, err := collaborative.GetShowcaseByStation(ctx, s.app.db, id, st.ID)
			if err != nil || sh.GroupID != g.ID || sh.PublishedVersionID != 0 {
				t.Fatalf("period %d: incorrect showcase at %s: %v", period, name, err)
			}
			if period != 1 {
				continue
			}
			checkMarchStudentWork(t, s, students[i], codes[i], g, st, sh)
		}
	}
	for i, name := range []string{"静宁", "六盘山"} {
		for _, path := range []string{fmt.Sprintf("/station/%d", 6-i), fmt.Sprintf("/present?station=%d", 6-i), fmt.Sprintf("/works?group=%d", i+5)} {
			body := s.get(t, "/c/"+original.ShareToken+path, 200)
			if !strings.Contains(body, name+"课堂记录") || strings.Contains(body, []string{"六盘山", "静宁"}[i]+"课堂记录") {
				t.Errorf("incorrect publication for %s", path)
			}
		}
	}
}

func checkMarchStudentWork(t *testing.T, s *testSite, student collaborative.Student, code string, g collaborative.Group, st collaborative.Station, sh collaborative.Showcase) {
	t.Helper()
	if g.ID != student.GroupID || code != s.get(t, "/admin/collaborative/qr/"+student.Token, 200) {
		t.Fatal("changed group identity or printed QR")
	}
	space := "/m/" + student.Token
	if body := s.get(t, space, 200); !strings.Contains(body, st.TaskSummary) || !strings.Contains(body, fmt.Sprintf("第%d站", g.GroupNo)) {
		t.Fatalf("student did not see %s task", st.Name)
	}
	note := st.Name + "课堂记录"
	s.post(t, space+"/upload", url.Values{"request_id": {identity.Token()}, "title": {note}, "body": {st.Name + "模拟感想"}}, 303)
	inbox := fmt.Sprintf("/admin/collaborative/inbox?campaign=%d&group=%d&station=%d", st.CampaignID, g.ID, st.ID)
	if !strings.Contains(s.get(t, inbox, 200), note) {
		t.Fatalf("%s work missing from teacher inbox", st.Name)
	}
	assets, err := collaborative.ListAssets(t.Context(), s.app.db, collaborative.AssetFilter{CampaignID: st.CampaignID, GroupID: g.ID, StationID: st.ID})
	if err != nil || len(assets) != 1 || assets[0].StudentID != student.ID {
		t.Fatalf("misdirected %s upload: %v", st.Name, err)
	}
	sh = selectStudentAsset(t, s, sh.CampaignID, sh.StationID, fmt.Sprint(assets[0].ID))
	s.post(t, fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d", st.CampaignID, st.ID), url.Values{
		"action": {"publish"}, "draft_title": {note}, "draft_version": {fmt.Sprint(sh.DraftVersion)}, "item_asset_id": {fmt.Sprint(assets[0].ID)},
	}, 303)
}

func TestCollaborativeMarchUpgradeKeepsRepurposedProject(t *testing.T) {
	for _, kind := range []string{"individual", "collaborative"} {
		t.Run(kind, func(t *testing.T) {
			cfg := testConfig(t.TempDir())
			db, _, err := openStore(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if _, err := db.Exec(legacyMarchRoute + `
				UPDATE session_stations SET task_summary='第6组制作研究卡，和第6组以外的同学交流。' WHERE station_no=6;
				UPDATE session_stations SET task_summary='第5组制作地形图。' WHERE station_no=5;
				UPDATE projects SET title='少年长征记读书会',description='阅读少年长征记',task='讲述少年长征记';`); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`UPDATE projects SET kind=? WHERE kind='collaborative'`, kind); err != nil {
				t.Fatal(err)
			}
			if kind == "collaborative" {
				if _, err := db.Exec(`UPDATE course_defaults SET historical=0`); err != nil {
					t.Fatal(err)
				}
			}
			db.Close()
			db, _, err = openStore(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var intact bool
			if err := db.QueryRow(`SELECT NOT EXISTS(SELECT 1 FROM projects WHERE title<>'少年长征记读书会' OR description<>'阅读少年长征记' OR task<>'讲述少年长征记')`).Scan(&intact); err != nil || !intact {
				t.Fatal("historical period renamed a different current project", err)
			}
			for no, want := range map[int]string{6: "第5组制作研究卡，和第6组以外的同学交流。", 5: "第6组制作地形图。"} {
				station, err := collaborative.GetStationByNo(t.Context(), db, 1, no)
				if err != nil || station.TaskSummary != want {
					t.Fatalf("station %d task = %q, want %q: %v", no, station.TaskSummary, want, err)
				}
			}
		})
	}
}

func TestCollaborativeMarchUpgradeConflicts(t *testing.T) {
	cfg := testConfig(t.TempDir())
	db, _, err := openStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := collaborative.SeedCampaignTx(tx, collaborative.NewCampaign(collaborative.Course{Historical: true})); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(legacyMarchRoute + `
		INSERT INTO group_assets(campaign_id,scope,station_id,group_id,source,kind,created_at)
		 SELECT 1,'group',station_id,id,'teacher_group','note','' FROM session_groups WHERE campaign_id=1 AND group_no IN (5,6);
		UPDATE session_showcases SET draft_summary='仅有正文' WHERE campaign_id=2 AND station_id IN (SELECT id FROM session_stations WHERE station_no=6);
		INSERT INTO session_publish_versions(campaign_id,showcase_id,version_no,title,published_at,withdrawn_at)
		 SELECT 2,id,1,'已撤回作品','','昨天' FROM session_showcases WHERE campaign_id=2 AND station_id IN (SELECT id FROM session_stations WHERE station_no=5);
		UPDATE collaborative_sessions SET archived=1 WHERE id=2;`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	db.Close()
	_, _, err = openStore(cfg)
	if err == nil || !strings.Contains(err.Error(), "第1期（活动1）：素材2件、草稿0份、发布版本0个") || !strings.Contains(err.Error(), "第1期（活动2）：素材0件、草稿1份、发布版本1个") {
		t.Fatalf("missing conflict report: %v", err)
	}
	old, err := sql.Open("sqlite", filepath.Join(cfg.DataDir, "camp.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	var intact bool
	if err := old.QueryRow(`SELECT (SELECT user_version FROM pragma_user_version)=15 AND title='沪皖红联 · 少年长征记'
		AND (SELECT count(*) FROM group_assets)=2 AND (SELECT count(*) FROM session_publish_versions)=1
		AND (SELECT count(*) FROM session_groups g JOIN session_stations st ON st.id=g.station_id WHERE g.group_no=5 AND st.name='六盘山')=2
		FROM collaborative_sessions WHERE id=1`).Scan(&intact); err != nil || !intact {
		t.Fatal("conflict did not preserve the original course", err)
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
	rows, err := collaborative.ListStationsByHistory(context.Background(), db, 1)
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
	stations, err := collaborative.ListStationsByHistory(context.Background(), db, 1)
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
