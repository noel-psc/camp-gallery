package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"sweet-camp/internal/identity"
)

func TestTeacherRosterSourceScope(t *testing.T) {
	admin := newTestSite(t)
	admin.seed(t, 1)
	admin.login(t)
	secret := identity.Token()
	admin.post(t, "/admin/team", url.Values{"action": {"create"}, "username": {"lead"}, "password": {secret}}, 303)
	assign := func(kind, role string) {
		t.Helper()
		admin.post(t, "/admin/team", url.Values{"action": {role}, "username": {"lead"}, "kind": {kind}, "activity_id": {"1"}}, 303)
	}
	assign("collaborative", "owner")
	teacher := teamBrowser(t, admin)
	teacher.post(t, "/admin/login", url.Values{"username": {"lead"}, "password": {secret}}, 303)
	const path = "/admin/collaborative/students?campaign=1"
	check := func(allowed bool) {
		t.Helper()
		if strings.Contains(teacher.get(t, path, 200), `id="collaborative-source"`) != allowed {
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
	assign("individual", "assistant")
	check(false)
	assign("individual", "owner")
	check(true)
	assign("individual", "remove")
	check(false)
}

func TestCollaborativeAssistantRoutePermissions(t *testing.T) {
	s := newTestSite(t)
	camp := collaborativeDefaultCampaign(t, s.app)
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
		r = staffRequest(r, "collaborative", camp.ID, role)
		w := httptest.NewRecorder()
		switch {
		case strings.HasPrefix(path, "/admin/collaborative/publish"):
			s.app.collaborativeAdminPublish(w, r)
		case strings.HasPrefix(path, "/admin/collaborative/export"):
			s.app.collaborativeAdminExport(w, r)
		case strings.HasPrefix(path, "/admin/collaborative/qr-zip"):
			s.app.collaborativeAdminQRZip(w, r)
		case strings.HasPrefix(path, "/admin/collaborative/students"):
			s.app.collaborativeAdminStudents(w, r)
		case strings.HasPrefix(path, "/admin/collaborative/upload"):
			s.app.collaborativeAdminUpload(w, r)
		}
		return w
	}

	if got := request(http.MethodGet, "/admin/collaborative/publish"+query+"&station=10", "assistant").Code; got != http.StatusOK {
		t.Fatalf("assistant draft editor status = %d, want %d", got, http.StatusOK)
	}
	if got := request(http.MethodPost, "/admin/collaborative/publish"+query+"&station=10", "assistant", "action=publish").Code; got != http.StatusForbidden {
		t.Fatalf("assistant direct publish status = %d, want %d", got, http.StatusForbidden)
	}
	if got := request(http.MethodGet, "/admin/collaborative/export"+query, "assistant").Code; got != http.StatusForbidden {
		t.Fatalf("assistant export status = %d, want %d", got, http.StatusForbidden)
	}
	if got := request(http.MethodGet, "/admin/collaborative/qr-zip"+query, "assistant").Code; got != http.StatusForbidden {
		t.Fatalf("assistant batch QR status = %d, want %d", got, http.StatusForbidden)
	}
	if got := request(http.MethodGet, "/admin/collaborative/students"+query+"&format=csv", "assistant").Code; got != http.StatusForbidden {
		t.Fatalf("assistant roster export status = %d, want %d", got, http.StatusForbidden)
	}
	if got := request(http.MethodGet, "/admin/collaborative/upload"+query, "assistant").Code; got != http.StatusOK {
		t.Fatalf("assistant upload status = %d, want %d", got, http.StatusOK)
	}
}

func TestCollaborativeOwnerCanPublishAndExport(t *testing.T) {
	s := newStudentSubmissionSite(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	collaborativeSeedRoster(t, s, camp.ID, 1)
	query := "?campaign=" + url.QueryEscape(fmt.Sprint(camp.ID))

	request := func(path string) int {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r = staffRequest(r, "collaborative", camp.ID, "owner")
		w := httptest.NewRecorder()
		switch {
		case strings.HasPrefix(path, "/admin/collaborative/publish"):
			s.app.collaborativeAdminPublish(w, r)
		case strings.HasPrefix(path, "/admin/collaborative/export"):
			s.app.collaborativeAdminExport(w, r)
		case strings.HasPrefix(path, "/admin/collaborative/qr-zip"):
			s.app.collaborativeAdminQRZip(w, r)
		}
		return w.Code
	}
	if got := request("/admin/collaborative/publish" + query + "&station=10"); got != http.StatusOK {
		t.Fatalf("owner draft editor status = %d, want %d", got, http.StatusOK)
	}
	if got := request("/admin/collaborative/export" + query); got != http.StatusOK {
		t.Fatalf("owner export status = %d, want %d", got, http.StatusOK)
	}
	if got := request("/admin/collaborative/qr-zip" + query); got != http.StatusOK {
		t.Fatalf("owner batch QR status = %d, want %d", got, http.StatusOK)
	}
}
