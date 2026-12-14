package app

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sweet-camp/internal/cli"
	"sweet-camp/internal/identity"
	"sweet-camp/internal/project"
)

func TestCLIManageTwoSessions(t *testing.T) {
	s := newTestSite(t)
	user, credential := "admin", s.app.cfg.AdminPassword
	run := func(wantErr bool, input string, args ...string) string {
		t.Helper()
		var buf bytes.Buffer
		args = append(args, "--site", s.server.URL+"/", "--user", user)
		err := cli.Run(t.Context(), args, strings.NewReader(input), &buf, func(_ context.Context, site, account string) (string, error) {
			if site != s.server.URL || account != user {
				t.Fatal("wrong keyring entry", site, account)
			}
			return credential, nil
		})
		if (err != nil) != wantErr {
			t.Fatalf("%v: %v, %s", args, err, buf.String())
		}
		return buf.String()
	}
	var count int
	checkCount := func(query string, want int) {
		t.Helper()
		if err := s.app.db.QueryRow(query).Scan(&count); err != nil || count != want {
			t.Fatalf("%s: %d want %d (%v)", query, count, want, err)
		}
	}
	run(false, "", "project", "create", "--title", "纸艺课堂")
	checkCount(`SELECT count(*) FROM projects WHERE title='纸艺课堂'`, 0)
	run(false, "", "project", "create", "--title", "纸艺课堂", "--apply")
	var id int64
	if err := s.app.db.QueryRow(`SELECT id FROM projects WHERE title='纸艺课堂'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	first, second := fmt.Sprintf("%d:1", id), fmt.Sprintf("%d:2", id)
	open := []string{"session", "create", "--school", "示例小学", "--date", "2027-01-10", "--deadline", "2027-01-10T18:00", "--apply", "--session"}
	run(false, "", append(open, first)...)
	run(true, "", append(open, first)...)
	run(false, "", append(open, second, "--kind", "collaborative", "--groups", "2")...)
	list := run(false, "", "project", "list")
	if !strings.Contains(list, first+"\tindividual") || !strings.Contains(list, second+"\tcollaborative") {
		t.Fatal(list)
	}
	p, err := project.List(t.Context(), s.app.db, id)
	if err != nil || len(p.Current.Sessions) != 2 {
		t.Fatal(err)
	}
	students := []string{"students", "import", "--session", first, "--class", "二班"}
	text := "\ufeff学号\t姓名\r\n001\t小禾\r\n002\t小星\r\n"
	if preview := run(false, text, students...); !strings.Contains(preview, "新增 2 人") {
		t.Fatal(preview)
	}
	checkCount(`SELECT count(*) FROM students`, 0)
	run(true, "001\t小禾\n002\t\n", append(students, "--apply")...)
	checkCount(`SELECT count(*) FROM students`, 0)
	run(false, text, append(students, "--apply")...)
	run(false, text, append(students, "--apply")...)
	checkCount(`SELECT count(*) FROM students WHERE class_name='二班' AND student_number IN ('001','002')`, 2)
	group := []string{"students", "import", "--session", second, "--apply"}
	run(false, "\r\n班级\t学号\t姓名\t组号\r\n一班\t003\t小雨\t第2组", group...)
	run(true, "一班\t003\t小梅\t1\n一班\t004\t小云\t1", group...)
	checkCount(`SELECT count(*) FROM session_students`, 1)
	checkCount(`SELECT count(*) FROM session_students WHERE name='小雨'`, 1)
	dir := t.TempDir()
	for _, tc := range []struct{ session, command, entry string }{{first, "qr", "001小禾.png"}, {second, "qr", "003小雨.png"}, {first, "works", "作品清单.csv"}, {second, "works", "学生名单.csv"}} {
		dest := filepath.Join(dir, tc.entry+".zip")
		args := []string{tc.command, "export", "--session", tc.session, "--out", dest}
		run(false, "", args...)
		run(true, "", args...)
		f, err := zip.OpenReader(dest)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Open(tc.entry); err != nil {
			t.Fatal(err)
		}
		f.Close()
		if info, err := os.Stat(dest); err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatal("export should be private")
		}
	}
	run(false, "", "session", "archive", "--session", second, "--apply")
	run(true, "一班\t004\t小云\t1", group...)
	run(false, "", "session", "restore", "--session", second, "--apply")
	run(false, "一班\t004\t小云\t1", group...)
	s.login(t)
	secret := identity.Token()
	s.post(t, "/admin/team", url.Values{"action": {"create"}, "username": {"river"}, "password": {secret}}, 303)
	run(false, "", "teachers", "assign", "--session", first, "--teacher", "river", "--role", "assistant", "--apply")
	user, credential = "river", secret
	list = run(false, "", "project", "list")
	if strings.Contains(list, second+"\t") || !strings.Contains(list, first+"\t") {
		t.Fatal("assistant sees wrong sessions", list)
	}
	run(true, text, append(students, "--apply")...)
	run(true, "", "qr", "export", "--session", first, "--out", filepath.Join(dir, "blocked.zip"))
	run(true, "", "session", "archive", "--session", second, "--apply")
	checkCount(`SELECT count(*) FROM audit_events WHERE action='导入名单'`, 4)
}
