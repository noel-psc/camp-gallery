package app

import (
	"database/sql"
	"net/http"
	"net/url"
	"testing"
	"time"

	"sweet-camp/internal/access"
	"sweet-camp/internal/database"
	"sweet-camp/internal/identity"
	"sweet-camp/internal/individual"
)

func staffRequest(r *http.Request, kind string, id int64, role string) *http.Request {
	return access.WithStaff(r, &access.Identity{ID: 1, Username: "teacher", Roles: map[access.Scope]string{{Kind: kind, ID: id}: role}})
}

func TestTeacherSessionLifecycle(t *testing.T) {
	s := newTestSite(t)
	password := identity.Token()
	hash, err := access.HashTeacherPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.app.db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO teachers(id,username,password_hash) VALUES(1,'River',?)", hash)
	login := func(p string, status int) {
		t.Helper()
		s.post(t, "/admin/login", url.Values{"username": {"river"}, "password": {p}}, status)
	}
	login(s.app.cfg.AdminPassword, 401)
	login(password, 303)
	s.get(t, "/admin/workbench", 200)
	exec("UPDATE teachers SET enabled=0,revision=revision+1")
	s.get(t, "/admin/workbench", 303)
	login(password, 401)
	exec("UPDATE teachers SET enabled=1")
	s.get(t, "/admin/workbench", 303)
	login(password, 303)
	s.post(t, "/admin/logout", nil, 303)
	s.get(t, "/admin/workbench", 303)
	login(password, 303)
	future := s.app.now().Add(13 * time.Hour)
	s.app.now = func() time.Time { return future }
	s.get(t, "/admin/workbench", 303)
}

func TestTeacherMigrationFromSix(t *testing.T) {
	cfg := testConfig(t.TempDir())
	db, _, err := openStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`DROP TABLE teacher_roles; DROP TABLE teachers; PRAGMA user_version=6;
 INSERT INTO students(class_name,name,token) VALUES('一','示例','printed')`)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, path, err := openStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if path == "" {
		t.Fatal("no rollback database")
	}
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	for conn, want := range map[*sql.DB]int{old: 6, db: database.Version} {
		var got int
		if err := conn.QueryRow("PRAGMA user_version").Scan(&got); err != nil || got != want {
			t.Fatalf("version %d: %v", got, err)
		}
		if student, err := individual.GetStudent(t.Context(), conn, "printed"); err != nil || student.Name != "示例" {
			t.Fatalf("printed link lost: %v", err)
		}
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, backup, err := openStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if backup != "" {
		t.Fatal("unnecessary repeat backup")
	}
}
