package database

import (
	"database/sql"
)

// An activity or campaign remains the owner of all existing student URLs and
// permissions. Titles are not identities, even when the school also matches.
const ProjectSchema = `CREATE TABLE IF NOT EXISTS projects(
 id INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT NOT NULL CHECK(kind IN ('individual','collaborative')),
 title TEXT NOT NULL, description TEXT NOT NULL DEFAULT '',task TEXT NOT NULL DEFAULT '', UNIQUE(id,kind));
 CREATE TABLE IF NOT EXISTS project_sessions(
 project_id INTEGER NOT NULL, session_no INTEGER NOT NULL CHECK(session_no>0),kind TEXT NOT NULL,activity_id INTEGER NOT NULL,
 school TEXT NOT NULL DEFAULT '',held_on TEXT NOT NULL DEFAULT '',capacity INTEGER NOT NULL DEFAULT 0 CHECK(capacity>=0),task TEXT NOT NULL DEFAULT '',
 PRIMARY KEY(kind,activity_id), UNIQUE(project_id,session_no), FOREIGN KEY(project_id,kind) REFERENCES projects(id,kind));
 ` + projectTriggers

const projectTriggers = `CREATE TRIGGER IF NOT EXISTS new_individual_project AFTER INSERT ON activities BEGIN
 INSERT INTO projects(kind,title) VALUES('individual',NEW.title);
 INSERT INTO project_sessions(project_id,session_no,kind,activity_id) VALUES(last_insert_rowid(),1,'individual',NEW.id); END;
 CREATE TRIGGER IF NOT EXISTS project_session_date AFTER UPDATE OF activity_date ON collaborative_sessions BEGIN
 UPDATE project_sessions SET held_on=NEW.activity_date WHERE kind='collaborative' AND activity_id=NEW.id; END;
 CREATE TRIGGER IF NOT EXISTS new_group_project AFTER INSERT ON collaborative_sessions BEGIN
 INSERT INTO projects(kind,title,description) VALUES('collaborative',NEW.title,NEW.intro);
 INSERT INTO project_sessions(project_id,session_no,kind,activity_id,held_on) VALUES(last_insert_rowid(),1,'collaborative',NEW.id,NEW.activity_date); END;`

// Project kind is a default. Only the pair (kind, activity_id) identifies the
// backing activity; IDs in the two activity tables can coincide.
func migrateSessionChoices(tx *sql.Tx, existing bool) error {
	var current bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('project_sessions') WHERE name='story_prompts')`).Scan(&current); err != nil || current {
		return err
	}
	_, err := tx.Exec(`DROP TRIGGER IF EXISTS new_individual_project;
 DROP TRIGGER IF EXISTS new_group_project;
 DROP TRIGGER IF EXISTS project_session_date;
 ALTER TABLE project_sessions RENAME TO old_project_sessions;
 CREATE TABLE project_sessions(
 project_id INTEGER NOT NULL REFERENCES projects(id),session_no INTEGER NOT NULL CHECK(session_no>0),
 kind TEXT NOT NULL CHECK(kind IN ('individual','collaborative')),activity_id INTEGER NOT NULL,
 school TEXT NOT NULL DEFAULT '',held_on TEXT NOT NULL DEFAULT '',capacity INTEGER NOT NULL DEFAULT 0 CHECK(capacity>=0),task TEXT NOT NULL DEFAULT '',
 story_prompts INTEGER NOT NULL DEFAULT 0 CHECK(story_prompts=0 OR (kind='individual' AND story_prompts=1)),
 PRIMARY KEY(kind,activity_id), UNIQUE(project_id,session_no));
 INSERT INTO project_sessions SELECT project_id,session_no,kind,activity_id,school,held_on,capacity,task,
   (? AND kind='individual' AND activity_id=1) FROM old_project_sessions;
 DROP TABLE old_project_sessions;`+projectTriggers, existing)
	return err
}

func migrateProjects(tx *sql.Tx) error {
	_, err := tx.Exec(ProjectSchema)
	if err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT kind,id,title,description,held_on FROM (
 SELECT 'individual' kind,id,title,'' description,'' held_on FROM activities UNION ALL
 SELECT 'collaborative',id,title,intro,activity_date FROM collaborative_sessions) x WHERE NOT EXISTS(SELECT 1 FROM project_sessions s WHERE s.kind=x.kind AND s.activity_id=x.id) ORDER BY kind,id`)
	if err != nil {
		return err
	}
	type oldSession struct {
		kind, title, description, date string
		id                             int64
	}
	var old []oldSession
	for rows.Next() {
		var s oldSession
		if err := rows.Scan(&s.kind, &s.id, &s.title, &s.description, &s.date); err != nil {
			rows.Close()
			return err
		}
		old = append(old, s)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	for _, s := range old {
		res, err := tx.Exec(`INSERT INTO projects(kind,title,description) VALUES(?,?,?)`, s.kind, s.title, s.description)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if _, err = tx.Exec(`INSERT INTO project_sessions(project_id,session_no,kind,activity_id,held_on) VALUES(?,1,?,?,?)`, id, s.kind, s.id, s.date); err != nil {
			return err
		}
	}
	return migrateProjectMaterials(tx)
}

