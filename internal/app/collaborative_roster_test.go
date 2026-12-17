package app

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/url"
	"strings"
	"testing"
	"time"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/identity"
)

func TestCollaborativeRosterSource(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	s.seed(t, 1)
	if _, err := s.app.db.Exec(`UPDATE activities SET archived=1;
		INSERT INTO activities(title,deadline,created_at) SELECT title,deadline,created_at FROM activities WHERE id=1;
		INSERT INTO activities(title,deadline,created_at) SELECT title,deadline,created_at FROM activities WHERE id=1;
		INSERT INTO students(activity_id,class_name,name,student_number,token) VALUES(2,'二班','另期学生','002','another')`); err != nil {
		t.Fatal(err)
	}
	const path = "/admin/collaborative/students?campaign=1"
	prefill := func(id string, status int) string {
		return s.post(t, path, url.Values{"action": {"prefill"}, "source_activity": {id}}, status)
	}
	body := prefill("1", 200)
	if !strings.Contains(body, "一班\t000\t学生0\t") || strings.Contains(body, "另期学生") || strings.Contains(body, "token-0") {
		t.Fatal("expected only the archived roster, with leading zeros and no personal code")
	}
	if !strings.Contains(prefill("2", 200), "另期学生") || !strings.Contains(prefill("3", 400), "暂无学生") {
		t.Fatal("source selection did not distinguish same-title activities")
	}
	prefill("", 400)
	prefill("999", 400)
	if strings.Contains(s.get(t, path, 200), "学生0") {
		t.Fatal("cancelled draft persisted")
	}
	if _, err := s.app.db.Exec("UPDATE collaborative_sessions SET archived=1"); err != nil {
		t.Fatal(err)
	}
	prefill("1", 403)
}

func TestCollaborativeRosterRejectsStaleStudentEdits(t *testing.T) {
	admin := newTestSite(t)
	admin.login(t)
	child := collaborativeSeedRoster(t, admin, 1, 1)[0]
	other := teamBrowser(t, admin)
	other.login(t)
	const path = "/admin/collaborative/students?campaign=1"
	row := getCollaborativeRoster(t, other, path+"&group=1").Students[0]
	form := url.Values{
		"action": {"update_student"}, "student_id": {fmt.Sprint(row.ID)}, "name": {row.Name}, "group_no": {"2"},
		"original_name": {row.Name}, "original_group_no": {fmt.Sprint(row.Group)},
	}
	admin.post(t, path, form, 303)
	form.Set("name", "旧名单上的新姓名")
	form.Set("group_no", "1")
	if body := other.post(t, path, form, 409); !strings.Contains(body, "未保存") {
		t.Fatal("the stale group edit must explain that nothing was saved")
	}
	form.Set("original_group_no", "2")
	form.Set("group_no", "2")
	form.Set("name", "新姓名")
	admin.post(t, path, form, 303)
	form.Set("name", "覆盖新姓名")
	other.post(t, path, form, 409)
	form.Del("original_name")
	form.Del("original_group_no")
	other.post(t, path, form, 409)
	current, err := collaborative.GetStudentByID(t.Context(), admin.app.db, 1, child.ID)
	if err != nil || current.Name != "新姓名" || current.GroupNo != 2 || current.Token != child.Token {
		t.Fatal("an obsolete form changed the new name, group or personal code", err)
	}
}

func TestCollaborativeScenario02RosterImportTokensAndQR(t *testing.T) {
	s := newStudentSubmissionSite(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)

	badCSV := "班级,学号,姓名,小组\n四年级1班,001,张三,10\n四年级1班,,李四,2\n"
	prev, err := collaborative.PreviewRoster(context.Background(), s.app.db, camp.ID, badCSV)
	if err != nil {
		t.Fatal(err)
	}
	if prev.ErrorCount != 2 {
		t.Fatalf("expected 2 errors (group 10 & empty code), got %d", prev.ErrorCount)
	}
	if _, _, _, err := collaborative.CommitRoster(context.Background(), s.app.db, camp.ID, badCSV, false); err == nil {
		t.Fatal("invalid roster must be rejected")
	}

	// Import 81 students preserving leading zeros
	students := collaborativeSeedRoster(t, s, camp.ID, 81)
	if students[0].StudentCode != "001" {
		t.Fatalf("leading zero stripped: %q", students[0].StudentCode)
	}
	origToken := students[0].Token

	// Re-import with name/group change triggers conflict; requires explicit confirm, keeps token
	conflictCSV := "四年级1班,001,红联学生01改名,2"
	prev, err = collaborative.PreviewRoster(context.Background(), s.app.db, camp.ID, conflictCSV)
	if err != nil || prev.ConflictCount != 1 {
		t.Fatalf("expected 1 conflict, got %+v %v", prev, err)
	}
	if _, _, _, err := collaborative.CommitRoster(context.Background(), s.app.db, camp.ID, conflictCSV, false); err == nil {
		t.Fatal("conflict must not silently overwrite")
	}
	_, updated, _, err := collaborative.CommitRoster(context.Background(), s.app.db, camp.ID, conflictCSV, true)
	if err != nil || updated != 1 {
		t.Fatalf("confirmed update failed: %d %v", updated, err)
	}
	reloaded, err := collaborative.GetStudentByID(context.Background(), s.app.db, camp.ID, students[0].ID)
	if err != nil || reloaded.Token != origToken || reloaded.Name != "红联学生01改名" || reloaded.GroupNo != 2 {
		t.Fatalf("student update broke token or fields: %+v %v", reloaded, err)
	}

	// Upload one work, then reset token -> old token 404, new token preserves work
	_, _, raw := collaborativeUploadMultipart(t, s.client, s.server.URL+"/m/"+origToken+"/upload", map[string]string{
		"csrf": s.csrf, "request_id": identity.Token(), "title": "重设前作品",
	}, "files", "a.png", tinyPNG)
	_ = raw
	s.post(t, fmt.Sprintf("/admin/collaborative/students?campaign=%d", camp.ID), url.Values{
		"action":     {"reset_token"},
		"student_id": {fmt.Sprintf("%d", reloaded.ID)},
	}, 303)
	s.get(t, "/m/"+origToken, 404)
	afterReset, err := collaborative.GetStudentByID(context.Background(), s.app.db, camp.ID, reloaded.ID)
	if err != nil || afterReset.Token == origToken {
		t.Fatal("token was not rotated")
	}
	newSpace := s.get(t, "/m/"+afterReset.Token, 200)
	if !strings.Contains(newSpace, "重设前作品") {
		t.Fatal("work lost after token reset")
	}

	// QR ZIP download check
	qrClient := *s.client
	qrClient.Timeout = 45 * time.Second
	qrResp, err := qrClient.Get(fmt.Sprintf("%s/admin/collaborative/qr-zip?campaign=%d", s.server.URL, camp.ID))
	if err != nil {
		t.Fatal(err)
	}
	zipBytes, readErr := io.ReadAll(qrResp.Body)
	qrResp.Body.Close()
	if readErr != nil {
		t.Fatalf("read qr-zip body: %v", readErr)
	}
	if qrResp.StatusCode != 200 {
		t.Fatalf("qr-zip = %d", qrResp.StatusCode)
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatal(err)
	}
	if len(zr.File) != len(students) {
		t.Fatalf("expected %d student codes, got %d", len(students), len(zr.File))
	}
	for _, f := range zr.File {
		if f.Name == "001红联学生01改名.png" {
			return
		}
	}
	t.Fatal("missing updated student code")
}
