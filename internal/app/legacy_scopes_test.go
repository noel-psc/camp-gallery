package app

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLegacyActivityLinks(t *testing.T) {
	s := newTestSite(t)
	for old, want := range map[string]string{
		"/honglian": "/collaborative", "/hl-tiles/route-v1/1/0/0.webp": "/collaborative-tiles/route-v1/1/0/0.webp", "/admin/hl/students?campaign=1&class=%E4%B8%80": "/admin/collaborative/students?campaign=1&class=%E4%B8%80", "/static/hl.css?v=123": "/static/collaborative.css?v=123", "/static/vendor/hl-terrain.bin": "/static/vendor/map-terrain.bin", "/static/hl-route-v1.json": "/static/map-route-v1.json"} {
		w := httptest.NewRecorder()
		s.app.ServeHTTP(w, httptest.NewRequest("GET", old, nil))
		if w.Code != 308 || w.Header().Get("Location") != want {
			t.Errorf("%s: %d %q", old, w.Code, w.Header().Get("Location"))
		}
	}
}

func TestLegacyScopeUpgrade(t *testing.T) {
	cfg := testConfig(t.TempDir())
	db, _, err := openStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	// Keep real course rows and reconstruct the constraints and identifiers used by v11.
	_, err = db.Exec(`DROP TABLE course_defaults;
 DROP TRIGGER new_individual_project; DROP TRIGGER new_group_project; DROP TRIGGER project_session_date;
 DROP TABLE project_materials; DROP TABLE project_sessions; DROP TABLE projects;
 DROP TABLE teacher_roles; DROP TABLE export_objects; DROP TABLE jobs;
 ALTER TABLE collaborative_sessions DROP COLUMN historical; ALTER TABLE collaborative_sessions DROP COLUMN map_enabled;
 ALTER TABLE collaborative_sessions RENAME TO hl_campaigns; ALTER TABLE session_stations RENAME TO hl_stations;
 ALTER TABLE session_groups RENAME TO hl_groups; ALTER TABLE session_students RENAME TO hl_students;
 ALTER TABLE group_assets RENAME TO hl_assets; ALTER TABLE group_asset_sequence RENAME TO hl_asset_sequence;
 ALTER TABLE session_showcases RENAME TO hl_showcases; ALTER TABLE session_publish_versions RENAME TO hl_publish_versions;
 ALTER TABLE session_publish_items RENAME TO hl_publish_items;
 CREATE TABLE projects(id INTEGER PRIMARY KEY AUTOINCREMENT,kind TEXT CHECK(kind IN ('heart','hl')),title TEXT,description TEXT,task TEXT,UNIQUE(id,kind));
 CREATE TABLE project_sessions(project_id INTEGER,session_no INTEGER,kind TEXT,activity_id INTEGER,school TEXT,held_on TEXT,capacity INTEGER,task TEXT,FOREIGN KEY(project_id,kind) REFERENCES projects(id,kind));
 CREATE TABLE project_materials(id INTEGER PRIMARY KEY, project_id INTEGER REFERENCES projects(id),category TEXT,filename TEXT,original_name TEXT,size_bytes INTEGER,created_at INTEGER);
 INSERT INTO projects VALUES(17,'heart','个人','',''),(21,'hl','课程','','');
 INSERT INTO project_sessions VALUES(17,1,'heart',1,'甲校','',0,''),(21,7,'hl',1,'乙校','',3,'观察');
 INSERT INTO project_materials VALUES(1,21,'teaching','test.pdf','课件.pdf',42,0);
 CREATE TABLE teacher_roles(teacher_id INTEGER,kind TEXT CHECK(kind IN ('heart','hl')),activity_id INTEGER,role TEXT);
 ALTER TABLE teachers DROP COLUMN display_name;
 INSERT INTO teachers VALUES(1,'teacher','disabled',0,1);
 INSERT INTO teacher_roles VALUES(1,'hl',1,'assistant');
 CREATE TABLE jobs(id INTEGER PRIMARY KEY AUTOINCREMENT,kind TEXT,scope TEXT CHECK(scope IN ('heart','hl')),activity_id INTEGER,resource_id INTEGER,teacher_id INTEGER,state TEXT,attempts INTEGER,last_error TEXT,created_at INTEGER,updated_at INTEGER,available_at INTEGER);
 INSERT INTO jobs VALUES(42,'export','heart',1,0,0,'done',1,'',1,2,3);
 CREATE TABLE export_objects(job_id INTEGER PRIMARY KEY REFERENCES jobs(id),filename TEXT,size_bytes INTEGER);
 INSERT INTO export_objects VALUES(42,'test.zip',100);
 INSERT INTO audit_events(teacher_id,scope,activity_id,action,resource_id) VALUES(1,'hl',1,'提交',1); PRAGMA user_version=11;`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	db, backup, err := openStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if backup == "" {
		t.Fatal("no backup")
	}
	for _, query := range []string{
		`SELECT count(*)=0 FROM pragma_foreign_key_check`,
		`SELECT display_name='' AND username='teacher' AND enabled=0 AND revision=1 FROM teachers WHERE id=1`,
		`SELECT count(*)=1 FROM project_sessions s JOIN project_materials m USING(project_id) WHERE s.project_id=21 AND s.kind='collaborative' AND session_no=7 AND s.school='乙校'`,
		`SELECT scope='individual' AND size_bytes=100 FROM jobs JOIN export_objects ON job_id=jobs.id WHERE id=42`,
		`SELECT count(*)=1 FROM teacher_roles r JOIN audit_events a USING(teacher_id,activity_id) WHERE kind='collaborative' AND scope=kind AND role='assistant'`,
		`SELECT historical AND map_enabled AND share_token<>'' FROM collaborative_sessions WHERE id=1`,
	} {
		var ok bool
		if err := db.QueryRow(query).Scan(&ok); err != nil || !ok {
			t.Errorf("%s: %v", strings.TrimSpace(query), err)
		}
	}
}
