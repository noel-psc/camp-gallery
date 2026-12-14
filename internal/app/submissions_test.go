package app

import (
	"fmt"
	"strings"
	"testing"

	"sweet-camp/internal/identity"
	"sweet-camp/internal/submission"
)

func TestSubmissionFilters(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	s.seed(t, 2)
	s.upload(t, "token-0", identity.Token(), "个人", "a.png", tinyPNG, 200)
	const personal = "/admin?activity=1&format=csv&submission="
	if got := s.get(t, personal+"missing", 200); !strings.Contains(got, "001,学生1,,0,未提交") || strings.Contains(got, "学生0") || strings.Contains(got, "token-") {
		t.Fatal(got)
	}
	if got := s.get(t, personal+"submitted&class=一班&q=000", 200); !strings.Contains(got, "000,学生0,,1,已提交") || strings.Contains(got, "学生1") {
		t.Fatal(got)
	}
	camp := collaborativeDefaultCampaign(t, s.app)
	students := collaborativeSeedRoster(t, s, camp.ID, 2)
	first, second := students[0], students[1]
	collaborativeInboxAsset(t, s, camp, first, "作品一")
	collaborativeInboxAsset(t, s, camp, first, "作品二")
	for _, mode := range []string{"group", "camp"} {
		status, _, _ := collaborativeUploadMultipart(t, s.client, s.server.URL+"/admin/collaborative/upload?campaign=1&mode="+mode, map[string]string{
			"request_id": identity.Token(), "csrf": s.csrf, "group_id": fmt.Sprint(second.GroupID), "body": "集体记录",
		}, "", "", nil)
		if status != 200 {
			t.Fatal(mode, status)
		}
	}
	check := func(g1, g2 submission.Progress) {
		t.Helper()
		p, err := submission.ByGroup(t.Context(), s.app.db, camp.ID)
		if err != nil || p[first.GroupID] != g1 || p[second.GroupID] != g2 {
			t.Fatal(p, err)
		}
	}
	check(submission.Progress{Submitted: 1, Assets: 2}, submission.Progress{Assets: 1})
	const roster = "/admin/collaborative/students?campaign=1&format=csv&submission=missing"
	if got := s.get(t, roster+"&group=2&class=四年级1班&q=002", 200); !strings.Contains(got, "002,红联学生02") || strings.Contains(got, first.Name) || strings.Contains(got, second.Token) {
		t.Fatal(got)
	}
	if got := s.get(t, roster+"&group=1", 200); strings.Count(got, "\n") != 1 {
		t.Fatal(got)
	}
	if _, err := s.app.db.Exec("UPDATE session_students SET group_id=? WHERE id=?", second.GroupID, first.ID); err != nil {
		t.Fatal(err)
	}
	check(submission.Progress{}, submission.Progress{Submitted: 1, Assets: 3})
	if _, err := s.app.db.Exec("UPDATE group_assets SET deleted_by_student=1 WHERE student_id=?", first.ID); err != nil {
		t.Fatal(err)
	}
	check(submission.Progress{}, submission.Progress{Assets: 1})
	if got := s.get(t, roster+"&group=2", 200); strings.Count(got, "未提交") != 2 {
		t.Fatal(got)
	}
}
