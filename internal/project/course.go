package project

import (
	"context"
	"database/sql"

	"sweet-camp/internal/collaborative"
)

func LoadCourse(ctx context.Context, tx *sql.Tx, id int64) (collaborative.Course, error) {
	var c collaborative.Course
	err := tx.QueryRowContext(ctx, `SELECT groups_count,stations_count,map_enabled,historical,groups_only,no_finale FROM course_defaults WHERE project_id=?`, id).
		Scan(&c.Groups, &c.Stations, &c.Map, &c.Historical, &c.GroupsOnly, &c.NoFinale)
	if err == sql.ErrNoRows {
		return collaborative.Course{Groups: 4, Stations: 4, GroupsOnly: true, NoFinale: true}, nil
	}
	return c, err
}

func SaveCourse(ctx context.Context, tx *sql.Tx, id int64, settings collaborative.Course) error {
	settings = settings.Normalized()
	_, err := tx.ExecContext(ctx, `INSERT INTO course_defaults(project_id,groups_count,stations_count,map_enabled,historical,groups_only,no_finale)
		VALUES(?,?,?,?,?,?,?) ON CONFLICT(project_id) DO UPDATE SET groups_count=excluded.groups_count,stations_count=excluded.stations_count,
		map_enabled=excluded.map_enabled,historical=excluded.historical,groups_only=excluded.groups_only,no_finale=excluded.no_finale`,
		id, settings.Groups, settings.Stations, settings.Map, settings.Historical, settings.GroupsOnly, settings.NoFinale)
	return err
}
