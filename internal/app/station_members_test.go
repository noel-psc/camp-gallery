package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/roster"
)

func checkMemberPrivacy(t *testing.T, body string) {
	t.Helper()
	for _, hidden := range []string{
		"个人空间", "个人码", "二维码", "保留原码", "访问码", "代传", "催交", "已交", "未交", "提交情况", "提交状态",
		"/m/", "/admin/collaborative/qr", "#teacher-student", "reset_token", `name="submission"`,
		`"submission":`, `"submitted":`, `"works":`, `"href":`, `"qrURL":`, `"printVersion":`,
	} {
		if strings.Contains(body, hidden) {
			t.Errorf("member roster exposes %q", hidden)
		}
	}
}

func TestHistoricalMemberRoster(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	camp := seedFlexibleCourse(t, s, collaborative.Course{Historical: true}, 0)
	path := fmt.Sprintf("/admin/collaborative/students?campaign=%d", camp.ID)
	const rows = "一班,001,林禾,5\n一班,002,林川,5\n一班,003,叶青,5\n一班,004,林晓,6\n二班,005,林雨,5"
	s.post(t, path, url.Values{"action": {"commit"}, "roster_text": {rows}}, 303)
	students, err := collaborative.ListStudents(t.Context(), s.app.db, camp.ID)
	if err != nil || len(students) != 5 {
		t.Fatal("expected five imported members", err)
	}
	first := students[0]
	// A legacy personal work must not affect membership, even via a bookmarked filter.
	if _, err := s.app.db.Exec(`INSERT INTO group_assets(campaign_id,station_id,group_id,student_id,scope,source,kind,title,created_at)
		VALUES(?,?,?,?,'student','student','note','旧记录','2026-01-01')`, camp.ID, inboxStationID(t, s, first), first.GroupID, first.ID); err != nil {
		t.Fatal(err)
	}
	filtered := path + "&group=5&class=一班&q=林+00&submission="
	page := s.get(t, filtered+"missing", 200)
	checkMemberPrivacy(t, page)
	for _, want := range []string{"<h1>小组成员</h1>", "林禾", "林川", first.StationName, `name="original_name"`, `name="original_group_no"`, `value="update_student"`, `value="csv"`} {
		if !strings.Contains(page, want) {
			t.Errorf("server-rendered roster missing %q", want)
		}
	}
	if strings.Contains(page, first.Token) || strings.Contains(page, "林雨") {
		t.Fatal("server-rendered roster exposed a token or an excluded member")
	}
	data := s.get(t, filtered+"submitted&view=roster", 200)
	checkMemberPrivacy(t, data)
	var view collaborativeRoster
	if err := json.Unmarshal([]byte(data), &view); err != nil {
		t.Fatal(err)
	}
	if !view.Historical || view.Total != 2 || len(view.Students) != 2 || view.Students[0].Code != "001" || view.Students[1].Code != "002" || view.Groups[4].Total != 4 || strings.Contains(data, first.Token) {
		t.Fatal("roster refresh lost the current selection or exposed a token")
	}
	csv := s.get(t, filtered+"missing&format=csv", 200)
	checkMemberPrivacy(t, csv)
	if got := strings.TrimPrefix(csv, "\ufeff"); got != "班级,学号或编号,姓名,小组号\n一班,001,林禾,5\n一班,002,林川,5\n" {
		t.Fatal("member CSV must retain the filtered list, group numbers and leading zeros")
	}
	s.post(t, path, url.Values{"action": {"reset_token"}, "student_id": {fmt.Sprint(first.ID)}}, 403)
	current, err := collaborative.GetStudentByID(t.Context(), s.app.db, camp.ID, first.ID)
	if err != nil || current.Token != first.Token {
		t.Fatal("rejected reset changed the legacy link", err)
	}
	resp, err := s.client.Head(s.server.URL + path + "&view=roster")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("member print check returned %s", resp.Status)
	}

	w := httptest.NewRecorder()
	s.app.collaborativeAdminStudents(w, staffRequest(httptest.NewRequest("GET", path, nil), "collaborative", camp.ID, "assistant"))
	assistant := w.Body.String()
	checkMemberPrivacy(t, assistant)
	if w.Code != 200 || !strings.Contains(assistant, "林禾") || strings.Contains(assistant, `value="csv"`) || strings.Contains(assistant, `value="update_student"`) || strings.Contains(assistant, "导入名单") {
		t.Fatal("assistants need read-only membership without export actions")
	}
	if _, err := s.app.db.Exec("UPDATE collaborative_sessions SET archived=1 WHERE id=?", camp.ID); err != nil {
		t.Fatal(err)
	}
	archived := s.get(t, path, 200)
	checkMemberPrivacy(t, archived)
	if !strings.Contains(archived, "林川") || strings.Contains(archived, `value="update_student"`) || strings.Contains(archived, `value="add_one"`) {
		t.Fatal("archive must retain members without offering edits")
	}
}

