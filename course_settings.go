package main

import (
	"context"
	"database/sql"
	"net/url"
	"strconv"
)

// A course template controls the initial structure, never the page design.
type courseSettings struct {
	Groups, Stations int
	Map, Historical  bool
}

func migrateProjectDefaults(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS course_defaults (
 project_id INTEGER PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
 groups_count INTEGER NOT NULL CHECK(groups_count BETWEEN 1 AND 30),
 stations_count INTEGER NOT NULL CHECK(stations_count>groups_count AND stations_count<=50),
 map_enabled INTEGER NOT NULL, historical INTEGER NOT NULL);
 INSERT OR IGNORE INTO course_defaults
 SELECT s.project_id,(SELECT count(*) FROM session_groups WHERE campaign_id=c.id),
 (SELECT count(*) FROM session_stations WHERE campaign_id=c.id), c.map_enabled,c.historical
 FROM project_sessions s JOIN collaborative_sessions c ON c.id=s.activity_id
 WHERE s.kind='collaborative' AND s.session_no=1;`)
	return err
}

func readCourse(form url.Values, base courseSettings) (courseSettings, error) {
	switch form.Get("course") {
	case "":
		return base, nil
	case "history":
		return courseSettings{Groups: 9, Stations: 10, Historical: true, Map: form.Get("map") == "1"}, nil
	case "custom":
		groups, err := strconv.Atoi(form.Get("groups"))
		stations, err2 := strconv.Atoi(form.Get("stations"))
		if err != nil || err2 != nil || groups < 1 || groups > 30 || stations <= groups || stations > 50 {
			return courseSettings{}, &uploadError{400, "小组数须为 1 至 30，站点数须多于小组数且不超过 50（含全营站）"}
		}
		return courseSettings{Groups: groups, Stations: stations, Map: form.Get("map") == "1"}, nil
	default:
		return courseSettings{}, &uploadError{400, "请选择有效的课程模板"}
	}
}

func projectCourse(ctx context.Context, tx *sql.Tx, id int64) (courseSettings, error) {
	var c courseSettings
	err := tx.QueryRowContext(ctx, `SELECT groups_count,stations_count,map_enabled,historical FROM course_defaults WHERE project_id=?`, id).Scan(&c.Groups, &c.Stations, &c.Map, &c.Historical)
	if err == sql.ErrNoRows {
		return courseSettings{Groups: 4, Stations: 5}, nil
	}
	return c, err
}

func saveCourse(ctx context.Context, tx *sql.Tx, id int64, settings courseSettings) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO course_defaults(project_id,groups_count,stations_count,map_enabled,historical) VALUES(?,?,?,?,?) ON CONFLICT(project_id) DO UPDATE SET groups_count=excluded.groups_count,stations_count=excluded.stations_count,map_enabled=excluded.map_enabled,historical=excluded.historical`, id, settings.Groups, settings.Stations, settings.Map, settings.Historical)
	return err
}
