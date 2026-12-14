package app

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	"sweet-camp/internal/identity"
	"sweet-camp/internal/individual"
)

func TestIndividualRosterPreviewAndConfirmation(t *testing.T) {
	s := newTestSite(t)
	s.seed(t, 2)
	s.login(t)
	s.upload(t, "token-1", identity.Token(), "保留的作品", "a.png", tinyPNG, 200)
	if _, err := s.app.db.Exec("UPDATE students SET student_number='' WHERE token='token-1'"); err != nil {
		t.Fatal(err)
	}
	const path = "/admin?activity=1"
	form := url.Values{"class_name": {"一班"}, "names": {"000 学生0\n001 学生1\n002 新同学"}, "action": {"preview"}}
	list := func() []individual.Student {
		t.Helper()
		students, err := individual.ListStudents(t.Context(), s.app.db, 1)
		if err != nil {
			t.Fatal(err)
		}
		return students
	}
	before := list()
	body := s.post(t, path, form, 200)
	for _, detail := range []string{"新增 1 人", "保留原码 2 人", "补齐学号", "确认导入名单"} {
		if !strings.Contains(body, detail) {
			t.Errorf("preview missing %q", detail)
		}
	}
	form.Set("action", "edit")
	s.post(t, path, form, 200)
	if got := list(); len(got) != 2 || got[0] != before[0] || got[1] != before[1] {
		t.Fatal("preview or edit changed the roster", got)
	}
	form.Set("action", "commit")
	s.post(t, path, form, 303)
	first := list()
	if len(first) != 3 || first[0].Token != "token-0" || first[1].StudentNumber != "001" || first[1].Token != "token-1" || first[1].Count != 1 {
		t.Fatal("import lost existing student identity or work", first)
	}
	s.post(t, path, form, 303)
	if got := list(); len(got) != 3 || got[2].Token != first[2].Token {
		t.Fatal("repeat confirmation changed the printed code", got)
	}
}

func TestIndividualRosterConflictsBeforeAndAfterPreview(t *testing.T) {
	s := newTestSite(t)
	s.seed(t, 1)
	s.login(t)
	const path = "/admin?activity=1"
	form := url.Values{"class_name": {"一班"}, "names": {"001 新同学\n000 重号"}, "action": {"preview"}}
	body := s.post(t, path, form, 200)
	if !strings.Contains(body, "学号 000 已对应 学生0") || strings.Contains(body, "确认导入名单") {
		t.Fatal("a conflicting roster should require correction")
	}
	form.Set("names", "001 新同学\n002 另一位同学")
	s.post(t, path, form, 200)
	// Another teacher claims the number after the preview, using the legacy POST.
	s.post(t, path, url.Values{"class_name": {"一班"}, "names": {"002 已入班"}}, 303)
	form.Set("action", "commit")
	s.post(t, path, form, 400)
	students, err := individual.ListStudents(t.Context(), s.app.db, 1)
	if err != nil || len(students) != 2 || students[1].Name != "已入班" {
		t.Fatal("a stale draft overwrote or partially imported students", students, err)
	}
}

func TestIndividualRosterDoesNotGuessMissingNumbers(t *testing.T) {
	s := newTestSite(t)
	s.seed(t, 1)
	s.login(t)
	if _, err := s.app.db.Exec("UPDATE students SET student_number='' WHERE token='token-0'"); err != nil {
		t.Fatal(err)
	}
	const path = "/admin?activity=1"
	form := url.Values{"class_name": {"一班"}, "names": {"001 学生0\n002 学生0"}, "action": {"preview"}}
	if body := s.post(t, path, form, 200); !strings.Contains(body, "同班同名") || strings.Contains(body, "确认导入名单") {
		t.Fatal("cannot tell which number belongs to the unnumbered space")
	}
	form.Del("action")
	s.post(t, path, form, 400)
	students, err := individual.ListStudents(t.Context(), s.app.db, 1)
	if err != nil || len(students) != 1 || students[0].Token != "token-0" || students[0].StudentNumber != "" {
		t.Fatal("an ambiguous match changed the original space", students, err)
	}
}

func TestGroupRosterCorrectionsRequireNewPreview(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	const path = "/admin/collaborative/students?campaign=1"
	form := url.Values{"action": {"preview"}, "roster_text": {"一班,001,小禾,1\n一班,002,小星,0"}}
	if body := s.post(t, path, form, 200); !strings.Contains(body, "小组号无效") || strings.Contains(body, "确认导入名单") {
		t.Fatal("a draft with an invalid group must not offer confirmation")
	}
	form.Set("action", "edit")
	body := s.post(t, path, form, 200)
	if !strings.Contains(body, "一班,002,小星,0") || strings.Contains(body, "确认导入名单") {
		t.Fatal("editing lost the original rows or left a stale confirmation")
	}
	if strings.Contains(s.get(t, path, 200), "小禾") {
		t.Fatal("previewing imported the valid rows of a rejected draft")
	}
}

func TestRosterPrintingUsesListFilters(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	s.seed(t, 2)
	s.upload(t, "token-0", identity.Token(), "个人作品", "a.png", tinyPNG, 200)
	const cards = "/admin/cards?activity=1&layout=labels"
	body := s.get(t, cards+"&submission=missing&q="+url.QueryEscape("一班 学生"), 200)
	if !strings.Contains(body, "token-1") || strings.Contains(body, "token-0") {
		t.Fatal("printed labels did not match individual search and submission state")
	}
	body = s.get(t, cards+"&student=1", 200)
	if !strings.Contains(body, "token-0") || strings.Contains(body, "token-1") {
		t.Fatal("reprint included another student")
	}
	s.get(t, cards+"&student=bad", 400)
	s.get(t, cards+"&student=999", 404)
	camp := collaborativeDefaultCampaign(t, s.app)
	students := collaborativeSeedRoster(t, s, camp.ID, 2)
	collaborativeInboxAsset(t, s, camp, students[0], "第一组作品")
	qr := fmt.Sprintf("/admin/collaborative/qr?campaign=%d", camp.ID)
	s.get(t, qr+"&student=999", 404)
	body = s.get(t, qr+"&submission=missing&q="+url.QueryEscape("四年级1班 红联"), 200)
	if !strings.Contains(body, students[1].Token) || strings.Contains(body, students[0].Token) || strings.Contains(body, "/qr/share?") {
		t.Fatal("print included students outside the filter or mixed in a public QR")
	}
	body = s.get(t, qr+"&only_share=1", 200)
	if !strings.Contains(body, "/qr/share?") || strings.Contains(body, students[0].Token) || strings.Contains(body, students[1].Token) {
		t.Fatal("public poster must not include personal codes")
	}
}
