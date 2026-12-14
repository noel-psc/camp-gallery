package app

import (
	"context"
	"os"
	"strings"
	"testing"

	"sweet-camp/internal/collaborative"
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
	for _, g := range groups {
		if g.GroupNo == 10 {
			t.Fatal("Yongping must not create group 10")
		}
	}

	// Historical order check: 4(两当) -> 6(静宁) -> 5(六盘山) -> 7(四坡村)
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

	// Station 4 next is 静宁 (station 6), Station 6 prev is 两当 (4) and next is 六盘山 (5)
	st4 := s.get(t, share+"/station/4", 200)
	if !strings.Contains(st4, share+"/station/6") {
		t.Fatal("station 4 should point next to station 6 (静宁)")
	}
	st6 := s.get(t, share+"/station/6", 200)
	if !strings.Contains(st6, share+"/station/4") || !strings.Contains(st6, share+"/station/5") {
		t.Fatal("station 6 neighbors mismatch")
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
