package app

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"sweet-camp/internal/identity"
	"sweet-camp/internal/session"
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

func TestWorkbenchLogin(t *testing.T) {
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
	if !strings.Contains(login, `name="next" value="/admin/workbench"`) {
		t.Error("login form should land on the workbench")
	}
	for _, next := range []string{"", "/admin", "/admin?activity=1&submission=missing", "/admin/collaborative/students?campaign=1"} {
		form := url.Values{"csrf": {s.csrf}, "username": {"admin"}, "password": {s.app.cfg.AdminPassword}}
		want := "/admin/workbench"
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

func TestWorkbenchPersonalAndGroupCounts(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	s.seed(t, 2)
	s.upload(t, "token-0", identity.Token(), "初稿", "one.png", tinyPNG, 200)
	s.upload(t, "token-0", identity.Token(), "完稿", "two.png", tinyPNG, 200)
	camp := collaborativeDefaultCampaign(t, s.app)
	students := collaborativeSeedRoster(t, s, camp.ID, 3)
	_, err := s.app.db.Exec(`INSERT INTO group_assets(campaign_id,scope,student_id,station_id,source,kind,deleted_by_student,created_at) VALUES
		(1,'student',?,1,'student','note',0,''), (1,'student',?,1,'student','note',0,''),
		(1,'student',?,2,'teacher_for_student','note',0,''), (1,'student',?,3,'student','note',1,''),
		(1,'group',NULL,1,'teacher_group','note',0,''), (1,'camp',NULL,10,'teacher_camp','note',0,'')`,
		students[0].ID, students[0].ID, students[1].ID, students[2].ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, station := range []string{"1", "10"} {
		s.post(t, "/admin/collaborative/publish?campaign=1&station="+station, url.Values{
			"action": {"publish"}, "draft_title": {"本期作品"}, "draft_version": {"1"}, "draft_summary": {"成果简介"},
		}, 303)
	}
	board, err := s.app.listWorkbench(t.Context(), time.Date(2099, 11, 19, 23, 59, 59, 0, session.Shanghai))
	if err != nil {
		t.Fatal(err)
	}
	if len(board.Sections[0].Entries) != 2 {
		t.Fatal("both periods should remain open at the exact deadline")
	}
	for _, e := range board.Sections[0].Entries {
		if e.Collaborative {
			if e.Students != 3 || e.Submitted != 2 || e.Missing != 1 || e.Works != 5 || e.GroupPublished != 1 || !e.CampPublished {
				t.Error("group participation, materials or publications counted incorrectly")
			}
		} else if e.Students != 2 || e.Submitted != 1 || e.Missing != 1 || e.Works != 2 {
			t.Error("multiple works by one student must count as one submission")
		}
	}
	page := s.get(t, "/admin/workbench", 200)
	for _, path := range []string{"/admin/sessions/individual/1", "/admin/sessions/collaborative/1"} {
		if !strings.Contains(page, `href="`+path+`"`) {
			t.Fatal("no way to reach period", path)
		}
		page += s.get(t, path, 200)
	}
	if strings.Contains(page, "/s/") || strings.Contains(page, "/m/") || strings.Count(page, `href="/c/`) != strings.Count(page, `href="/c/`+camp.ShareToken) || !strings.Contains(page, `href="/c/`+camp.ShareToken+`"`) {
		t.Fatal("only the group's own public page may be linked")
	}
	for _, link := range []string{
		"/admin?activity=1", "/admin?activity=1&amp;submission=missing", "/admin/cards?activity=1&amp;layout=labels", "/admin/activities?activity=1#activity-1",
		"/admin/collaborative?campaign=1", "/admin/collaborative/students?campaign=1", "/admin/collaborative/students?campaign=1&amp;submission=missing", "/admin/collaborative/qr?campaign=1", "/admin/collaborative/campaigns?campaign=1",
	} {
		if !strings.Contains(page, `href="`+link+`"`) {
			t.Errorf("missing scoped action %s", link)
		}
	}
	for _, query := range []string{"activity=1", "campaign=1"} {
		if !strings.Contains(page, `method="post" action="/admin/exports?`+query+`"`) {
			t.Errorf("missing queued export for %s", query)
		}
	}
}

func TestWorkbenchSameNameAndNumber(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	original := collaborativeDefaultCampaign(t, s.app)
	s.post(t, "/admin/activities", url.Values{"title": {"同名活动"}, "deadline": {"2000-01-01T12:00"}}, 303)
	group := "/admin/collaborative/campaigns?campaign=2"
	s.post(t, "/admin/collaborative/campaigns?campaign=1", url.Values{"action": {"create"}, "title": {"同名活动"}, "deadline": {"2000-01-01T12:00"}}, 303)
	check := func(status string, personal, collaborative bool) {
		t.Helper()
		page := s.get(t, "/admin/workbench?status="+status, 200)
		if strings.Contains(page, `href="/admin?activity=2"`) != personal || strings.Contains(page, `href="/admin/sessions/collaborative/2"`) != collaborative {
			t.Errorf("wrong periods in %s filter, expected personal=%t group=%t", status, personal, collaborative)
		}
	}
	check("closed", true, true)
	s.post(t, "/admin/activities/2", url.Values{"action": {"archive"}}, 303)
	check("archived", true, false)
	check("closed", false, true)
	s.post(t, group, url.Values{"action": {"save"}, "title": {"同名活动"}, "deadline": {"2099-12-01T12:00"}}, 303)
	check("active", false, true)
	check("closed", false, false)
	s.post(t, group, url.Values{"action": {"set_default"}}, 303)
	current := collaborativeDefaultCampaign(t, s.app)
	page := s.get(t, "/admin/workbench", 200)
	first := s.get(t, "/admin/sessions/collaborative/1", 200)
	second := s.get(t, "/admin/sessions/collaborative/2", 200)
	if current.ID != 2 || strings.Count(page, "同名活动") != 2 || !strings.Contains(first, "/c/"+original.ShareToken) || !strings.Contains(second, "/c/"+current.ShareToken) || strings.Contains(first, current.ShareToken) || strings.Contains(second, original.ShareToken) {
		t.Error("changing default must keep both share links and same-named periods")
	}
	s.post(t, group, url.Values{"action": {"archive"}}, 303)
	s.post(t, "/admin/activities/2", url.Values{"action": {"restore"}}, 303)
	check("archived", false, true)
	check("closed", true, false)
	s.post(t, "/admin/activities/2", url.Values{"action": {"save"}, "title": {"同名活动"}, "deadline": {"2099-12-01T12:00"}}, 303)
	check("active", true, false)
	check("archived", false, true)
	s.get(t, "/admin/workbench?status=unknown", 400)
}
