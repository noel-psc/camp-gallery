package app

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"sweet-camp/internal/identity"
)

func checkStudentQRs(t *testing.T, s *testSite, path string, want map[string]string) {
	t.Helper()
	resp, err := s.client.Get(s.server.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/zip" || !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment;") {
		t.Fatalf("GET %s: %s, %v", path, resp.Status, resp.Header)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if len(archive.File) != len(want) {
		t.Fatalf("GET %s: expected %d PNGs, got %d", path, len(want), len(archive.File))
	}
	seen := make(map[string]bool)
	for _, file := range archive.File {
		pngPath, ok := want[file.Name]
		if !ok || seen[file.Name] {
			t.Fatalf("GET %s: unexpected or duplicate filename %q", path, file.Name)
		}
		seen[file.Name] = true
		reader, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		png, err := io.ReadAll(reader)
		reader.Close()
		if err != nil || !bytes.HasPrefix(png, []byte("\x89PNG\r\n\x1a\n")) || string(png) != s.get(t, pngPath, 200) {
			t.Fatalf("wrong student PNG for %s: %v", file.Name, err)
		}
	}
}

func TestStudentQRZipSelection(t *testing.T) {
	s := newStudentSubmissionSite(t)
	const individual = "/admin/qr-zip?activity=1"
	const group = "/admin/collaborative/qr-zip?campaign=1"
	for _, path := range []string{individual, group} {
		s.get(t, path, 303)
	}
	s.login(t)
	for _, path := range []string{individual, group} {
		if !strings.Contains(s.get(t, path, 400), "导入名单") {
			t.Fatal("empty roster needs a useful error")
		}
	}
	s.seed(t, 2)
	s.upload(t, "token-0", identity.Token(), "个人作品", "a.png", tinyPNG, 200)
	checkStudentQRs(t, s, individual, map[string]string{"000学生0.png": "/admin/qr/token-0", "001学生1.png": "/admin/qr/token-1"})
	checkStudentQRs(t, s, individual+"&submission=missing&q="+url.QueryEscape("一班 学生"), map[string]string{"001学生1.png": "/admin/qr/token-1"})
	checkStudentQRs(t, s, individual+"&student=1", map[string]string{"000学生0.png": "/admin/qr/token-0"})
	camp := collaborativeDefaultCampaign(t, s.app)
	students := collaborativeSeedRoster(t, s, camp.ID, 2)
	collaborativeInboxAsset(t, s, camp, students[0], "第一组作品")
	first := "/admin/collaborative/qr/" + students[0].Token
	second := "/admin/collaborative/qr/" + students[1].Token
	checkStudentQRs(t, s, group, map[string]string{"001红联学生01.png": first, "002红联学生02.png": second})
	checkStudentQRs(t, s, group+"&submission=missing&q="+url.QueryEscape("四年级1班 红联"), map[string]string{"002红联学生02.png": second})
	checkStudentQRs(t, s, group+"&group=1", map[string]string{"001红联学生01.png": first})
	checkStudentQRs(t, s, group+fmt.Sprintf("&student=%d", students[1].ID), map[string]string{"002红联学生02.png": second})
	for _, path := range []string{individual, group} {
		for _, query := range []string{"&student=bad", "&student=", "&student=1&student=2", "&submission=bad", "&group=-1", "&class=unknown"} {
			s.get(t, path+query, 400)
		}
		s.get(t, path+"&student=999", 404)
		s.get(t, path+"&student=1&submission=missing", 404)
	}
}

func TestPrintChecksUseCurrentFilteredIdentities(t *testing.T) {
	admin := newStudentSubmissionSite(t)
	admin.login(t)
	admin.seed(t, 2)
	other := teamBrowser(t, admin)
	other.login(t)
	check := func(path, version string, status int) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodHead, admin.server.URL+path+"&view=roster", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Roster-Version", version)
		resp, err := other.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != status || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("print check for %s: %s, want %d and no-store", path, resp.Status, status)
		}
	}
	const path = "/admin?activity=1&q=000&submission=missing"
	_, rest, ok := strings.Cut(other.get(t, path, 200), `data-print-version="`)
	version, _, _ := strings.Cut(rest, `"`)
	if !ok || version == "" {
		t.Fatal("the filtered roster has no print version")
	}
	check(path, version, 204)
	check("/admin?activity=1", version, 409)
	admin.post(t, "/admin/students/token-0", url.Values{
		"action": {"save"}, "class_name": {"一班"}, "name": {"改名后仍符合筛选"}, "student_number": {"000"},
	}, 303)
	check(path, version, 409)

	student := collaborativeSeedRoster(t, admin, 1, 2)[0]
	const roster = "/admin/collaborative/students?campaign=1&group=1"
	view := getCollaborativeRoster(t, other, roster)
	check(roster, view.PrintVersion, 204)
	collaborativeInboxAsset(t, admin, collaborativeDefaultCampaign(t, admin.app), student, "进度变化")
	check(roster, view.PrintVersion, 204)
	check(roster+"&submission=missing", view.PrintVersion, 409)
	admin.post(t, roster, url.Values{"action": {"reset_token"}, "student_id": {fmt.Sprint(student.ID)}}, 303)
	check(roster, view.PrintVersion, 409)
}

func TestStudentQRZipRejectsInvalidNamesAndCollisions(t *testing.T) {
	s := newStudentSubmissionSite(t)
	s.login(t)
	s.seed(t, 2)
	const path = "/admin/qr-zip?activity=1"
	if _, err := s.app.db.Exec(`UPDATE students SET name='小禾',student_number='A01' WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ number, name, message string }{
		{"", "小星", "缺少学号"},
		{"../", "小星", "文件名"},
		{"Co", "N", "文件名"},
		{"002", `小\星`, "文件名"},
		{"002", "小\n星", "文件名"},
		{"A01", "小禾", "按班级"},
		{"a01", "小禾", "按班级"},
	} {
		if _, err := s.app.db.Exec(`UPDATE students SET class_name='二班',student_number=?,name=? WHERE id=2`, tc.number, tc.name); err != nil {
			t.Fatal(err)
		}
		if body := s.get(t, path, 400); !strings.Contains(body, tc.message) || strings.HasPrefix(body, "PK") {
			t.Fatalf("expected %q without partial ZIP for %q %q", tc.message, tc.number, tc.name)
		}
	}
	checkStudentQRs(t, s, path+"&class="+url.QueryEscape("二班"), map[string]string{"a01小禾.png": "/admin/qr/token-1"})

	const group = "/admin/collaborative/qr-zip?campaign=1"
	students := collaborativeSeedRoster(t, s, 1, 2)
	if _, err := s.app.db.Exec(`UPDATE session_students SET class_name='二班',student_code='001',name='红联学生01' WHERE id=?`, students[1].ID); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.get(t, group, 400), "按班级") {
		t.Fatal("group roster duplicate should offer class filtering")
	}
	checkStudentQRs(t, s, group+"&class="+url.QueryEscape("二班"), map[string]string{"001红联学生01.png": "/admin/collaborative/qr/" + students[1].Token})
}
