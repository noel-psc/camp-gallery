package app

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sweet-camp/internal/cli"
	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/identity"
)

func TestHistoricalStudentLinks(t *testing.T) {
	s := newTestSite(t)
	camp := seedFlexibleCourse(t, s, collaborative.Course{Historical: true}, 0)
	students := collaborativeSeedRoster(t, s, camp.ID, 3)
	owner, removed := students[0], students[1]
	stationID := inboxStationID(t, s, owner)
	// These originals predate station submissions. A removed original is not
	// grounds to reveal the owner's name, even if a public copy still exists.
	_, err := s.app.db.Exec(`INSERT INTO group_assets(id,campaign_id,station_id,group_id,student_id,scope,source,kind,title,body,filename,original_name,deleted_by_student,created_at) VALUES
		(41,?,?,?,?,'student','student','note','行军日记','原来的感想','','',0,'2026-01-01'),
		(42,?,?,?,?,'student','teacher_for_student','image','旧照片','','old.png','照片.png',0,'2026-01-01'),
		(43,?,?,?,?,'student','student','note','已移除的日记','已移除的感想','','',1,'2026-01-01')`,
		camp.ID, stationID, owner.GroupID, owner.ID,
		camp.ID, stationID, owner.GroupID, owner.ID,
		camp.ID, inboxStationID(t, s, removed), removed.GroupID, removed.ID)
	if err != nil {
		t.Fatal(err)
	}
	prefix := testWorkPrefix(t, s.app, "collaborative", camp.ID)
	if err := s.app.files.MkdirAll(prefix.key(workFile{}), 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.app.files.WriteFile(prefix.key(workFile{name: "old.png"}), tinyPNG, 0600); err != nil {
		t.Fatal(err)
	}

	share := "/c/" + camp.ShareToken
	for _, st := range students[1:] {
		resp, err := s.client.Get(s.server.URL + "/m/" + st.Token + "?notice=old")
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != share || resp.Header.Get("Referrer-Policy") != "no-referrer" ||
			strings.Contains(string(body), st.Name) || strings.Contains(string(body), st.Token) || strings.Contains(string(body), "<form") {
			t.Fatalf("empty personal link did not redirect privately to its own class: %d, %v", resp.StatusCode, err)
		}
		s.get(t, "/m/"+st.Token+"/media/42", 404)
	}
	space := "/m/" + owner.Token
	s.post(t, space+"/upload", url.Values{"body": {"新作品"}, "request_id": {identity.Token()}}, 403)
	for _, action := range []string{"save", "delete"} {
		s.post(t, space+"/assets/41", url.Values{"action": {action}, "asset_version": {"note"}, "title": {"新标题"}, "body": {"新正文"}}, 403)
	}
	c := chunkClient{testSite: s, path: space + "/upload", id: identity.Token()}
	c.post(t, "status", 0, chunkList(tinyPNG, chunkFile{"新图.png", int64(len(tinyPNG))}), 403)
	for _, op := range []string{"part", "finish", "sign", "confirm"} {
		c.post(t, op, 0, tinyPNG, 403)
	}
	page := s.get(t, space, 200)
	for _, want := range []string{"原来的感想", space + "/media/42", `href="` + share + `"`} {
		if !strings.Contains(page, want) {
			t.Errorf("legacy work page missing %q", want)
		}
	}
	for _, hidden := range []string{"<form", "修改或移除", "个人码", "提交截止", "已移除的感想", "新作品"} {
		if strings.Contains(page, hidden) {
			t.Errorf("legacy work page contains %q", hidden)
		}
	}
	if s.get(t, space+"/media/42?download=1", 200) != string(tinyPNG) {
		t.Fatal("legacy photo unavailable to its owner")
	}

	s.login(t)
	data := s.get(t, fmt.Sprintf("/admin/collaborative/export?campaign=%d", camp.ID), 200)
	files := exportContents(t, strings.NewReader(data), int64(len(data)))
	assets := collaborativeExportManifest(t, files, "素材与成果关联清单.csv")
	originals := map[string]string{}
	for _, asset := range assets {
		originals[asset["标题"]] = files[asset["导出路径"]]
	}
	if len(assets) != 2 || originals["旧照片"] != string(tinyPNG) || originals["行军日记"] != "行军日记\n\n原来的感想" {
		t.Fatalf("teacher export lost legacy work or included a removed original: %v", assets)
	}
	for name, content := range files {
		if strings.Contains(content, owner.Token) || strings.Contains(content, "已移除的感想") {
			t.Errorf("private link or removed work in %s", name)
		}
	}
}

func TestHistoricalPersonalQRForbidden(t *testing.T) {
	s := newTestSite(t)
	camp := seedFlexibleCourse(t, s, collaborative.Course{Historical: true}, 0)
	student := collaborativeSeedRoster(t, s, camp.ID, 1)[0]
	s.login(t)
	query := fmt.Sprintf("?campaign=%d", camp.ID)
	s.get(t, "/admin/collaborative/qr/"+student.Token, 403)
	s.get(t, "/admin/collaborative/qr-zip"+query, 403)
	s.get(t, "/admin/collaborative/qr-zip"+query+"&student="+fmt.Sprint(student.ID), 403)
	share := s.get(t, "/admin/collaborative/qr/share"+query, 200)
	if !strings.HasPrefix(share, "\x89PNG") || share != s.get(t, "/c/"+camp.ShareToken+"/book/share.png", 200) {
		t.Fatal("teacher and public class codes differ")
	}

	var period string
	if err := s.app.db.QueryRow(`SELECT project_id||':'||session_no FROM project_sessions WHERE kind='collaborative' AND activity_id=?`, camp.ID).Scan(&period); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "qr.zip")
	args := []string{"qr", "export", "--session", period, "--site", s.server.URL, "--user", "admin", "--out", dest}
	err := cli.Run(t.Context(), args, strings.NewReader(""), io.Discard, func(context.Context, string, string) (string, error) {
		return s.app.cfg.AdminPassword, nil
	})
	if err == nil || !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "个人码") {
		t.Fatalf("CLI did not report the personal code restriction: %v", err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("blocked CLI export left a file: %v", err)
	}
}
