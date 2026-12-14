package app

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sweet-camp/internal/individual"
)

func TestFrontendSelectionByProjectAndPeriod(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	s.seed(t, 1)
	project := func(kind string) int64 {
		t.Helper()
		var id int64
		if err := s.app.db.QueryRow(`SELECT project_id FROM project_sessions WHERE kind=? AND activity_id=1`, kind).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	solo, group := project("individual"), project("collaborative")
	path := fmt.Sprintf("/admin/projects/%d", solo)
	s.get(t, path+"/sessions/1/page", 404)
	if !strings.Contains(s.get(t, "/s/token-0", 200), "upload-form") {
		t.Fatal("original student space missing")
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "templates"), 0700); err != nil {
		t.Fatal(err)
	}
	for file, content := range map[string]string{"paper.html": "<main>纸艺实践：{{.Activity.Title}} / {{.Student.Name}}</main>", "show.html": "<main>小组展览：{{.Campaign.Title}}</main>"} {
		if err := os.WriteFile(filepath.Join(root, "templates", file), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.app.loadFrontends(os.DirFS(root), nil, map[frontendKey]string{{solo, 2, "space"}: "paper.html", {solo, 3, "space"}: "paper.html", {group, 1, "collaborative_route"}: "show.html"}); err != nil {
		t.Fatal(err)
	}
	for n := 2; n <= 3; n++ {
		title := fmt.Sprintf("春游%d", n)
		s.post(t, path, url.Values{"action": {"session"}, "title": {title}, "number": {fmt.Sprint(n)}, "school": {"同一学校"}, "held_on": {"2027-03-01"}, "capacity": {"32"}, "deadline": {"2099-12-31T12:00"}, "roster_period": {"1"}}, 303)
		var token string
		if err := s.app.db.QueryRow(`SELECT token FROM students st JOIN project_sessions s ON st.activity_id=s.activity_id WHERE s.project_id=? AND s.session_no=?`, solo, n).Scan(&token); err != nil {
			t.Fatal(err)
		}
		if token == "token-0" || s.get(t, "/s/"+token, 200) != "<main>纸艺实践："+title+" / 学生0</main>" {
			t.Fatal("wrong site or student")
		}
	}
	if !strings.Contains(s.get(t, "/s/token-0?frontend=paper", 200), "upload-form") {
		t.Fatal("first period changed")
	}
	camp := collaborativeDefaultCampaign(t, s.app)
	share := "/c/" + camp.ShareToken
	if !strings.HasPrefix(s.get(t, share, 200), "<main>小组展览：") || !strings.Contains(s.get(t, share+"/works", 200), "</html>") {
		t.Fatal("public override leaked between routes")
	}
	s.get(t, "/s/unknown-token", 404)
}

func TestFrontendUpgradeFromTwelve(t *testing.T) {
	cfg := testConfig(t.TempDir())
	db, _, err := openStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE session_pages(title TEXT); INSERT INTO session_pages VALUES('旧网页'); CREATE TRIGGER new_session_page AFTER INSERT ON project_sessions BEGIN INSERT INTO session_pages VALUES(''); END; INSERT INTO students(activity_id,class_name,name,token) VALUES(1,'甲','乙','original'); PRAGMA user_version=12;`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	db, backup, err := openStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_schema WHERE name IN ('session_pages','new_session_page')`).Scan(&count); err != nil || count != 0 {
		t.Fatal("obsolete schema retained", err)
	}
	if student, err := individual.GetStudent(t.Context(), db, "original"); err != nil || student.ActivityID != 1 {
		t.Fatal("old QR no longer works", err)
	}
	old, err := sql.Open("sqlite", backup)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	var title string
	if err := old.QueryRow(`SELECT title FROM session_pages`).Scan(&title); err != nil || title != "旧网页" {
		t.Fatal("backup failed", err)
	}
}
