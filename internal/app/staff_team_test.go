package app

import (
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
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
	admin.post(t, "/admin/team", url.Values{"action": {"create"}, "username": {"River"}, "display_name": {" 林老师 "}, "password": {password}}, 303)
	account("create", "RIVER", identity.Token(), 409)
	admin.post(t, "/admin/team", url.Values{"action": {"owner"}, "username": {"river"}, "kind": {"individual"}, "activity_id": {"1"}}, 303)
	page := admin.get(t, "/admin/team", 200)
	if !strings.Contains(page, `data-username="River">林老师`) || !strings.Contains(page, "重置密码") || strings.Contains(page, password) || strings.Contains(page, `name="action" value="assistant"`) {
		t.Fatal("unexpected teacher directory or exposed password")
	}

	// Keep a second browser logged in throughout the administrator's changes.
	teacher := teamBrowser(t, admin)
	const team = "/admin/team?kind=individual&activity_id=1"
	login := func(p string, status int) {
		t.Helper()
		teacher.post(t, "/admin/login", url.Values{"username": {"river"}, "password": {p}}, status)
	}
	login(password, 303)
	rename := func(name string, status int) {
		t.Helper()
		admin.post(t, "/admin/team", url.Values{"action": {"rename"}, "username": {"River"}, "display_name": {name}}, status)
	}
	for _, invalid := range []string{strings.Repeat("李", 41), "林\n老师", "林\x00老师"} {
		rename(invalid, 400)
	}
	rename("许老师", 303)
	if page := teacher.get(t, team, 200); !strings.Contains(page, "许老师") || strings.Contains(page, "林老师") {
		t.Fatal("name change did not reach the active teacher session")
	}
	var recorded bool
	if err := admin.app.db.QueryRow(`SELECT count(*)=1 FROM audit_events e JOIN teachers t ON t.id=e.resource_id
		WHERE e.scope='team' AND e.activity_id=0 AND e.action='修改教师姓名' AND t.username='River'`).Scan(&recorded); err != nil || !recorded {
		t.Fatalf("missing or duplicate name audit: %v", err)
	}
	rename("", 303)
	if page := teacher.get(t, team, 200); !strings.Contains(page, "River") || strings.Contains(page, "许老师") {
		t.Fatal("empty display name must fall back to the account")
	}
	account("reset", "River", strings.Repeat("x", 129), 400)
	teacher.get(t, team, 200)
	newPassword := identity.Token()
	account("reset", "River", newPassword, 303)
	teacher.get(t, team, 303)
	login(password, 401)
	login(newPassword, 303)
	account("disable", "River", "", 303)
	teacher.get(t, team, 303)
	account("enable", "River", "", 303)
	teacher.get(t, team, 303)
	login(newPassword, 303)
	teacher.get(t, team, 200)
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
	const team = "/admin/team?kind=collaborative&activity_id=1"
	s.get(t, "/admin/team", 303)
	page := s.get(t, team, 200)
	if !strings.Contains(page, `id="collaborative-1"`) || !strings.Contains(page, `name="action" value="assistant"`) {
		t.Fatal("owner lost the roster after a failed handover")
	}
	for _, hidden := range []string{"另一期红联", `id="individual-1"`, "其他期老师", "停用教师", "Next", "创建账号", "重置密码", "管理教师账号", "更换负责人", "移除负责人"} {
		if strings.Contains(page, hidden) {
			t.Errorf("owner sees %s", hidden)
		}
	}
	s.get(t, "/admin/team?kind=individual&activity_id=1", 403)
	s.get(t, "/admin/team?kind=collaborative&activity_id=1&from_period=1", 403)
	for _, action := range []string{"create", "rename", "reset", "disable", "enable", "owner", "copy"} {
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
	if page := s.get(t, team, 200); !strings.Contains(page, "Next") || !strings.Contains(page, "移除助教") {
		t.Fatal("added assistant missing from roster")
	}
	change("remove", "Next", "collaborative", "1", 303)
	if strings.Contains(s.get(t, team, 200), "Next") {
		t.Fatal("removed assistant still on roster")
	}
	change("assistant", "Next", "collaborative", "1", 303)

	// Preserve the owner's authenticated browser through the handover.
	owner := s
	s = teamBrowser(t, owner)
	s.login(t)
	change("owner", "Next", "collaborative", "1", 303)
	owner.get(t, team, 403)
	owner.post(t, "/admin/team", url.Values{"action": {"remove"}, "username": {"Next"}, "kind": {"collaborative"}, "activity_id": {"1"}}, 403)
	owner.get(t, "/admin/collaborative/students?campaign=1", 403)
	owner.get(t, "/admin?activity=1", 200)
	page = owner.get(t, "/admin/projects", 200)
	if strings.Contains(page, `/admin/sessions/collaborative/1`) || !strings.Contains(page, `href="/admin/sessions/individual/1"`) {
		t.Fatal("handover must revoke only the old owner's selected period")
	}
	var role string
	if err := s.app.db.QueryRow(`SELECT r.role FROM teacher_roles r JOIN teachers t ON t.id=r.teacher_id
		WHERE t.username='Next' AND r.kind='collaborative' AND r.activity_id=1`).Scan(&role); err != nil || role != "owner" {
		t.Fatalf("assistant not promoted to owner: %q, %v", role, err)
	}
	change("remove", "Next", "collaborative", "1", 303)
}

func TestTeamFocusedDirectory(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	secret := identity.Token()
	s.post(t, "/admin/team", url.Values{"action": {"create"}, "username": {"leader"}, "password": {secret}}, 303)
	if _, err := s.app.db.Exec(`INSERT INTO teachers(id,username,display_name,password_hash,enabled) VALUES
		(2,'visible','同组老师','',1),(3,'other','外校老师','',1),(4,'disabled','离校老师','',0);
		INSERT INTO teacher_roles VALUES (1,'collaborative',1,'owner'),(1,'individual',1,'owner'),
		(2,'individual',1,'assistant'),(4,'individual',1,'assistant')`); err != nil {
		t.Fatal(err)
	}
	path := "/admin/team?kind=collaborative&activity_id=1"
	page := s.get(t, path, 200)
	if !strings.Contains(page, "外校老师（other）") || strings.Contains(page, `id="individual-1"`) {
		t.Fatal("administrator needs a complete directory but only the focused roster")
	}
	if !strings.Contains(page, `href="/admin/collaborative/campaigns?campaign=1">返回本期设置`) || !strings.Contains(page, `href="/admin/team">管理教师账号`) {
		t.Fatal("administrator cannot reach settings or manage accounts from the selected period")
	}
	s.post(t, "/admin/login", url.Values{"username": {"leader"}, "password": {secret}}, 303)
	page = s.get(t, path, 200)
	if !strings.Contains(page, "同组老师（visible）") || !strings.Contains(page, `href="/admin/collaborative/inbox?campaign=1&amp;view=stations">返回站点提交`) {
		t.Fatal("owner cannot select a known colleague or return to the focused period")
	}
	if page := s.get(t, "/admin/team?kind=individual&activity_id=1", 200); !strings.Contains(page, `href="/admin?activity=1">返回学生名单`) {
		t.Fatal("individual owner must return to the correct roster, not a group with the same ID")
	}
	for _, route := range []string{"campaigns", "stations", "groups"} {
		s.get(t, "/admin/collaborative/"+route+"?campaign=1", 403)
	}
	for _, hidden := range []string{`id="individual-1"`, "外校老师", `value="other"`, "离校老师", `value="disabled"`, "复用往期分工"} {
		if strings.Contains(page, hidden) {
			t.Errorf("owner can see %s", hidden)
		}
	}
	add := func(username string, status int) {
		t.Helper()
		s.post(t, "/admin/team", url.Values{"kind": {"collaborative"}, "activity_id": {"1"}, "action": {"assistant"}, "username": {username}}, status)
	}
	add("外校老师", 400)
	add("oth", 400)
	add("other", 303)
	if !strings.Contains(s.get(t, path, 200), "外校老师") {
		t.Fatal("precise account did not add a new assistant")
	}
}

func TestTeamCopyRequiresCurrentPreview(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	exec := func(query string) {
		t.Helper()
		if _, err := s.app.db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	check := func(query string) {
		t.Helper()
		var ok bool
		if err := s.app.db.QueryRow(query).Scan(&ok); err != nil || !ok {
			t.Fatalf("%s: %v", query, err)
		}
	}
	// A previous individual period and the new collaborative period have the same ID.
	exec(`INSERT INTO activities(id,title,deadline,created_at) VALUES(2,'其他项目','',''),(3,'同一项目第三期','','');
		UPDATE project_sessions SET project_id=(SELECT project_id FROM project_sessions WHERE kind='individual' AND activity_id=1),session_no=2 WHERE kind='collaborative' AND activity_id=1;
		UPDATE project_sessions SET project_id=(SELECT project_id FROM project_sessions WHERE kind='individual' AND activity_id=1),session_no=3 WHERE kind='individual' AND activity_id=3;
		UPDATE activities SET archived=1 WHERE id=1;
		INSERT INTO teachers(id,username,display_name,password_hash,enabled) VALUES
		(1,'lead','林老师','',1),(2,'first','陈老师','',1),(3,'disabled','离职教师','',0),
		(4,'current','现任负责人','',1),(5,'new','新助教','',1),(6,'other','其他项目教师','',1);
		INSERT INTO teacher_roles VALUES (1,'individual',1,'owner'),(2,'individual',1,'assistant'),(3,'individual',1,'assistant'),
		(4,'collaborative',1,'owner'),(6,'individual',2,'owner')`)
	path := "/admin/team?kind=collaborative&activity_id=1"
	s.get(t, path+"&from_period=2", 404)
	s.get(t, path+"&from_period=3", 404)
	s.get(t, "/admin/team?kind=individual&activity_id=2&from_period=1", 404)
	confirm := regexp.MustCompile(`name="confirmation" value="([^"]+)"`)
	preview := func(path string, want ...string) string {
		t.Helper()
		page := s.get(t, path+"&from_period=1", 200)
		_, section, _ := strings.Cut(page, `class="team-preview"`)
		for _, text := range want {
			if !strings.Contains(section, text) {
				t.Fatalf("missing %s in preview: %s", text, section)
			}
		}
		match := confirm.FindStringSubmatch(section)
		if len(match) != 2 || strings.Contains(section, "其他项目教师") {
			t.Fatal("missing confirmation or unrelated project in preview")
		}
		return match[1]
	}
	form := url.Values{"action": {"copy"}, "kind": {"collaborative"}, "activity_id": {"1"}, "from_period": {"1"}}
	s.post(t, "/admin/team", form, 409)
	form.Set("confirmation", preview(path, "本期已有负责人", "陈老师", "账号已停用", "确认添加 1 位教师"))
	exec(`INSERT INTO teacher_roles VALUES (5,'individual',1,'assistant')`)
	s.post(t, "/admin/team", form, 409)
	check(`SELECT count(*)=1 AND min(teacher_id)=4 FROM teacher_roles WHERE kind='collaborative' AND activity_id=1`)
	form.Set("confirmation", preview(path, "新助教", "确认添加 2 位教师"))
	s.post(t, "/admin/team", form, 303)
	s.post(t, "/admin/team", form, 409)
	check(`SELECT count(*)=3 AND sum(role='owner' AND teacher_id=4)=1 AND sum(role='assistant' AND teacher_id IN (2,5))=2 FROM teacher_roles WHERE kind='collaborative' AND activity_id=1`)
	check(`SELECT count(*)=2 AND count(DISTINCT resource_id)=2 FROM audit_events WHERE action='复用助教' AND scope='collaborative' AND activity_id=1 AND resource_id IN (2,5)`)
	if page := s.get(t, path+"&from_period=1", 200); confirm.MatchString(page) || !strings.Contains(page, "已在本期任职") {
		t.Fatal("no-op copy should not ask for confirmation")
	}
	third := "/admin/team?kind=individual&activity_id=3"
	form.Set("kind", "individual")
	form.Set("activity_id", "3")
	s.post(t, "/admin/team", form, 409)
	form.Set("confirmation", preview(third, "确认添加 3 位教师"))
	exec(`UPDATE teachers SET enabled=0 WHERE id=2`)
	s.post(t, "/admin/team", form, 409)
	check(`SELECT count(*)=0 FROM teacher_roles WHERE kind='individual' AND activity_id=3`)
	form.Set("confirmation", preview(third, "确认添加 2 位教师"))
	s.post(t, "/admin/team", form, 303)
	check(`SELECT count(*)=2 AND sum(role='owner' AND teacher_id=1)=1 AND sum(role='assistant' AND teacher_id=5)=1 FROM teacher_roles WHERE kind='individual' AND activity_id=3`)
	check(`SELECT count(*)=1 FROM audit_events WHERE action='复用负责人' AND scope='individual' AND activity_id=3 AND resource_id=1`)
}