func migrateProjectMaterials(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS project_materials (
 id INTEGER PRIMARY KEY AUTOINCREMENT, project_id INTEGER NOT NULL REFERENCES projects(id),
 category TEXT NOT NULL CHECK(category IN ('teaching','map')),
 filename TEXT NOT NULL UNIQUE, original_name TEXT NOT NULL, size_bytes INTEGER NOT NULL CHECK(size_bytes>0),
 created_at INTEGER NOT NULL DEFAULT (unixepoch()));
 CREATE INDEX IF NOT EXISTS materials_by_project ON project_materials(project_id,id);`)
	return err
}

func MigrateProjectDefaults(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS course_defaults (
 project_id INTEGER PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
 groups_count INTEGER NOT NULL CHECK(groups_count BETWEEN 1 AND 30),
 stations_count INTEGER NOT NULL CHECK(stations_count>groups_count AND stations_count<=50),
 map_enabled INTEGER NOT NULL, historical INTEGER NOT NULL);
 INSERT OR IGNORE INTO course_defaults(project_id,groups_count,stations_count,map_enabled,historical)
 SELECT s.project_id,(SELECT count(*) FROM session_groups WHERE campaign_id=c.id),
 (SELECT count(*) FROM session_stations WHERE campaign_id=c.id), c.map_enabled,c.historical
 FROM project_sessions s JOIN collaborative_sessions c ON c.id=s.activity_id
 WHERE s.kind='collaborative' AND s.session_no=1;`)
	return err
}

// Only the project defaults need a new count constraint. Existing sessions
// already record the actual finale on the station, independent of its order.
func MigrateFlexibleCourses(tx *sql.Tx) error {
	if err := EnsureColumn(tx, "collaborative_sessions", "groups_only", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	var upgraded bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('course_defaults') WHERE name='groups_only')`).Scan(&upgraded); err != nil || upgraded {
		return err
	}
	_, err := tx.Exec(`CREATE TABLE flexible_course_defaults (
 project_id INTEGER PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
 groups_count INTEGER NOT NULL CHECK(groups_count BETWEEN 1 AND 30),
 stations_count INTEGER NOT NULL CHECK(stations_count BETWEEN groups_count+(1-no_finale) AND 50),
 map_enabled INTEGER NOT NULL, historical INTEGER NOT NULL,
 groups_only INTEGER NOT NULL DEFAULT 0, no_finale INTEGER NOT NULL DEFAULT 0,
 CHECK(NOT groups_only OR (NOT historical AND NOT map_enabled AND stations_count=groups_count+(1-no_finale))));
 INSERT INTO flexible_course_defaults(project_id,groups_count,stations_count,map_enabled,historical)
 SELECT project_id,groups_count,stations_count,map_enabled,historical FROM course_defaults;
 DROP TABLE course_defaults;
 ALTER TABLE flexible_course_defaults RENAME TO course_defaults;`)
	return err
}
