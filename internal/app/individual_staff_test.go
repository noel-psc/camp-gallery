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

func TestStaffWorkbenchIsolation(t *testing.T) {
	s := newTestSite(t)
	for _, kind := range []string{"individual", "collaborative"} {
		for _, role := range []string{"assistant", "owner"} {
			r := staffRequest(httptest.NewRequest("GET", "/admin/workbench", nil), kind, 1, role)
			w := httptest.NewRecorder()
			s.app.workbench(w, r)
			page := w.Body.String()
			if w.Code != 200 || strings.Contains(page, `id="activity-1"`) != (kind == "individual") || strings.Contains(page, `id="campaign-1"`) != (kind == "collaborative") {
				t.Fatalf("%s %s: expected only the assigned period", kind, role)
			}
			if !strings.Contains(page, `href="/admin/sessions/`+kind+`/1"`) || strings.Contains(page, "举办活动") {
				t.Fatal("teacher must enter an assigned period without creation controls")
			}
			r.SetPathValue("kind", kind)
			r.SetPathValue("id", "1")
			w = httptest.NewRecorder()
			s.app.sessionDesk(w, r)
			page = w.Body.String()
			if w.Code != 200 || strings.Contains(page, "归档本期") || strings.Contains(page, "活动设置") || strings.Contains(page, "导出资料") != (role == "owner") || strings.Contains(page, "/admin/team?kind="+kind+"&amp;activity_id=1") != (role == "owner") {
				t.Errorf("%s %s: incorrect workbench actions", kind, role)
			}
			r.SetPathValue("id", "2")
			w = httptest.NewRecorder()
			s.app.sessionDesk(w, r)
			if w.Code != http.StatusForbidden {
				t.Fatal("unassigned period must not be visible")
			}
		}
	}
}
