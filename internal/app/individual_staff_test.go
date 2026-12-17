package app

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestIndividualStaffAccess(t *testing.T) {
	s := newTestSite(t)
	s.seed(t, 1)
	s.login(t)
	s.post(t, "/admin/activities", url.Values{"title": {"另一期活动"}, "deadline": {"2099-12-01T12:00"}}, 303)
	app := s.app
	get := func(handler http.HandlerFunc, path, role string, id int64, want int) string {
		t.Helper()
		r := staffRequest(httptest.NewRequest("GET", path, nil), "individual", id, role)
		r.SetPathValue("token", "token-0")
		w := httptest.NewRecorder()
		handler(w, r)
		if w.Code != want {
			t.Fatalf("%s period %d GET %s: got %d, want %d", role, id, path, w.Code, want)
		}
		return w.Body.String()
	}
	page := get(app.admin, "/admin", "assistant", 1, 200)
	if !strings.Contains(page, `/s/token-0?edit=1`) {
		t.Error("assistant cannot upload for an assigned student")
	}
	for _, hidden := range []string{"另一期活动", "导入名单", "修改信息", "导出", "/admin/qr-zip", "/admin/activities", "/admin/team"} {
		if strings.Contains(page, hidden) {
			t.Errorf("assistant roster exposes %s", hidden)
		}
	}
	get(app.admin, "/admin?activity=2", "owner", 1, 403)
	get(app.activities, "/admin/activities", "owner", 1, 403)
	for path, handler := range map[string]http.HandlerFunc{
		"/admin?activity=1&format=csv": app.admin,
		"/admin/export?activity=1":     app.exportWorks,
		"/admin/qr-zip?activity=1":     app.individualQRZip,
		"/admin/qr/token-0":            app.qr,
		"/admin/students/token-0":      app.manageStudent,
	} {
		get(handler, path, "assistant", 1, 403)
		get(handler, path, "owner", 2, 403)
		get(handler, path, "owner", 1, 200)
	}
	cookies := httptest.NewRecorder()
	token := app.csrfToken(cookies, httptest.NewRequest("GET", "/admin", nil))
	form := url.Values{"names": {"101 小雨"}, "class_name": {"二班"}, "csrf": {token}}
	for _, role := range []string{"assistant", "owner"} {
		r := httptest.NewRequest("POST", "/admin?activity=1", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Cookie", strings.SplitN(cookies.Header().Get("Set-Cookie"), ";", 2)[0])
		w := httptest.NewRecorder()
		app.admin(w, staffRequest(r, "individual", 1, role))
		if role == "assistant" && w.Code != 403 || role == "owner" && w.Code != 303 {
			t.Errorf("%s import: %d", role, w.Code)
		}
	}
	if !strings.Contains(get(app.admin, "/admin", "owner", 1, 200), "小雨") {
		t.Error("owner import missing from roster")
	}
}

func TestStaffProjectIsolation(t *testing.T) {
	s := newTestSite(t)
	for _, kind := range []string{"individual", "collaborative"} {
		for _, role := range []string{"assistant", "owner"} {
			get := func(path string, handler http.HandlerFunc) string {
				t.Helper()
				r := staffRequest(httptest.NewRequest("GET", path, nil), kind, 1, role)
				w := httptest.NewRecorder()
				handler(w, r)
				if w.Code != 200 {
					t.Fatalf("%s %s: %d", role, path, w.Code)
				}
				return w.Body.String()
			}
			home := get("/admin/projects", s.app.projects)
			for _, target := range []string{"individual", "collaborative"} {
				if strings.Contains(home, `href="`+courseURL(target, 1)+`"`) != (target == kind) {
					t.Fatalf("%s %s: home must link to only the assigned period", kind, role)
				}
			}
			if strings.Contains(home, "新建项目") || strings.Contains(home, "开设新一期") {
				t.Fatal("staff cannot create projects or periods")
			}
			handler := s.app.admin
			if kind == "collaborative" {
				handler = s.app.collaborativeAdminStudents
			}
			page := get(rosterURL(kind, 1), handler)
			if strings.Contains(page, "归档本期") || strings.Contains(page, "/admin/team?kind="+kind+"&amp;activity_id=1") != (role == "owner") {
				t.Errorf("%s %s: incorrect management actions", kind, role)
			}
		}
	}
}
