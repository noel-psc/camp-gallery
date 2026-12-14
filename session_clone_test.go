package main

import (
	"context"
	"testing"
	"time"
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
		id, err := seedProjectSession(context.Background(), tx, kind, "新一期", "2027-04-01", "2027-04-30T12:00:00+08:00", config, roster, time.Now())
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
		UPDATE hl_campaigns SET archived=1,about_method='定制方法',max_video_mb=37 WHERE id=1;
		UPDATE hl_stations SET history_order=-history_order WHERE campaign_id=1;
		UPDATE hl_stations SET history_order=11+history_order,task_summary='课堂任务' WHERE campaign_id=1;
		UPDATE hl_groups SET name='探索组' WHERE campaign_id=1 AND group_no=3;
		UPDATE hl_showcases SET draft_title='旧稿' WHERE campaign_id=1;
		INSERT INTO hl_students(campaign_id,class_name,student_code,name,group_id,token,created_at)
		SELECT 1,'一班','002','乙',id,'old-hl','' FROM hl_groups WHERE campaign_id=1 AND group_no=3`); err != nil {
		t.Fatal(err)
	}
	heart := seed("heart", 0, 1)
	check(`SELECT count(*) FROM students WHERE activity_id=? AND name='甲' AND student_number='001' AND token NOT IN ('','original')`, heart)
	check(`SELECT count(*)=0 FROM students WHERE activity_id=?`, seed("heart", 1, 0))

	configOnly := seed("hl", 1, 0)
	check(`SELECT count(*)=0 FROM hl_students WHERE campaign_id=?`, configOnly)
	check(`SELECT count(*) FROM hl_campaigns c JOIN hl_campaigns src ON src.id=1 WHERE c.id=?
		AND c.title='新一期' AND c.activity_date='2027-04-01' AND c.deadline='2027-04-30T12:00:00+08:00'
		AND c.archived=0 AND c.is_default=0 AND src.is_default=1 AND c.share_token<>src.share_token
		AND c.slug<>src.slug AND c.about_method='定制方法' AND c.max_video_mb=37`, configOnly)
	check(`SELECT count(*)=10 FROM hl_stations s JOIN hl_stations src ON src.campaign_id=1 AND src.station_no=s.station_no
		WHERE s.campaign_id=? AND s.history_order=src.history_order AND s.task_summary='课堂任务'`, configOnly)
	check(`SELECT count(*)=10 FROM hl_showcases WHERE campaign_id=? AND draft_title='' AND published_version_id IS NULL`, configOnly)

	rosterOnly := seed("hl", 0, 1)
	check(`SELECT count(*) FROM hl_students s JOIN hl_groups g ON g.id=s.group_id AND g.campaign_id=s.campaign_id
		WHERE s.campaign_id=? AND g.group_no=3 AND g.name<>'探索组' AND s.name='乙' AND s.student_code='002'
		AND s.token NOT IN ('','old-hl')`, rosterOnly)
	both := seed("hl", configOnly, rosterOnly)
	check(`SELECT count(*) FROM hl_students s JOIN hl_groups g ON g.id=s.group_id AND g.campaign_id=s.campaign_id
		JOIN hl_showcases sh ON sh.group_id=g.id AND sh.station_id=g.station_id AND sh.campaign_id=g.campaign_id
		WHERE s.campaign_id=? AND g.name='探索组' AND s.name='乙'`, both)
}
