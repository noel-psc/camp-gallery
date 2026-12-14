package database

import (
	"database/sql"
)

func migrateJobs(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS jobs (
 id INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT NOT NULL CHECK(kind IN ('preview','export')),
 scope TEXT NOT NULL CHECK(scope IN ('individual','collaborative')), activity_id INTEGER NOT NULL,
 resource_id INTEGER NOT NULL DEFAULT 0, teacher_id INTEGER NOT NULL DEFAULT 0,
 state TEXT NOT NULL DEFAULT 'queued' CHECK(state IN ('queued','running','done','failed')),
 attempts INTEGER NOT NULL DEFAULT 0, last_error TEXT NOT NULL DEFAULT '',
 created_at INTEGER NOT NULL DEFAULT (unixepoch()),updated_at INTEGER NOT NULL DEFAULT (unixepoch()),available_at INTEGER NOT NULL DEFAULT (unixepoch()));
 CREATE INDEX IF NOT EXISTS jobs_ready ON jobs(kind,available_at,id) WHERE state='queued';
 CREATE INDEX IF NOT EXISTS jobs_creator ON jobs(teacher_id,kind,id);
 CREATE INDEX IF NOT EXISTS jobs_image ON jobs(scope,activity_id,resource_id) WHERE kind='preview';
 CREATE TABLE IF NOT EXISTS audit_events (
 id INTEGER PRIMARY KEY, created_at INTEGER NOT NULL DEFAULT (unixepoch()), teacher_id INTEGER NOT NULL,
 scope TEXT NOT NULL,activity_id INTEGER NOT NULL, action TEXT NOT NULL,resource_id INTEGER NOT NULL);
 CREATE INDEX IF NOT EXISTS audit_period ON audit_events(scope,activity_id,id);`)
	return err
}
