package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

var errCollaborativeRosterGroups = errors.New("往期名单中有本期未设置的小组，请增加小组数或另行导入名单")

func seedProjectSession(ctx context.Context, tx *sql.Tx, kind, title, heldOn, deadline string, configID, rosterID int64, now time.Time, options ...courseSettings) (int64, error) {
	created := now.In(shanghai).Format(time.RFC3339)
	var id int64
	switch kind {
	case "individual":
		res, err := tx.ExecContext(ctx, `INSERT INTO activities(title,deadline,created_at) VALUES(?,?,?)`, title, deadline, created)
		if err != nil {
			return 0, err
		}
		id, err = res.LastInsertId()
		if err != nil {
			return 0, err
		}
	case "collaborative":
		var cfg CollaborativeCampaign
		var err error
		if configID != 0 {
			cfg, err = scanCollaborativeCampaign(tx.QueryRowContext(ctx, "SELECT "+collaborativeCampaignColumns+" FROM collaborative_sessions WHERE id=?", configID))
			if err != nil {
				return 0, err
			}
			cfg.Slug, cfg.ShareToken = "", ""
			cfg.Archived, cfg.IsDefault = false, false
		} else {
			cfg = newCollaborativeCourse(options...)
		}
		cfg.Title, cfg.ActivityDate, cfg.Deadline = title, heldOn, deadline
		id, err = seedCollaborativeCampaignTx(tx, cfg)
		if err != nil {
			return 0, err
		}
	default:
		return 0, fmt.Errorf("未知项目类型：%s", kind)
	}
	if rosterID != 0 {
		if err := copySessionRoster(ctx, tx, kind, rosterID, id, created); err != nil {
			return 0, err
		}
	}
	return id, nil
}

func copyCollaborativeSessionRoute(tx *sql.Tx, source, target int64) error {
	const fields = `station_no,history_order,name,hist_time,location,map_x,map_y,story,source_label,source_url,task_summary,is_finale`
	if _, err := tx.Exec(`INSERT INTO session_stations(campaign_id,`+fields+`)
		SELECT ?,`+fields+` FROM session_stations WHERE campaign_id=? ORDER BY station_no`, target, source); err != nil {
		return err
	}
	_, err := tx.Exec(`INSERT INTO session_groups(campaign_id,group_no,name,station_id)
		SELECT dst.campaign_id,g.group_no,g.name,dst.id FROM session_groups g
		JOIN session_stations src ON src.campaign_id=g.campaign_id AND src.id=g.station_id
		JOIN session_stations dst ON dst.campaign_id=? AND dst.station_no=src.station_no
		WHERE g.campaign_id=? ORDER BY g.group_no`, target, source)
	return err
}

func copySessionRoster(ctx context.Context, tx *sql.Tx, kind string, source, target int64, created string) error {
	query := `SELECT class_name,name,student_number,0 FROM students WHERE activity_id=? ORDER BY id`
	args := []any{source}
	if kind == "collaborative" {
		query = `SELECT s.class_name,s.name,s.student_code,COALESCE(dst.id,0) FROM session_students s
			JOIN session_groups src ON src.id=s.group_id AND src.campaign_id=s.campaign_id
			LEFT JOIN session_groups dst ON dst.campaign_id=? AND dst.group_no=src.group_no
			WHERE s.campaign_id=? ORDER BY s.id`
		args = []any{target, source}
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var className, name, code string
		var groupID int64
		if err := rows.Scan(&className, &name, &code, &groupID); err != nil {
			return err
		}
		if kind == "collaborative" {
			if groupID == 0 {
				return errCollaborativeRosterGroups
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO session_students(campaign_id,class_name,name,student_code,group_id,token,created_at) VALUES(?,?,?,?,?,?,?)`,
				target, className, name, code, groupID, randomID(), created)
		} else {
			_, err = tx.ExecContext(ctx, `INSERT INTO students(activity_id,class_name,name,student_number,token) VALUES(?,?,?,?,?)`,
				target, className, name, code, randomID())
		}
		if err != nil {
			return err
		}
	}
	return rows.Err()
}
