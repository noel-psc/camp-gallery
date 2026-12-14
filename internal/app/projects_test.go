package app

import (
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"sweet-camp/internal/identity"
)

func TestProjectRepeatSameSchool(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	s.seed(t, 1)
	s.upload(t, "token-0", identity.Token(), "我的旧作", "photo.png", tinyPNG, 200)
	var project int64
	if err := s.app.db.QueryRow(`SELECT project_id FROM project_sessions WHERE kind='individual' AND activity_id=1`).Scan(&project); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/admin/projects/%d", project)
	s.post(t, "/admin/activities/1", url.Values{"action": {"archive"}}, 303)
	s.post(t, path, url.Values{"action": {"project"}, "title": {"一纸千年"}, "task": {"收集纸张纹理"}}, 303)
	form := url.Values{"action": {"session"}, "number": {"2"}, "school": {"同一小学"}, "held_on": {"2027-03-01"}, "capacity": {"81"}, "deadline": {"2099-12-31T12:00"}}
	s.post(t, path, form, 303)
	s.post(t, path, form, 409)
	s.post(t, path, url.Values{"action": {"project"}, "title": {"一纸千年"}, "task": {"设计书签"}}, 303)
	form.Set("number", "3")
	form.Set("roster_period", "1")
	form.Set("config_period", "2")
	form.Set("held_on", "2028-03-01")
	s.post(t, path, form, 303)
	var token string
	if err := s.app.db.QueryRow(`SELECT token FROM students WHERE activity_id=3`).Scan(&token); err != nil || token == "token-0" || token == "" {
		t.Fatalf("new token: %v", err)
	}
	if p := s.get(t, "/s/"+token, 200); !strings.Contains(p, "收集纸张纹理") || strings.Contains(p, "我的旧作") || strings.Contains(p, "设计书签") {
		t.Fatal("task snapshot or work isolation lost")
	}
	if p := s.get(t, "/s/token-0", 200); !strings.Contains(p, "我的旧作") || !strings.Contains(p, "活动已归档") {
		t.Fatal("archived student link changed")
	}
	if p := s.get(t, path, 200); !strings.Contains(p, "第3期") || !strings.Contains(p, "名单 0 人") || !strings.Contains(p, "2028-03-01") {
		t.Fatal("incomplete project history")
	}
	s.post(t, "/admin/activities", url.Values{"title": {"一纸千年"}, "deadline": {"2099-12-31T12:00"}}, 303)
	form.Set("number", "4")
	form.Set("roster_period", "4")
	s.post(t, path, form, 404)
	form.Set("config_period", "4")
	form.Del("roster_period")
	s.post(t, path, form, 404)
	form.Del("config_period")
	form.Set("held_on", "2027-02-29")
	s.post(t, path, form, 400)
	for _, method := range []string{"GET", "POST"} {
		r := staffRequest(httptest.NewRequest(method, path, nil), "individual", 1, "owner")
		r.SetPathValue("project", fmt.Sprint(project))
		w := httptest.NewRecorder()
		s.app.projects(w, r)
		if method == "POST" && w.Code != 403 {
			t.Fatal("teacher created session")
		}
		if method == "GET" && (w.Code != 200 || strings.Contains(w.Body.String(), "同一小学") || strings.Contains(w.Body.String(), "开设新一期")) {
			t.Fatal("teacher saw other periods")
		}
	}
}

func TestProjectUpgradeIndependentTitles(t *testing.T) {
	cfg := testConfig(t.TempDir())
	db, _, err := openStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`DROP TRIGGER new_individual_project; DROP TRIGGER new_group_project; DROP TRIGGER project_session_date; DROP TABLE project_materials; DROP TABLE project_sessions; DROP TABLE projects;
 INSERT INTO activities(title,deadline,created_at) SELECT title,deadline,created_at FROM activities WHERE id=1;
 INSERT INTO students(activity_id,class_name,name,token) VALUES(1,'甲','乙','kept'); PRAGMA user_version=10;`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	db, backup, err := openStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var ok bool
	err = db.QueryRow(`SELECT count(DISTINCT project_id)=3 AND min(session_no)=1 AND max(session_no)=1 AND (SELECT activity_id FROM students WHERE token='kept')=1 FROM project_sessions`).Scan(&ok)
	if err != nil || !ok || backup == "" {
		t.Fatalf("migration merged unrelated sessions or changed tokens: %v", err)
	}
}
