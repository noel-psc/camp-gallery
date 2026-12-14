package main

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
)

func sessionPageProject(t *testing.T, s *testSite, kind string) string {
	t.Helper()
	var project int64
	if err := s.app.db.QueryRow(`SELECT project_id FROM project_sessions WHERE kind=? AND activity_id=1`, kind).Scan(&project); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("/admin/projects/%d", project)
}

func TestSessionPagePreviewAndSnapshot(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	s.seed(t, 1)
	project := sessionPageProject(t, s, "individual")
	editor := project + "/sessions/1/page"
	if strings.Contains(s.get(t, "/s/token-0", 200), `aria-label="本期介绍"`) {
		t.Fatal("existing student space gained an empty introduction")
	}
	form := url.Values{
		"action": {"preview"}, "layout": {"journal"}, "palette": {"lake"},
		"title": {"看见一条河"}, "intro": {"从桥上看向下游"},
		"heading": {"观察", "", "分享"}, "body": {"描出河岸的轮廓", "", "讲讲河流的颜色"},
	}
	preview := s.post(t, editor, form, 200)
	if !strings.Contains(preview, "session-journal session-lake") || !strings.Contains(preview, "<h3>分享</h3>") || strings.Contains(preview, "token-0") {
		t.Fatal("preview did not render the selected design independently of the roster")
	}
	if strings.Contains(s.get(t, "/s/token-0", 200), "看见一条河") || strings.Contains(s.get(t, editor, 200), "看见一条河") {
		t.Fatal("preview was published or stored")
	}
	form.Set("action", "publish")
	s.post(t, editor, form, 303)
	open := url.Values{
		"action": {"session"}, "number": {"2"}, "school": {"实验小学"}, "held_on": {"2027-04-02"},
		"capacity": {"20"}, "deadline": {"2099-12-31T12:00"}, "page_source": {"copy:1"}, "roster_id": {"1"},
	}
	s.post(t, project, open, 303)
	var token string
	if err := s.app.db.QueryRow(`SELECT token FROM students WHERE activity_id=2`).Scan(&token); err != nil {
		t.Fatal(err)
	}
	form.Set("title", "第一期修订")
	s.post(t, editor, form, 303)
	copyPath := "/s/" + token
	copyPage := s.get(t, copyPath, 200)
	for _, want := range []string{"看见一条河", "从桥上看向下游", "session-journal session-lake", "描出河岸的轮廓", "讲讲河流的颜色"} {
		if !strings.Contains(copyPage, want) {
			t.Fatalf("new issue lost %q from its snapshot", want)
		}
	}
	if strings.Contains(copyPage, "第一期修订") || strings.Contains(copyPage, "token-0") {
		t.Fatal("copy linked to the original issue")
	}
	form.Set("title", "第二期独立修改")
	form.Set("layout", "poster")
	form.Del("heading")
	form.Del("body")
	s.post(t, project+"/sessions/2/page", form, 303)
	if body := s.get(t, copyPath, 200); !strings.Contains(body, "第二期独立修改") || !strings.Contains(body, "session-poster") || strings.Contains(body, "描出河岸的轮廓") {
		t.Fatal("changing layout or removing modules failed")
	}
	if body := s.get(t, "/s/token-0", 200); !strings.Contains(body, "第一期修订") || strings.Contains(body, "第二期独立修改") {
		t.Fatal("editing the copy affected the original")
	}
	s.post(t, "/admin/activities/1", url.Values{"action": {"archive"}}, 303)
	if body := s.get(t, editor, 200); !strings.Contains(body, "第一期修订") || strings.Contains(body, "保存并发布") {
		t.Fatal("archived editor should display the published version read-only")
	}
	s.post(t, editor, form, 403)
	open.Set("number", "3")
	s.post(t, project, open, 303)
	if body := s.get(t, project+"/sessions/3/page", 200); !strings.Contains(body, "第一期修订") || !strings.Contains(body, "保存并发布") {
		t.Fatal("copying an archived page should create an editable snapshot")
	}
}

