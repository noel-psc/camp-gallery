package app

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
)

func TestNamedAdministrator(t *testing.T) {
	t.Setenv("ADMIN_USERNAME", "Noel")
	t.Setenv("ADMIN_DISPLAY_NAME", "林老师")
	s := newTestSite(t)
	for _, name := range []string{"", "   ", "admin", "unknown"} {
		s.post(t, "/admin/login", url.Values{"username": {name}, "password": {s.app.cfg.AdminPassword}}, 401)
	}
	s.post(t, "/admin/login", url.Values{"username": {" noel "}, "password": {s.app.cfg.AdminPassword}}, 303)
	page := s.get(t, "/admin/team", 200)
	if !strings.Contains(page, "林老师 · 总管理员") || !strings.Contains(page, "登录账号：Noel") {
		t.Fatal("administrator not identified on team page")
	}
	s.post(t, "/admin/team", url.Values{"action": {"create"}, "username": {"NOEL"}, "password": {"a-valid-test-passphrase"}}, 400)
	s.post(t, "/admin/team", url.Values{"action": {"create"}, "username": {"River"}, "password": {"a-valid-test-passphrase"}}, 303)
	t.Setenv("ADMIN_USERNAME", "river")
	if _, err := configuredAdmin(s.app.db); err == nil {
		t.Fatal("accepted existing teacher as administrator")
	}
	s.app.administrator.Username = "changed"
	s.get(t, "/admin/team", 303)
}

func TestProjectLogin(t *testing.T) {
	s := newTestSite(t)
	for _, path := range []string{"/admin", "/admin?activity=1&submission=missing", "/admin/activities?activity=1", "/admin/collaborative?campaign=1", "/admin/workbench?status=archived"} {
		resp, err := s.client.Get(s.server.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 303 || resp.Header.Get("Location") != "/admin/login?next="+url.QueryEscape(path) {
			t.Errorf("login lost destination %s", path)
		}
	}
	login := s.get(t, "/admin/login", 200)
	if !strings.Contains(login, `name="next" value="/admin/projects"`) {
		t.Error("login form should open the teacher's projects")
	}
	for _, next := range []string{"", "/admin", "/admin?activity=1&submission=missing", "/admin/collaborative/students?campaign=1"} {
		form := url.Values{"csrf": {s.csrf}, "username": {"admin"}, "password": {s.app.cfg.AdminPassword}}
		want := "/admin/projects"
		if next != "" {
			form.Set("next", next)
			want = next
		}
		resp, err := s.client.PostForm(s.server.URL+"/admin/login", form)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 303 || resp.Header.Get("Location") != want {
			t.Errorf("unexpected landing page for next=%q", next)
		}
	}
}

func TestPeriodNavigationAndBookmarks(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	for old, want := range map[string]string{
		"/admin/workbench?status=archived": "/admin/projects",
		"/admin/sessions/individual/1":     "/admin?activity=1",
		"/admin/sessions/collaborative/1":  "/admin/collaborative/students?campaign=1",
		"/admin/collaborative?campaign=1":  "/admin/collaborative/students?campaign=1",
	} {
		resp, err := s.client.Get(s.server.URL + old)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 303 || resp.Header.Get("Location") != want {
			t.Errorf("bookmark %s lost its destination", old)
		}
	}
	for _, group := range []bool{false, true} {
		kind := "individual"
		paths := []string{"/admin?activity=1", "/admin?activity=1&view=works", "/admin/activities?activity=1"}
		if group {
			kind = "collaborative"
			paths = []string{"/admin/collaborative/students?campaign=1", "/admin/collaborative/inbox?campaign=1", "/admin/collaborative/publish?campaign=1", "/admin/collaborative/campaigns?campaign=1"}
		}
		var projectID int64
		if err := s.app.db.QueryRow(`SELECT project_id FROM project_sessions WHERE kind=? AND activity_id=1`, kind).Scan(&projectID); err != nil {
			t.Fatal(err)
		}
		for _, path := range paths {
			page := s.get(t, path, 200)
			if !strings.Contains(page, fmt.Sprintf(`href="/admin/projects/%d"`, projectID)) || strings.Contains(page, "开设第") {
				t.Errorf("%s: project link or form scope is wrong", path)
			}
			_, tabs, ok := strings.Cut(page, `aria-label="本期导航">`)
			tabs, _, _ = strings.Cut(tabs, "</nav>")
			if !ok || strings.Count(tabs, `aria-current="page"`) != 1 || strings.Contains(tabs, ">展示</a>") != group {
				t.Errorf("%s: wrong tabs or active destination", path)
			}
			for _, target := range paths {
				if !strings.Contains(tabs, `href="`+strings.ReplaceAll(target, "&", "&amp;")+`"`) {
					t.Errorf("%s missing %s", path, target)
				}
			}
		}
	}
}

func TestSameNamedProjectsKeepOwnShareLinks(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	original := collaborativeDefaultCampaign(t, s.app)
	s.post(t, "/admin/activities", url.Values{"title": {"同名活动"}, "deadline": {"2000-01-01T12:00"}}, 303)
	s.post(t, "/admin/collaborative/campaigns?campaign=1", url.Values{"action": {"create"}, "title": {"同名活动"}, "deadline": {"2099-12-01T12:00"}}, 303)
	s.post(t, "/admin/activities/2", url.Values{"action": {"archive"}}, 303)
	s.post(t, "/admin/collaborative/campaigns?campaign=2", url.Values{"action": {"set_default"}}, 303)
	current := collaborativeDefaultCampaign(t, s.app)
	first := s.get(t, "/admin/collaborative/publish?campaign=1", 200)
	second := s.get(t, "/admin/collaborative/publish?campaign=2", 200)
	if current.ID != 2 || current.Archived || !strings.Contains(first, "/c/"+original.ShareToken) || !strings.Contains(second, "/c/"+current.ShareToken) || strings.Contains(first, current.ShareToken) || strings.Contains(second, original.ShareToken) {
		t.Fatal("same name, number or default selection crossed a period boundary")
	}
	if personal := s.get(t, "/admin?activity=2&view=works", 200); strings.Contains(personal, `/c/`) || strings.Contains(personal, `/admin/collaborative/`) {
		t.Fatal("personal period linked to group publications")
	}
}
