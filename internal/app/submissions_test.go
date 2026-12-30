package app

import (
	"fmt"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"sweet-camp/internal/identity"
	"sweet-camp/internal/submission"
)

func TestIndividualWorksStayPrivateToTheSelectedPeriod(t *testing.T) {
	s := newTestSite(t)
	s.seed(t, 3)
	const path = "/admin?activity=1&view=works"
	s.get(t, path, 303)
	s.login(t)
	s.post(t, "/admin/activities", url.Values{"title": {"另一期活动"}, "deadline": {"2099-12-01T12:00"}}, 303)
	if _, err := s.app.db.Exec(`INSERT INTO students(activity_id,class_name,name,student_number,token) VALUES (2,'一班','另期学生','000','other-period')`); err != nil {
		t.Fatal(err)
	}
	s.upload(t, "token-0", identity.Token(), "第一张剪纸", "first.png", tinyPNG, 200)
	s.upload(t, "token-0", identity.Token(), "第二张剪纸", "second.png", tinyPNG, 200)
	s.upload(t, "token-2", identity.Token(), "折纸作品", "third.png", tinyPNG, 200)
	s.upload(t, "other-period", identity.Token(), "其他期作品", "other.png", tinyPNG, 200)
	s.post(t, "/admin/activities/1", url.Values{"action": {"archive"}}, 303)
	body := s.get(t, path, 200)
	for _, want := range []string{"第一张剪纸", "第二张剪纸", "折纸作品", "/s/token-0#gallery", "/s/token-2/file/", "/admin/exports?activity=1"} {
		if !strings.Contains(body, want) {
			t.Errorf("archived submissions missing %q", want)
		}
	}
	token0Files := map[string]bool{}
	for _, match := range regexp.MustCompile(`/s/token-0/file/\d+`).FindAllString(body, -1) {
		token0Files[match] = true
	}
	if len(token0Files) != 2 || strings.Contains(body, "token-1") || strings.Contains(body, "other-period") || strings.Contains(body, "其他期作品") {
		t.Fatal("expected both private works from the same student, without missing students or another period's links")
	}
	request := staffRequest(httptest.NewRequest("GET", path+"&class=一班&q=000", nil), "individual", 1, "assistant")
	w := httptest.NewRecorder()
	s.app.admin(w, request)
	filtered := w.Body.String()
	if w.Code != 200 || !strings.Contains(filtered, "第一张剪纸") || strings.Contains(filtered, "token-2") || strings.Contains(filtered, "/admin/exports") {
		t.Fatal("assistant should see only filtered works and no download records")
	}
	w = httptest.NewRecorder()
	s.app.admin(w, staffRequest(httptest.NewRequest("GET", path, nil), "individual", 2, "owner"))
	if w.Code != 403 || strings.Contains(w.Body.String(), "token-0") {
		t.Fatal("a different period's owner saw private works")
	}
	archive := s.get(t, "/admin/export?activity=1", 200)
	files := exportContents(t, strings.NewReader(archive), int64(len(archive)))
	if manifest := files["作品清单.csv"]; !strings.Contains(manifest, "第一张剪纸") || !strings.Contains(manifest, "学生1") || strings.Contains(manifest, "token-") {
		t.Fatal("the ZIP must retain the full roster without private links")
	}
}

func TestSubmissionFilters(t *testing.T) {
	s := newStudentSubmissionSite(t)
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
	check := func(g1, g2 submission.Progress, total1, total2 int) {
		t.Helper()
		p, err := submission.ByGroup(t.Context(), s.app.db, camp.ID)
		if err != nil || p[first.GroupID] != g1 || p[second.GroupID] != g2 {
			t.Fatal(p, err)
		}
		view := getCollaborativeRoster(t, s, "/admin/collaborative/students?campaign=1&submission=missing")
		one, two := view.Groups[0], view.Groups[1]
		if one.Total != total1 || one.Submitted != g1.Submitted || two.Total != total2 || two.Submitted != g2.Submitted {
			t.Fatalf("group picker must follow current assignments and count only personal submissions: %+v, %+v", one, two)
		}
	}
	check(submission.Progress{Submitted: 1, Assets: 2}, submission.Progress{Assets: 1}, 1, 1)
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
	check(submission.Progress{}, submission.Progress{Submitted: 1, Assets: 3}, 0, 2)
	if _, err := s.app.db.Exec("UPDATE group_assets SET deleted_by_student=1 WHERE student_id=?", first.ID); err != nil {
		t.Fatal(err)
	}
	check(submission.Progress{}, submission.Progress{Assets: 1}, 0, 2)
	if got := s.get(t, roster+"&group=2", 200); strings.Count(got, "未提交") != 2 {
		t.Fatal(got)
	}
}