func TestSessionPageScopeAndValidation(t *testing.T) {
	s := newTestSite(t)
	project := sessionPageProject(t, s, "individual")
	editor := project + "/sessions/1/page"
	s.get(t, editor, 303)
	s.login(t)
	secret := randomID()
	s.post(t, "/admin/team", url.Values{"action": {"create"}, "username": {"负责老师"}, "password": {secret}}, 303)
	s.post(t, "/admin/team", url.Values{"action": {"owner"}, "kind": {"individual"}, "activity_id": {"1"}, "username": {"负责老师"}}, 303)
	teacher := teamBrowser(t, s)
	teacher.post(t, "/admin/login", url.Values{"username": {"负责老师"}, "password": {secret}}, 303)
	form := url.Values{"action": {"publish"}, "layout": {"poster"}, "palette": {"clay"}, "title": {"林中一日"}}
	teacher.get(t, editor, 403)
	teacher.post(t, editor, form, 403)
	s.post(t, "/admin/activities", url.Values{"title": {"另一项目"}, "deadline": {"2099-12-31T12:00"}}, 303)
	s.get(t, project+"/sessions/2/page", 404)
	s.post(t, project+"/sessions/2/page", form, 404)
	open := url.Values{"action": {"session"}, "number": {"2"}, "school": {"实验小学"}, "held_on": {"2027-04-02"}, "capacity": {"20"}, "deadline": {"2099-12-31T12:00"}}
	for source, status := range map[string]int{"copy:2": 404, "copy:3": 404, "copy:bad": 400, "unknown": 400} {
		open.Set("page_source", source)
		s.post(t, project, open, status)
	}
	open.Set("page_source", "poster")
	s.post(t, project, open, 303)
	if body := s.get(t, project+"/sessions/3/page", 200); !strings.Contains(body, "session-poster") || !strings.Contains(body, "第2期") {
		t.Fatal("choosing a new layout did not initialize this issue")
	}
	for _, url := range []string{"https://camp.example.test/m/private", "/s/private"} {
		form.Set("intro", url)
		s.post(t, editor, form, 400)
	}
	form.Del("intro")
	for field, invalid := range map[string]string{"action": "save-unknown", "layout": "freeform", "palette": "other", "title": strings.Repeat("林", 81), "intro": strings.Repeat("林", 1001)} {
		old := form.Get(field)
		form.Set(field, invalid)
		s.post(t, editor, form, 400)
		form.Set(field, old)
	}
	form["heading"], form["body"] = []string{"一", "二", "三", "四"}, []string{"", "", "", ""}
	s.post(t, editor, form, 400)
	if strings.Contains(s.get(t, editor, 200), "林中一日") {
		t.Fatal("invalid or unauthorized write modified the published page")
	}
}

func TestSessionPageCollaborativeVisibility(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	s.seed(t, 1)
	camp := collaborativeDefaultCampaign(t, s.app)
	student := collaborativeSeedRoster(t, s, camp.ID, 1)[0]
	editor := sessionPageProject(t, s, "collaborative") + "/sessions/1/page"
	form := url.Values{
		"action": {"publish"}, "layout": {"standard"}, "palette": {"clay"}, "title": {"石桥拓印"},
		"intro": {"纸上记录 <桥> & 水"}, "heading": {"工具"}, "body": {"<b>薄纸</b>"},
	}
	s.post(t, editor, form, 303)
	visitor := teamBrowser(t, s)
	public := visitor.get(t, "/c/"+camp.ShareToken, 200)
	if strings.Contains(public, student.Name) || strings.Contains(public, student.Token) || strings.Contains(public, "token-0") {
		t.Fatal("public page exposed a private identity")
	}
	for _, body := range []string{public, visitor.get(t, "/m/"+student.Token, 200)} {
		if !strings.Contains(body, "石桥拓印") || !strings.Contains(body, "&lt;桥&gt; &amp; 水") || !strings.Contains(body, "&lt;b&gt;薄纸&lt;/b&gt;") {
			t.Fatal("public and student pages must display the same plain-text modules")
		}
	}
	if strings.Contains(visitor.get(t, "/s/token-0", 200), "石桥拓印") {
		t.Fatal("a numeric ID collision exposed a different project's page")
	}
	s.post(t, "/admin/collaborative/campaigns?campaign=1", url.Values{"action": {"archive"}}, 303)
	form.Set("title", "不应发布")
	s.post(t, editor, form, 403)
	if !strings.Contains(visitor.get(t, "/c/"+camp.ShareToken, 200), "石桥拓印") {
		t.Fatal("archival removed the published page")
	}
}
