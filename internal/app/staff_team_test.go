package app

import (
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"

	"sweet-camp/internal/identity"
)

func teamBrowser(t *testing.T, s *testSite) *testSite {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	browser := &testSite{app: s.app, server: s.server, client: &http.Client{Jar: jar, Timeout: s.client.Timeout, CheckRedirect: s.client.CheckRedirect}}
	browser.csrf = csrfPattern.FindStringSubmatch(browser.get(t, "/admin/login", 200))[1]
	return browser
}

func TestTeamAccountLifecycle(t *testing.T) {
	admin := newTestSite(t)
	admin.login(t)
	account := func(action, username, password string, status int) {
		t.Helper()
		admin.post(t, "/admin/team", url.Values{"action": {action}, "username": {username}, "password": {password}}, status)
	}
	password := identity.Token()
	for _, name := range []string{"", "AdMiN", "a\nb", strings.Repeat("张", 17)} {
		account("create", name, password, 400)
	}
	account("create", "River", "short", 400)
	account("create", "River", password, 303)
	account("create", "RIVER", identity.Token(), 409)
	admin.post(t, "/admin/team", url.Values{"action": {"owner"}, "username": {"river"}, "kind": {"individual"}, "activity_id": {"1"}}, 303)
	page := admin.get(t, "/admin/team", 200)
	if !strings.Contains(page, "River") || !strings.Contains(page, "重置密码") || strings.Contains(page, password) {
		t.Fatal("unexpected teacher directory or exposed password")
	}

	// Keep a second browser logged in throughout the administrator's changes.
	teacher := teamBrowser(t, admin)
	login := func(p string, status int) {
		t.Helper()
		teacher.post(t, "/admin/login", url.Values{"username": {"river"}, "password": {p}}, status)
	}
	login(password, 303)
	teacher.get(t, "/admin/team", 200)
	account("reset", "River", strings.Repeat("x", 129), 400)
	teacher.get(t, "/admin/team", 200)
	newPassword := identity.Token()
	account("reset", "River", newPassword, 303)
	teacher.get(t, "/admin/team", 303)
	login(password, 401)
	login(newPassword, 303)
	account("disable", "River", "", 303)
	teacher.get(t, "/admin/team", 303)
	account("enable", "River", "", 303)
	teacher.get(t, "/admin/team", 303)
	login(newPassword, 303)
	teacher.get(t, "/admin/team", 200)
}

func TestTeamOwnerScopeAndHandover(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	s.post(t, "/admin/collaborative/campaigns?campaign=1", url.Values{"action": {"create"}, "title": {"另一期红联"}, "deadline": {"2099-12-01T12:00"}}, 303)
	password := identity.Token()
	s.post(t, "/admin/team", url.Values{"action": {"create"}, "username": {"林老师"}, "password": {password}}, 303)
	if _, err := s.app.db.Exec(`INSERT INTO teachers(username,password_hash,enabled) VALUES
		('Next','',1), ('其他期老师','',1), ('停用教师','',0)`); err != nil {
		t.Fatal(err)
	}
	change := func(action, name, kind, period string, status int) {
		t.Helper()
		s.post(t, "/admin/team", url.Values{"action": {action}, "username": {name}, "kind": {kind}, "activity_id": {period}}, status)
	}
	change("owner", "林老师", "collaborative", "1", 303)
	change("owner", "其他期老师", "individual", "1", 303)
	change("assistant", "林老师", "individual", "1", 303)
	change("owner", "Next", "other", "1", 400)
	change("owner", "Next", "collaborative", "999", 404)
	change("owner", "停用教师", "collaborative", "1", 400)
	change("owner", "不存在", "collaborative", "1", 400)
	s.post(t, "/admin/login", url.Values{"username": {"林老师"}, "password": {password}}, 303)
	page := s.get(t, "/admin/team", 200)
	if !strings.Contains(page, `id="collaborative-1"`) || !strings.Contains(page, "添加助教") {
		t.Fatal("owner lost the roster after a failed handover")
	}
	for _, hidden := range []string{"另一期红联", `id="individual-1"`, "其他期老师", "停用教师", "Next", "创建账号", "重置密码", "更换负责人", "移除负责人"} {
		if strings.Contains(page, hidden) {
			t.Errorf("owner sees %s", hidden)
		}
	}
	for _, action := range []string{"create", "reset", "disable", "enable", "owner"} {
		change(action, "Next", "collaborative", "1", 403)
	}
	change("assistant", "Next", "collaborative", "2", 403)
	change("assistant", "Next", "individual", "1", 403)
	change("remove", "其他期老师", "individual", "1", 403)
	change("remove", "林老师", "collaborative", "1", 403)
	change("assistant", "林老师", "collaborative", "1", 403)
	change("assistant", "新账号", "collaborative", "1", 400)
	change("assistant", "停用教师", "collaborative", "1", 400)
	change("assistant", "next", "collaborative", "1", 303)
	if page := s.get(t, "/admin/team", 200); !strings.Contains(page, "Next") || !strings.Contains(page, "移除助教") {
		t.Fatal("added assistant missing from roster")
	}
	change("remove", "Next", "collaborative", "1", 303)
	if strings.Contains(s.get(t, "/admin/team", 200), "Next") {
		t.Fatal("removed assistant still on roster")
	}
	change("assistant", "Next", "collaborative", "1", 303)

	// Preserve the owner's authenticated browser through the handover.
	owner := s
	s = teamBrowser(t, owner)
	s.login(t)
	change("owner", "Next", "collaborative", "1", 303)
	owner.get(t, "/admin/team", 403)
	owner.post(t, "/admin/team", url.Values{"action": {"remove"}, "username": {"Next"}, "kind": {"collaborative"}, "activity_id": {"1"}}, 403)
	page = owner.get(t, "/admin/workbench", 200)
	if strings.Contains(page, `id="campaign-1"`) || !strings.Contains(page, `id="activity-1"`) {
		t.Fatal("handover must revoke only the old owner's selected period")
	}
	var role string
	if err := s.app.db.QueryRow(`SELECT r.role FROM teacher_roles r JOIN teachers t ON t.id=r.teacher_id
		WHERE t.username='Next' AND r.kind='collaborative' AND r.activity_id=1`).Scan(&role); err != nil || role != "owner" {
		t.Fatalf("assistant not promoted to owner: %q, %v", role, err)
	}
	change("remove", "Next", "collaborative", "1", 303)
}
