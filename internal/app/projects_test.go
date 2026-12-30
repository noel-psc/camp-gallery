package app

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"sweet-camp/internal/identity"
	"sweet-camp/internal/project"
)

func TestProjectOpeningWithoutCapacity(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	home := s.get(t, "/admin/projects", 200)
	if !strings.Contains(home, `href="/admin/projects?new=project"`) || strings.Contains(home, `id="project-form"`) {
		t.Fatal("browsing projects should not open a creation form")
	}
	if !strings.Contains(s.get(t, "/admin/projects?new=project", 200), `id="project-form"`) {
		t.Fatal("missing new project form")
	}
	post := func(path string, data url.Values) string {
		t.Helper()
		data.Set("csrf", s.csrf)
		response, err := s.client.PostForm(s.server.URL+path, data)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != 303 {
			t.Fatalf("POST %s: %d", path, response.StatusCode)
		}
		return response.Header.Get("Location")
	}
	path := post("/admin/projects", url.Values{"action": {"project"}, "kind": {"individual"}, "title": {"植物观察"}})
	if !strings.Contains(s.get(t, "/admin/projects", 200), `href="`+path+`"`) {
		t.Fatal("new project unavailable in project picker")
	}
	if detail := s.get(t, path, 200); !strings.Contains(detail, `href="`+path+`?new=session"`) || strings.Contains(detail, `id="session-form"`) {
		t.Fatal("a new project must open its own page before the first period")
	}
	form := url.Values{"action": {"session"}, "number": {"1"}, "school": {"示例小学"}, "held_on": {"2027-01-15"}, "deadline": {"2099-01-01T12:00"}}
	for _, value := range []string{"0", "-1", "1.5", "100001"} {
		form.Set("capacity", value)
		s.post(t, path, form, 400)
	}
	for i, kind := range []string{"individual", "collaborative"} {
		form.Set("number", fmt.Sprint(i+1))
		form.Set("kind", kind)
		if i == 0 {
			form.Set("capacity", "")
		} else {
			form.Del("capacity")
		}
		if setup := s.get(t, path+"?new=session", 200); !strings.Contains(setup, `id="session-form"`) || !strings.Contains(setup, fmt.Sprintf("开设第%d期", i+1)) {
			t.Fatalf("missing setup for period %d", i+1)
		}
		next := post(path, form)
		var id int64
		if err := s.app.db.QueryRow(`SELECT activity_id FROM project_sessions WHERE kind=? AND school=? AND session_no=? AND capacity=0 AND story_prompts=0`, kind, "示例小学", i+1).Scan(&id); err != nil {
			t.Fatal(err)
		}
		roster := fmt.Sprintf("/admin?activity=%d", id)
		if kind == "collaborative" {
			roster = fmt.Sprintf("/admin/collaborative/students?campaign=%d", id)
		}
		if next != roster {
			t.Fatalf("opening %s sent teacher to %s, want %s", kind, next, roster)
		}
		entry := fmt.Sprintf("/admin/sessions/%s/%d", kind, id)
		if detail := s.get(t, path, 200); !strings.Contains(detail, `href="`+entry+`"`) || !strings.Contains(detail, `href="`+roster+`"`) || strings.Contains(detail, `id="session-form"`) || strings.Contains(detail, `id="project-form"`) {
			t.Fatalf("browsing %s should expose both classroom and management links", kind)
		}
		if i > 0 {
			entry = path
		}
		if !strings.Contains(s.get(t, "/admin/projects", 200), `href="`+entry+`"`) {
			t.Fatalf("missing project destination after period %d: %s", i+1, entry)
		}
	}
}

func TestProjectRepeatSameSchool(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	s.seed(t, 1)
	s.upload(t, "token-0", identity.Token(), "我的旧作", "photo.png", tinyPNG, 200)
	var projectID int64
	if err := s.app.db.QueryRow(`SELECT project_id FROM project_sessions WHERE kind='individual' AND activity_id=1`).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/admin/projects/%d", projectID)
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
	if p := s.get(t, "/admin/sessions/individual/3", 200); !strings.Contains(p, "收集纸张纹理") || strings.Contains(p, "设计书签") || strings.Contains(p, token) || strings.Contains(p, "我的旧作") {
		t.Fatal("class screen needs the period task without personal links or works")
	}
	if p := s.get(t, "/s/token-0", 200); !strings.Contains(p, "我的旧作") || !strings.Contains(p, "活动已归档") {
		t.Fatal("archived student link changed")
	}
	if p := s.get(t, path, 200); !strings.Contains(p, "第3期") || !strings.Contains(p, "2027-03-01") || !strings.Contains(p, "2028-03-01") || !strings.Contains(p, "已归档") {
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
	// Unlike the project shelf, CLI inventory still includes the authorized period's counts.
	req := staffRequest(httptest.NewRequest("GET", "/admin/projects", nil), "individual", 1, "owner")
	req.Header.Set("Accept", "application/json")
	res := httptest.NewRecorder()
	s.app.projects(res, req)
	var list []project.Project
	if err := json.Unmarshal(res.Body.Bytes(), &list); err != nil || len(list) != 1 || len(list[0].Sessions) != 1 {
		t.Fatalf("wrong scoped project inventory: %v", err)
	}
	if period := list[0].Sessions[0]; period.Number != 1 || period.Students != 1 || period.Works != 1 || !period.Archived {
		t.Fatalf("wrong archived inventory: %+v", period)
	}
	for _, link := range []string{"/admin/projects?new=project", path + "?new=session", path + "?edit=project"} {
		r := staffRequest(httptest.NewRequest("GET", link, nil), "individual", 1, "owner")
		if strings.HasPrefix(link, path+"?") {
			r.SetPathValue("project", fmt.Sprint(projectID))
		}
		w := httptest.NewRecorder()
		s.app.projects(w, r)
		if w.Code != 403 {
			t.Fatalf("teacher can open project management via %s: %d", link, w.Code)
		}
	}
	for _, method := range []string{"GET", "POST"} {
		r := staffRequest(httptest.NewRequest(method, path, nil), "individual", 1, "owner")
		r.SetPathValue("project", fmt.Sprint(projectID))
		w := httptest.NewRecorder()
		s.app.projects(w, r)
		if method == "POST" && w.Code != 403 {
			t.Fatal("teacher created session")
		}
		if method == "GET" && (w.Code != 200 || strings.Contains(w.Body.String(), "同一小学") || strings.Contains(w.Body.String(), `id="session-form"`)) {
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
