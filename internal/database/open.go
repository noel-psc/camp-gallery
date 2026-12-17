package database

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"

	"sweet-camp/internal/config"
	"sweet-camp/internal/session"
)

const Version = 17

const teacherRolesSchema = `CREATE TABLE IF NOT EXISTS teacher_roles (
 teacher_id INTEGER NOT NULL REFERENCES teachers(id), kind TEXT NOT NULL CHECK(kind IN ('collaborative','individual')),
 activity_id INTEGER NOT NULL, role TEXT NOT NULL CHECK(role IN ('assistant','owner')),
 PRIMARY KEY(teacher_id,kind,activity_id));
CREATE UNIQUE INDEX IF NOT EXISTS single_teacher_owner ON teacher_roles(kind,activity_id) WHERE role='owner';`
const exportObjectsSchema = `CREATE TABLE IF NOT EXISTS export_objects (
 job_id INTEGER PRIMARY KEY REFERENCES jobs(id), filename TEXT NOT NULL UNIQUE, size_bytes INTEGER);`

func Open(c config.Config) (*sql.DB, string, error) {
	if err := os.MkdirAll(filepath.Join(c.DataDir, "uploads", ".staging"), 0700); err != nil {
		return nil, "", err
	}
	if err := os.MkdirAll(filepath.Join(c.DataDir, "uploads", "collaborative", ".staging"), 0700); err != nil {
		return nil, "", err
	}
	abs, err := filepath.Abs(filepath.Join(c.DataDir, "camp.sqlite3"))
	if err != nil {
		return nil, "", err
	}
	u := url.URL{Scheme: "file", Path: abs}
	q := u.Query()
	q.Add("_pragma", "busy_timeout(10000)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "temp_store(MEMORY)")
	q.Add("_pragma", "synchronous(FULL)")
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, "", err
	}
	// Short database operations are serialized; network and disk uploads never hold a connection.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	success := false
	defer func() {
		if !success {
			db.Close()
		}
	}()
	fail := func(err error) (*sql.DB, string, error) { return nil, "", err }
	if _, err := db.Exec("PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL; PRAGMA temp_store=MEMORY;"); err != nil {
		return fail(err)
	}
	var legacy, migrated int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name='students'").Scan(&legacy); err != nil {
		return fail(err)
	}
	if err := db.QueryRow("PRAGMA user_version").Scan(&migrated); err != nil {
		return fail(err)
	}
	backup := ""
	if legacy > 0 && migrated < Version {
		folder := filepath.Join(c.DataDir, "backups")
		if err := os.MkdirAll(folder, 0700); err != nil {
			return fail(err)
		}
		backup = filepath.Join(folder, "camp-before-go-"+time.Now().UTC().Format("20060102T150405.000000000")+".sqlite3")
		if _, err := db.Exec("VACUUM INTO ?", backup); err != nil {
			return fail(fmt.Errorf("迁移前数据库备份失败: %w", err))
		}
	}
	tx, err := db.Begin()
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback()
	if migrated > Version {
		return fail(fmt.Errorf("数据版本 %d 高于本程序支持的版本 %d", migrated, Version))
	}
	if migrated < 12 {
		if err := migrateLegacyScopes(tx, migrated); err != nil {
			return fail(fmt.Errorf("迁移活动类型: %w", err))
		}
	}
	if migrated < 2 {
		schema := `CREATE TABLE IF NOT EXISTS activities (id INTEGER PRIMARY KEY, title TEXT NOT NULL, deadline TEXT NOT NULL, archived INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS students (id INTEGER PRIMARY KEY, class_name TEXT NOT NULL, name TEXT NOT NULL, token TEXT UNIQUE NOT NULL, student_number TEXT NOT NULL DEFAULT '', activity_id INTEGER NOT NULL DEFAULT 1 REFERENCES activities(id));
CREATE TABLE IF NOT EXISTS works (id INTEGER PRIMARY KEY, student_id INTEGER NOT NULL REFERENCES students(id), filename TEXT NOT NULL, original_name TEXT NOT NULL, title TEXT NOT NULL, created_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS upload_batches (student_id INTEGER NOT NULL REFERENCES students(id), request_id TEXT NOT NULL, fingerprint TEXT NOT NULL, created_at TEXT NOT NULL, PRIMARY KEY(student_id,request_id));`
		if _, err := tx.Exec(schema); err != nil {
			return fail(err)
		}
		if _, err := tx.Exec("INSERT OR IGNORE INTO activities (id,title,deadline,created_at) VALUES (1,?,?,?)", c.ActivityTitle, c.DefaultDeadline, time.Now().In(session.Shanghai).Format(time.RFC3339)); err != nil {
			return fail(err)
		}
		columns, err := tx.Query("PRAGMA table_info(students)")
		if err != nil {
			return fail(err)
		}
		found := map[string]bool{}
		for columns.Next() {
			var cid, notnull, pk int
			var name, typ string
			var def sql.NullString
			if err := columns.Scan(&cid, &name, &typ, &notnull, &def, &pk); err != nil {
				columns.Close()
				return fail(err)
			}
			found[name] = true
		}
		if err := columns.Err(); err != nil {
			columns.Close()
			return fail(err)
		}
		columns.Close()
		for _, column := range []struct{ name, definition string }{{"student_number", "TEXT NOT NULL DEFAULT ''"}, {"activity_id", "INTEGER NOT NULL DEFAULT 1"}} {
			if !found[column.name] {
				if _, err := tx.Exec("ALTER TABLE students ADD COLUMN " + column.name + " " + column.definition); err != nil {
					return fail(err)
				}
			}
		}
		if _, err := tx.Exec(`CREATE INDEX IF NOT EXISTS works_student_idx ON works(student_id,id DESC);
CREATE INDEX IF NOT EXISTS students_activity_idx ON students(activity_id,class_name,id);
CREATE UNIQUE INDEX IF NOT EXISTS students_number_idx ON students(activity_id,class_name,student_number) WHERE student_number<>'';`); err != nil {
			return fail(fmt.Errorf("数据库迁移失败，请核对旧名单是否有重复学号: %w", err))
		}
	}
	if migrated < 3 {
		if err := migrateCollaborative(tx, c); err != nil {
			return fail(err)
		}
	}
	if migrated < 4 {
		// Keep the high-water mark independent of deleted rows. Reserve the
		// legacy range too: a deleted ID can still exist in an open form.
		if _, err := tx.Exec(`CREATE TABLE group_asset_sequence (singleton INTEGER PRIMARY KEY CHECK(singleton=1), last_id INTEGER NOT NULL);
INSERT INTO group_asset_sequence SELECT 1, MAX(1000000000,
 COALESCE((SELECT MAX(id) FROM group_assets),0),
 COALESCE((SELECT MAX(draft_cover_asset_id) FROM session_showcases),0),
 COALESCE((SELECT MAX(json_extract(j.value,'$.asset_id')) FROM session_showcases s, json_each(s.draft_items_json) j),0));
PRAGMA user_version=4;`); err != nil {
			return fail(err)
		}
	}
	if migrated < 6 {
		if err := migrateCollaborativeHistory(tx); err != nil {
			return fail(err)
		}
		if _, err := tx.Exec("PRAGMA user_version=6"); err != nil {
			return fail(err)
		}
	}
	if migrated < 7 {
		if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS teachers (
 id INTEGER PRIMARY KEY, username TEXT NOT NULL UNIQUE COLLATE NOCASE,
 password_hash TEXT NOT NULL, enabled INTEGER NOT NULL DEFAULT 1, revision INTEGER NOT NULL DEFAULT 1);
` + teacherRolesSchema + `PRAGMA user_version=7;`); err != nil {
			return fail(err)
		}
	}
	if migrated < 8 {
		if err := migrateJobs(tx); err != nil {
			return fail(err)
		}
		if err := migratePreviews(tx); err != nil {
			return fail(err)
		}
		if _, err := tx.Exec("PRAGMA user_version=8"); err != nil {
			return fail(err)
		}
	}
	if migrated < 9 {
		if _, err := tx.Exec(exportObjectsSchema + `PRAGMA user_version=9;`); err != nil {
			return fail(err)
		}
	}
	if migrated < 10 {
		if _, err := tx.Exec(`UPDATE activities SET title='一纸千年' WHERE title='心纹研学营';
PRAGMA user_version=10;`); err != nil {
			return fail(err)
		}
	}
	if migrated < 11 {
		if err := migrateProjects(tx); err != nil {
			return fail(err)
		}
		if _, err := tx.Exec("PRAGMA user_version=11"); err != nil {
			return fail(err)
		}
	}
	if migrated < 12 {
		for _, step := range []func(*sql.Tx) error{MigrateCourses, MigrateProjectDefaults} {
			if err := step(tx); err != nil {
				return fail(err)
			}
		}
		if _, err := tx.Exec(`PRAGMA user_version=12`); err != nil {
			return fail(err)
		}
	}
	if migrated < 13 {
		if _, err := tx.Exec(`DROP TRIGGER IF EXISTS new_session_page; DROP TABLE IF EXISTS session_pages; PRAGMA user_version=13;`); err != nil {
			return fail(err)
		}
	}
	if migrated < 14 {
		if err := migrateSessionChoices(tx, legacy > 0); err != nil {
			return fail(err)
		}
		if err := MigrateFlexibleCourses(tx); err != nil {
			return fail(err)
		}
		if _, err := tx.Exec(`PRAGMA user_version=14`); err != nil {
			return fail(err)
		}
	}
	if migrated < 15 {
		if err := EnsureColumn(tx, "teachers", "display_name", "TEXT NOT NULL DEFAULT ''"); err != nil {
			return fail(err)
		}
		if _, err := tx.Exec(`PRAGMA user_version=15`); err != nil {
			return fail(err)
		}
	}
	if migrated < 16 {
		if legacy > 0 {
			if err := migrateMarchCourse(tx); err != nil {
				return fail(fmt.Errorf("升级长征课程: %w", err))
			}
		}
		if _, err := tx.Exec(`PRAGMA user_version=16`); err != nil {
			return fail(err)
		}
	}
	if migrated < 17 {
		if err := migrateStationSubmissions(tx); err != nil {
			return fail(fmt.Errorf("更新分站提交说明: %w", err))
		}
	}
	if err := tx.Commit(); err != nil {
		return fail(err)
	}
	success = true
	return db, backup, nil
}
