package main

import (
	"context"
	"database/sql"
	"net/url"
	"strconv"
)

// A course template controls the initial structure, never the page design.
type courseSettings struct {
	Groups, Stations     int
	Map, Historical      bool
	GroupsOnly, NoFinale bool
}

func migrateProjectDefaults(tx *sql.Tx) error {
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
func migrateFlexibleCourses(tx *sql.Tx) error {
	if err := ensureTableColumn(tx, "collaborative_sessions", "groups_only", "INTEGER NOT NULL DEFAULT 0"); err != nil {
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

func (c courseSettings) normalized() courseSettings {
	if c.Historical {
		c.Groups, c.Stations = len(defaultCollaborativeStations)-1, len(defaultCollaborativeStations)
	} else if c.GroupsOnly {
		// Each group owns a separate showcase, not a separate assignment.
		c.Stations = c.Groups + boolToInt(!c.NoFinale)
		c.Map = false
	}
	return c
}

func (c courseSettings) validate() error {
	if c.Groups < 1 || c.Groups > collaborativeMaxGroups {
		return &uploadError{400, "小组数须为 1 至 30"}
	}
	if c.Stations < c.Groups+boolToInt(!c.NoFinale) || c.Stations > collaborativeMaxStations {
		return &uploadError{400, "每组需要一个站点，设全营成果时还需另留一站，总数不超过 50"}
	}
	return nil
}

func readCourse(form url.Values, base courseSettings) (courseSettings, error) {
	c := courseSettings{Map: form.Get("map") == "1", NoFinale: form.Get("no_finale") == "1"}
	switch form.Get("course") {
	case "":
		return base, nil
	case "history":
		c.Historical = true
	case "groups", "custom":
		c.GroupsOnly = form.Get("course") == "groups"
		c.Groups, _ = strconv.Atoi(form.Get("groups"))
		if !c.GroupsOnly {
			c.Stations, _ = strconv.Atoi(form.Get("stations"))
		}
	default:
		return courseSettings{}, &uploadError{400, "请选择有效的课程模板"}
	}
	c = c.normalized()
	return c, c.validate()
}

func projectCourse(ctx context.Context, tx *sql.Tx, id int64) (courseSettings, error) {
	var c courseSettings
	err := tx.QueryRowContext(ctx, `SELECT groups_count,stations_count,map_enabled,historical,groups_only,no_finale FROM course_defaults WHERE project_id=?`, id).
		Scan(&c.Groups, &c.Stations, &c.Map, &c.Historical, &c.GroupsOnly, &c.NoFinale)
	if err == sql.ErrNoRows {
		return courseSettings{Groups: 4, Stations: 4, GroupsOnly: true, NoFinale: true}, nil
	}
	return c, err
}

func saveCourse(ctx context.Context, tx *sql.Tx, id int64, settings courseSettings) error {
	settings = settings.normalized()
	_, err := tx.ExecContext(ctx, `INSERT INTO course_defaults(project_id,groups_count,stations_count,map_enabled,historical,groups_only,no_finale)
		VALUES(?,?,?,?,?,?,?) ON CONFLICT(project_id) DO UPDATE SET groups_count=excluded.groups_count,stations_count=excluded.stations_count,
		map_enabled=excluded.map_enabled,historical=excluded.historical,groups_only=excluded.groups_only,no_finale=excluded.no_finale`,
		id, settings.Groups, settings.Stations, settings.Map, settings.Historical, settings.GroupsOnly, settings.NoFinale)
	return err
}
