package main

import (
	"database/sql"
	"net/http"
	"strings"
)

// Legacy scopes are persisted in CHECK constraints as well as rows. Rebuild
// those tables and their children together, keeping foreign keys enabled.
func migrateLegacyScopes(tx *sql.Tx, version int) error {
	if version < 3 {
		return nil
	}
	var old bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='hl_campaigns' AND type='table')`).Scan(&old); err != nil || !old {
		return err
	}
	if _, err := tx.Exec(`ALTER TABLE hl_campaigns RENAME TO collaborative_sessions;
 ALTER TABLE hl_groups RENAME TO session_groups;
 ALTER TABLE hl_stations RENAME TO session_stations;
 ALTER TABLE hl_assets RENAME TO group_assets;
 ALTER TABLE hl_students RENAME TO session_students;
 ALTER TABLE hl_showcases RENAME TO session_showcases;
 ALTER TABLE hl_publish_versions RENAME TO session_publish_versions;
 ALTER TABLE hl_publish_items RENAME TO session_publish_items;`); err != nil {
		return err
	}
	if version >= 4 {
		if _, err := tx.Exec(`ALTER TABLE hl_asset_sequence RENAME TO group_asset_sequence`); err != nil {
			return err
		}
	}
	if version >= 7 {
		if _, err := tx.Exec(`DROP INDEX IF EXISTS single_teacher_owner; ALTER TABLE teacher_roles RENAME TO previous_roles;`); err != nil {
			return err
		}
		if _, err := tx.Exec(teacherRolesSchema); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO teacher_roles SELECT teacher_id,CASE kind WHEN 'heart' THEN 'individual' WHEN 'hl' THEN 'collaborative' ELSE kind END,activity_id,role FROM previous_roles; DROP TABLE previous_roles;`); err != nil {
			return err
		}
	}
	if version >= 8 {
		if _, err := tx.Exec(`DROP INDEX IF EXISTS jobs_ready; DROP INDEX IF EXISTS jobs_creator; DROP INDEX IF EXISTS jobs_image;
 ALTER TABLE jobs RENAME TO previous_jobs;`); err != nil {
			return err
		}
		if err := migrateJobs(tx); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO jobs SELECT id,kind,CASE scope WHEN 'heart' THEN 'individual' WHEN 'hl' THEN 'collaborative' ELSE scope END,activity_id,resource_id,teacher_id,state,attempts,last_error,created_at,updated_at,available_at FROM previous_jobs;
 UPDATE audit_events SET scope=CASE scope WHEN 'heart' THEN 'individual' ELSE 'collaborative' END WHERE scope IN ('hl','heart');`); err != nil {
			return err
		}
		if version >= 9 {
			if _, err := tx.Exec(`ALTER TABLE export_objects RENAME TO previous_exports;` + exportObjectsSchema + `
 INSERT INTO export_objects SELECT * FROM previous_exports; DROP TABLE previous_exports;`); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`DROP TABLE previous_jobs`); err != nil {
			return err
		}
	}
	if version >= 11 {
		if _, err := tx.Exec(`DROP TRIGGER IF EXISTS new_individual_project; DROP TRIGGER IF EXISTS project_session_date; DROP TRIGGER IF EXISTS new_group_project;
 DROP INDEX IF EXISTS materials_by_project;
 ALTER TABLE projects RENAME TO previous_projects;
 ALTER TABLE project_sessions RENAME TO previous_sessions;
 ALTER TABLE project_materials RENAME TO previous_materials;`); err != nil {
			return err
		}
		if _, err := tx.Exec(projectSchema); err != nil {
			return err
		}
		if err := migrateProjectMaterials(tx); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO projects(id,kind,title,description,task) SELECT id,CASE kind WHEN 'heart' THEN 'individual' WHEN 'hl' THEN 'collaborative' ELSE kind END,title,description,task FROM previous_projects;
 INSERT INTO project_sessions SELECT s.project_id,s.session_no,p.kind,s.activity_id,s.school,s.held_on,s.capacity,s.task FROM previous_sessions s JOIN projects p ON p.id=s.project_id;
 INSERT INTO project_materials SELECT * FROM previous_materials;
 DROP TABLE previous_materials; DROP TABLE previous_sessions; DROP TABLE previous_projects;`); err != nil {
			return err
		}
	}
	return nil
}

// Keep previously distributed URLs functional. Do not emit legacy paths on new pages.
func currentPath(path string) string {
	switch {
	case path == "/honglian":
		return "/collaborative"
	case path == "/admin/hl" || strings.HasPrefix(path, "/admin/hl/"):
		return "/admin/collaborative" + path[len("/admin/hl"):]
	case strings.HasPrefix(path, "/hl-tiles/"):
		return "/collaborative-tiles/" + path[len("/hl-tiles/"):]
	case path == "/static/hl-route-v1.json":
		return "/static/map-route-v1.json"
	case strings.HasPrefix(path, "/static/vendor/hl-"):
		return "/static/vendor/map-" + path[len("/static/vendor/hl-"):]
	case strings.HasPrefix(path, "/static/hl-") || path == "/static/hl.css":
		return "/static/collaborative" + path[len("/static/hl"):]
	}
	return path
}
func redirectLegacy(w http.ResponseWriter, r *http.Request) bool {
	dst := currentPath(r.URL.Path)
	if dst == r.URL.Path {
		return false
	}
	u := *r.URL
	u.Path = dst
	u.RawPath = ""
	http.Redirect(w, r, u.RequestURI(), http.StatusPermanentRedirect)
	return true
}
