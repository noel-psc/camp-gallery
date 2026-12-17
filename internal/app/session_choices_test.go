package app

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"sweet-camp/internal/database"
	"sweet-camp/internal/project"
)

func TestProjectMixedEnrollment(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	s.seed(t, 1)
	db := s.app.db
	var projectID int64
	if err := db.QueryRow(`SELECT project_id FROM project_sessions WHERE kind='individual' AND activity_id=1`).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/admin/projects/%d", projectID)
	s.post(t, path, url.Values{"action": {"project"}, "title": {"纸艺"}, "task": {"默认任务"}}, 303)
	form := url.Values{"action": {"session"}, "number": {"2"}, "school": {"示例学校"}, "capacity": {"30"}, "held_on": {"2027-01-02"}, "deadline": {"2099-12-31T12:00"}, "kind": {"collaborative"}, "course": {"groups"}, "groups": {"4"}, "no_finale": {"1"}, "roster_period": {"1"}, "task": {"制作灯笼"}}
	form.Set("config_period", "1")
	s.post(t, path, form, 404)
	form.Del("config_period")
	s.post(t, path, form, 303)
	draft := s.get(t, "/admin/collaborative/students?campaign=2&from_period=1", 200)
	if !strings.Contains(draft, "一班\t000\t学生0") || !strings.Contains(draft, "尚未导入") {
		t.Fatal("missing editable draft")
	}
	query := func(q string, args ...any) {
		t.Helper()
		var ok bool
		if err := db.QueryRow(q, args...).Scan(&ok); err != nil || !ok {
			t.Fatalf("%s: %v", q, err)
		}
	}
	query(`SELECT count(*)=0 FROM session_students WHERE campaign_id=2`)
	s.post(t, "/admin/collaborative/students?campaign=2", url.Values{"action": {"commit"}, "roster_text": {"一班,000,学生0,4"}}, 303)
	form.Set("number", "3")
	form.Set("kind", "individual")
	form.Set("roster_period", "2")
	form.Set("task", "")
	form.Set("story_prompts", "1")
	s.post(t, path, form, 303)
	query(`SELECT count(*)=1 FROM students WHERE activity_id=2 AND name='学生0' AND student_number='000' AND token<>'token-0' AND token NOT IN (SELECT token FROM session_students)`)
	query(`SELECT task='' AND story_prompts=1 FROM project_sessions WHERE kind='individual' AND activity_id=2`)
	// Individual and collaborative IDs now collide inside one project.
	for _, kind := range []string{"individual", "collaborative"} {
		req := staffRequest(httptest.NewRequest("GET", path, nil), kind, 2, "owner")
		p, err := project.List(req.Context(), s.app.db, projectID)
		if err != nil || len(p.Current.Sessions) != 1 || p.Current.Sessions[0].Kind != kind {
			t.Fatalf("wrong visible session for %s: %v", kind, err)
		}
	}
	form.Set("number", "4")
	form.Set("kind", "collaborative")
	form.Set("groups", "1")
	form.Set("copy_groups", "1")
	s.post(t, path, form, 303)
	query(`SELECT count(*)=0 FROM session_students WHERE campaign_id=3`)
	if draft, err := s.app.draftRoster(t.Context(), 3, 2); err != nil || draft != "一班\t000\t学生0\t" {
		t.Fatalf("bad regrouping draft %q: %v", draft, err)
	}
	owner := staffRequest(httptest.NewRequest("GET", path, nil), "collaborative", 3, "owner")
	if _, err := s.app.draftRoster(owner.Context(), 3, 2); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("roster exposed across scopes")
	}
	form.Set("number", "5")
	form.Set("config_period", "2")
	form.Del("task")
	s.post(t, path, form, 303)
	query(`SELECT count(*)=1 FROM session_students st JOIN session_groups g ON st.group_id=g.id WHERE st.campaign_id=4 AND g.group_no=4 AND st.token NOT IN (SELECT token FROM session_students WHERE campaign_id=2)`)
	query(`SELECT task='制作灯笼' FROM project_sessions WHERE project_id=? AND session_no=5`, projectID)
	s.post(t, path, url.Values{"action": {"task"}, "number": {"2"}, "task": {"只改第二期"}}, 303)
	query(`SELECT task='只改第二期' FROM project_sessions WHERE project_id=? AND session_no=2`, projectID)
	query(`SELECT task='默认任务' FROM projects WHERE id=?`, projectID)
	query(`SELECT task='制作灯笼' FROM project_sessions WHERE project_id=? AND session_no=5`, projectID)
	s.post(t, path, url.Values{"action": {"task"}, "number": {"2"}, "task": {""}}, 303)
	query(`SELECT task='' FROM project_sessions WHERE project_id=? AND session_no=2`, projectID)
	s.post(t, "/admin/activities/1", url.Values{"action": {"archive"}}, 303)
	s.post(t, path, url.Values{"action": {"task"}, "number": {"1"}, "task": {"归档后"}}, 409)
	p := s.get(t, "/admin/team?kind=collaborative&activity_id=4", 200)
	if !strings.Contains(p, "第5期") || !strings.Contains(p, "示例学校") || !strings.Contains(p, "2027-01-02") {
		t.Fatal("teacher assignment lacks period context")
	}
}

func TestProjectUpgradeFromThirteen(t *testing.T) {
	cfg := testConfig(t.TempDir())
	db, _, err := openStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`DROP TRIGGER new_individual_project;DROP TRIGGER project_session_date;DROP TRIGGER new_group_project;
 ALTER TABLE project_sessions RENAME TO fixture_sessions;` + database.ProjectSchema + `
 INSERT INTO project_sessions SELECT project_id,session_no,kind,activity_id,school,held_on,capacity,task FROM fixture_sessions; DROP TABLE fixture_sessions;
 INSERT INTO students(activity_id,class_name,name,token) VALUES(1,'甲','乙','kept');PRAGMA user_version=13;`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	db, backup, err := openStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var preserved bool
	if err := db.QueryRow(`SELECT story_prompts AND st.token='kept' FROM project_sessions s JOIN students st ON st.activity_id=s.activity_id WHERE s.kind='individual'`).Scan(&preserved); err != nil || !preserved || backup == "" {
		t.Fatalf("legacy course not preserved: %v", err)
	}
	if _, err := db.Exec(`UPDATE project_sessions SET project_id=(SELECT project_id FROM project_sessions WHERE kind='individual'),session_no=2 WHERE kind='collaborative'`); err != nil {
		t.Fatal(err)
	}
}
