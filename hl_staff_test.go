package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestTeacherRosterSourceScope(t *testing.T) {
	admin := newTestSite(t)
	admin.seed(t, 1)
	admin.login(t)
	secret := randomID()
	admin.post(t, "/admin/team", url.Values{"action": {"create"}, "username": {"lead"}, "password": {secret}}, 303)
	assign := func(kind, role string) {
		t.Helper()
		admin.post(t, "/admin/team", url.Values{"action": {role}, "username": {"lead"}, "kind": {kind}, "activity_id": {"1"}}, 303)
	}
	assign("hl", "owner")
	teacher := teamBrowser(t, admin)
	teacher.post(t, "/admin/login", url.Values{"username": {"lead"}, "password": {secret}}, 303)
	const path = "/admin/hl/students?campaign=1"
	check := func(allowed bool) {
		t.Helper()
		if strings.Contains(teacher.get(t, path, 200), `id="hl-source"`) != allowed {
			t.Fatal("roster source selector does not match current role")
		}
		status := 400
		if allowed {
			status = 200
		}
		body := teacher.post(t, path, url.Values{"action": {"prefill"}, "source_activity": {"1"}}, status)
		if strings.Contains(body, "一班\t000\t学生0\t") != allowed {
			t.Fatal("roster prefill does not match source permission")
		}
	}
	check(false)
	assign("heart", "assistant")
	check(false)
	assign("heart", "owner")
	check(true)
	assign("heart", "remove")
	check(false)
}

func TestHLAssistantRoutePermissions(t *testing.T) {
	s := newTestSite(t)
	camp := hlDefaultCampaign(t, s.app)
	query := "?campaign=" + url.QueryEscape(fmt.Sprint(camp.ID))

	request := func(method, path, role string, body ...string) *httptest.ResponseRecorder {
		input := strings.NewReader("")
		if len(body) > 0 {
			input = strings.NewReader(body[0])
		}
		r := httptest.NewRequest(method, path, input)
		if len(body) > 0 {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		r = staffRequest(r, "hl", camp.ID, role)
		w := httptest.NewRecorder()
		switch {
		case strings.HasPrefix(path, "/admin/hl/publish"):
			s.app.hlAdminPublish(w, r)
		case strings.HasPrefix(path, "/admin/hl/export"):
			s.app.hlAdminExport(w, r)
		case strings.HasPrefix(path, "/admin/hl/qr"):
			s.app.hlAdminQR(w, r)
		case strings.HasPrefix(path, "/admin/hl/students"):
			s.app.hlAdminStudents(w, r)
		case strings.HasPrefix(path, "/admin/hl/upload"):
			s.app.hlAdminUpload(w, r)
		}
		return w
	}

	if got := request(http.MethodGet, "/admin/hl/publish"+query+"&station=10", "assistant").Code; got != http.StatusOK {
		t.Fatalf("assistant draft editor status = %d, want %d", got, http.StatusOK)
	}
	if got := request(http.MethodPost, "/admin/hl/publish"+query+"&station=10", "assistant", "action=publish").Code; got != http.StatusForbidden {
		t.Fatalf("assistant direct publish status = %d, want %d", got, http.StatusForbidden)
	}
	if got := request(http.MethodGet, "/admin/hl/export"+query, "assistant").Code; got != http.StatusForbidden {
		t.Fatalf("assistant export status = %d, want %d", got, http.StatusForbidden)
	}
	if got := request(http.MethodGet, "/admin/hl/qr"+query, "assistant").Code; got != http.StatusForbidden {
		t.Fatalf("assistant batch QR status = %d, want %d", got, http.StatusForbidden)
	}
	if got := request(http.MethodGet, "/admin/hl/students"+query+"&format=csv", "assistant").Code; got != http.StatusForbidden {
		t.Fatalf("assistant roster export status = %d, want %d", got, http.StatusForbidden)
	}
	if got := request(http.MethodGet, "/admin/hl/upload"+query, "assistant").Code; got != http.StatusOK {
		t.Fatalf("assistant upload status = %d, want %d", got, http.StatusOK)
	}
}

func TestHLOwnerCanPublishAndExport(t *testing.T) {
	s := newTestSite(t)
	camp := hlDefaultCampaign(t, s.app)
	query := "?campaign=" + url.QueryEscape(fmt.Sprint(camp.ID))

	request := func(path string) int {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r = staffRequest(r, "hl", camp.ID, "owner")
		w := httptest.NewRecorder()
		switch {
		case strings.HasPrefix(path, "/admin/hl/publish"):
			s.app.hlAdminPublish(w, r)
		case strings.HasPrefix(path, "/admin/hl/export"):
			s.app.hlAdminExport(w, r)
		case strings.HasPrefix(path, "/admin/hl/qr"):
			s.app.hlAdminQR(w, r)
		}
		return w.Code
	}
	if got := request("/admin/hl/publish" + query + "&station=10"); got != http.StatusOK {
		t.Fatalf("owner draft editor status = %d, want %d", got, http.StatusOK)
	}
	if got := request("/admin/hl/export" + query); got != http.StatusOK {
		t.Fatalf("owner export status = %d, want %d", got, http.StatusOK)
	}
	if got := request("/admin/hl/qr" + query); got != http.StatusOK {
		t.Fatalf("owner batch QR status = %d, want %d", got, http.StatusOK)
	}
}