func TestHistoricalMemberImportAndEdit(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	s.seed(t, 1)
	camp := seedFlexibleCourse(t, s, collaborative.Course{Historical: true}, 0)
	path := fmt.Sprintf("/admin/collaborative/students?campaign=%d", camp.ID)
	draft := s.post(t, path, url.Values{"action": {"prefill"}, "source_activity": {"1"}}, 200)
	checkMemberPrivacy(t, draft)
	if !strings.Contains(draft, "一班\t000\t学生0\t") || strings.Contains(draft, "token-0") {
		t.Fatal("draft must import only class, number and name from the source activity")
	}
	save := func(form url.Values) {
		t.Helper()
		form.Set("csrf", s.csrf)
		resp, err := s.client.PostForm(s.server.URL+path, form)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		location, err := resp.Location()
		if err != nil || resp.StatusCode != http.StatusSeeOther || location.Query().Get("notice") == "" {
			t.Fatalf("%s did not redirect with a notice: %s, %v", form.Get("action"), resp.Status, err)
		}
		checkMemberPrivacy(t, location.Query().Get("notice"))
	}
	save(url.Values{"action": {"add_one"}, "class_name": {"一班"}, "student_code": {"000"}, "name": {"学生0"}, "group_no": {"1"}})
	save(url.Values{"action": {"commit"}, "roster_text": {"一班,001,原名,2"}})
	const text = "一班,000,学生0,1\n一班,001,新名,3\n一班,002,新成员,2"
	form := url.Values{"action": {"preview"}, "roster_text": {text}}
	preview := s.post(t, path, form, 200)
	checkMemberPrivacy(t, preview)
	if !strings.Contains(preview, `name="apply_conflicts"`) || !strings.Contains(preview, "原名 / 第2组") {
		t.Fatal("conflicts must show the previous name and group before confirmation")
	}
	status, _, raw := collaborativeUploadMultipart(t, s.client, s.server.URL+path, map[string]string{"csrf": s.csrf, "action": "preview"}, "roster_file", "members.csv", []byte(text))
	checkMemberPrivacy(t, raw)
	var result roster.Preview
	if err := json.Unmarshal([]byte(raw), &result); err != nil || status != 200 || result.ConflictCount != 1 || result.Unchanged != 1 || result.NewCount != 1 {
		t.Fatal("CSV preview must distinguish all three membership changes", status, err)
	}
	form.Set("action", "commit")
	checkMemberPrivacy(t, s.post(t, path, form, 400))
	form.Set("apply_conflicts", "1")
	save(form)
	edit := url.Values{
		"action": {"update_student"}, "student_id": {fmt.Sprint(result.Rows[1].ExistingID)}, "name": {"改名"}, "group_no": {"4"},
		"original_name": {"新名"}, "original_group_no": {"3"},
	}
	save(edit)
	edit.Set("name", "过期修改")
	s.post(t, path, edit, 409)
	if got := s.get(t, path+"&group=4&format=csv", 200); !strings.Contains(got, "一班,001,改名,4") || strings.Contains(got, "过期修改") {
		t.Fatal("reassignment must persist the new name and reject stale edits")
	}
}
