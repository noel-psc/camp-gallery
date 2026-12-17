package app

import (
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"testing"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/identity"
)

func getCollaborativeRoster(t *testing.T, s *testSite, path string) collaborativeRoster {
	t.Helper()
	resp, err := s.client.Get(s.server.URL + path + "&view=roster")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("expected non-cacheable roster JSON, got %s, %s, %s", resp.Status, resp.Header.Get("Content-Type"), resp.Header.Get("Cache-Control"))
	}
	var view collaborativeRoster
	decoder := json.NewDecoder(resp.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&view); err != nil {
		t.Fatal(err)
	}
	if view.Classes == nil || view.Groups == nil || view.Students == nil {
		t.Fatal("roster lists must be arrays, even for an empty result")
	}
	return view
}

func TestCollaborativeRosterViewFiltersAndExports(t *testing.T) {
	s := newStudentSubmissionSite(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	if _, err := s.app.db.Exec(`UPDATE project_sessions SET school='示例小学',session_no=7 WHERE kind='collaborative' AND activity_id=?`, camp.ID); err != nil {
		t.Fatal(err)
	}
	const path = "/admin/collaborative/students?campaign=1"
	if empty := getCollaborativeRoster(t, s, path); empty.QRURL != "" || empty.Total != 0 || len(empty.Students) != 0 {
		t.Fatal("empty roster must not offer QR downloads")
	}
	const rows = "一班,001,林禾,5\n一班,002,林川,5\n一班,003,叶青,5\n一班,004,林晓,6\n二班,005,林雨,5"
	s.post(t, path, url.Values{"action": {"commit"}, "roster_text": {rows}}, 303)
	students, err := collaborative.ListStudents(t.Context(), s.app.db, camp.ID)
	if err != nil {
		t.Fatal(err)
	}
	first, second := students[0], students[1]
	collaborativeInboxAsset(t, s, camp, first, "第一件")
	collaborativeInboxAsset(t, s, camp, first, "第二件")
	const filters = "&group=5&class=一班&q=林+00&submission="
	missing := getCollaborativeRoster(t, s, path+filters+"missing")
	if missing.Campaign != camp.ID || missing.School != "示例小学" || missing.Period != 7 || !missing.CanManage || missing.QRURL != "/admin/collaborative/qr-zip" {
		t.Fatal("roster context must identify the selected project period and manager actions")
	}
	if !slices.Equal(missing.Classes, []string{"一班", "二班"}) || len(missing.Groups) != camp.GroupCount || missing.Groups[4] != (rosterGroup{No: 5, Name: second.GroupName, Station: second.StationName, Order: second.HistoryOrder, Total: 4, Submitted: 1}) || missing.Groups[5].Total != 1 {
		t.Fatal("filters must retain all classes, group assignments and whole-group progress, counting each student once")
	}
	if missing.Filters != (rosterFilters{Q: "林 00", Class: "一班", Group: "5", Submission: "missing"}) || missing.Total != 2 || missing.Submitted != 1 {
		t.Fatal("counts must include both students matching the search, class and group, counting two works by one student once")
	}
	if len(missing.Students) != 1 || missing.Students[0] != (rosterStudent{ID: second.ID, Name: "林川", Code: "002", ClassName: "一班", Group: 5, Works: 0, Href: "/m/" + second.Token}) {
		t.Fatal("missing roster must expose only the matching student's details and link")
	}
	submitted := getCollaborativeRoster(t, s, path+filters+"submitted")
	if submitted.Total != 2 || submitted.Submitted != 1 || len(submitted.Students) != 1 || submitted.Students[0].ID != first.ID || submitted.Students[0].Works != 2 {
		t.Fatal("switching status must change rows without changing counts")
	}
	csv := s.get(t, path+filters+"missing&format=csv", 200)
	if strings.Count(csv, "\n") != 2 || !strings.Contains(csv, "一班,002,林川,") || strings.Contains(csv, second.Token) {
		t.Fatal("CSV must match the missing list without personal links")
	}
	checkStudentQRs(t, s, missing.QRURL+"?campaign=1"+filters+"missing", map[string]string{"002林川.png": "/admin/collaborative/qr/" + second.Token})
	page := s.get(t, path+filters+"missing", 200)
	if !strings.Contains(page, "/m/"+second.Token) || strings.Contains(page, first.Token) {
		t.Fatal("initial page must include only matching personal links")
	}
}

func TestCollaborativeRosterViewImportForms(t *testing.T) {
	s := newStudentSubmissionSite(t)
	s.login(t)
	s.seed(t, 1)
	child := collaborativeSeedRoster(t, s, 1, 1)[0]
	const path = "/admin/collaborative/students?campaign=1"
	draft := s.post(t, path, url.Values{"action": {"prefill"}, "source_activity": {"1"}}, 200)
	invalid := s.post(t, path, url.Values{"action": {"add_one"}}, 400)
	for _, body := range []string{draft, invalid} {
		if !strings.Contains(body, "/m/"+child.Token) || strings.Contains(body, "token-0") {
			t.Fatal("import draft and validation errors must retain only current-roster links")
		}
	}
	preview := s.post(t, path, url.Values{"action": {"preview"}, "roster_text": {"一班,002,小禾,1"}}, 200)
	if strings.Contains(preview, child.Token) {
		t.Fatal("an import preview must not include personal links from the roster")
	}
}

func TestCollaborativeRosterViewTeacherScope(t *testing.T) {
	admin := newStudentSubmissionSite(t)
	const path = "/admin/collaborative/students?campaign=1"
	admin.get(t, path+"&view=roster", 303)
	admin.login(t)
	admin.post(t, "/admin/collaborative/campaigns?campaign=1", url.Values{"action": {"create"}, "title": {"另一期"}, "deadline": {"2099-12-01T12:00"}}, 303)
	child := collaborativeSeedRoster(t, admin, 1, 1)[0]
	other := collaborativeSeedRoster(t, admin, 2, 1)[0]
	secret := identity.Token()
	admin.post(t, "/admin/team", url.Values{"action": {"create"}, "username": {"teacher"}, "password": {secret}}, 303)
	assign := func(role string) {
		t.Helper()
		admin.post(t, "/admin/team", url.Values{"action": {role}, "username": {"teacher"}, "kind": {"collaborative"}, "activity_id": {"1"}}, 303)
	}
	assign("assistant")
	teacher := teamBrowser(t, admin)
	teacher.post(t, "/admin/login", url.Values{"username": {"teacher"}, "password": {secret}}, 303)
	view := getCollaborativeRoster(t, teacher, path)
	if view.CanManage || view.QRURL != "" || view.PrintVersion != "" || view.Total != 1 || len(view.Students) != 1 || view.Students[0].Href != "/m/"+child.Token {
		t.Fatal("assistant must see the assigned roster without management or export actions")
	}
	teacher.get(t, path+"&view=roster&format=csv", 403)
	if strings.Contains(teacher.get(t, "/admin/collaborative/students?campaign=2&view=roster", 403), other.Token) {
		t.Fatal("denied response leaked a personal link from another campaign")
	}
	assign("owner")
	if owner := getCollaborativeRoster(t, teacher, path+"&q=不存在&from_period=invalid"); !owner.CanManage || owner.QRURL == "" || owner.Total != 0 || len(owner.Students) != 0 {
		t.Fatal("a filtered-out roster still has manager actions and must not load a draft")
	}
	assign("remove")
	teacher.get(t, path+"&view=roster", 403)
}
