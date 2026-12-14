package main

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

func seedProjectSession(ctx context.Context, tx *sql.Tx, kind, title, heldOn, deadline string, configID, rosterID int64, now time.Time) (int64, error) {
	created := now.In(shanghai).Format(time.RFC3339)
	var id int64
	switch kind {
	case "heart":
		res, err := tx.ExecContext(ctx, `INSERT INTO activities(title,deadline,created_at) VALUES(?,?,?)`, title, deadline, created)
		if err != nil {
			return 0, err
		}
		id, err = res.LastInsertId()
		if err != nil {
			return 0, err
		}
	case "hl":
		var cfg HLCampaign
		var err error
		if configID != 0 {
			cfg, err = scanHLCampaign(tx.QueryRowContext(ctx, "SELECT "+hlCampaignColumns+" FROM hl_campaigns WHERE id=?", configID))
			if err != nil {
				return 0, err
			}
			cfg.Slug, cfg.ShareToken = "", ""
			cfg.Archived, cfg.IsDefault = false, false
		}
		cfg.Title, cfg.ActivityDate, cfg.Deadline = title, heldOn, deadline
		id, err = seedHLCampaignTx(tx, cfg)
		if err != nil {
			return 0, err
		}
		if configID != 0 {
			if err := copyHLSessionRoute(ctx, tx, configID, id); err != nil {
				return 0, err
			}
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

func copyHLSessionRoute(ctx context.Context, tx *sql.Tx, source, target int64) error {
	// 历史顺序可以互换，先腾出所有正序号，避免逐行更新时违反唯一约束。
	if _, err := tx.ExecContext(ctx, `UPDATE hl_stations SET history_order=-history_order WHERE campaign_id=?`, target); err != nil {
		return err
	}
	const fields = `history_order,name,hist_time,location,map_x,map_y,story,source_label,source_url,task_summary,is_finale`
	if _, err := tx.ExecContext(ctx, `UPDATE hl_stations SET (`+fields+`)=(
		SELECT `+fields+` FROM hl_stations src WHERE src.campaign_id=? AND src.station_no=hl_stations.station_no
	) WHERE campaign_id=?`, source, target); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE hl_groups SET (name,station_id)=(
		SELECT g.name,dst.id FROM hl_groups g JOIN hl_stations src ON src.id=g.station_id
		JOIN hl_stations dst ON dst.station_no=src.station_no
		WHERE g.campaign_id=? AND g.group_no=hl_groups.group_no AND dst.campaign_id=hl_groups.campaign_id
	) WHERE campaign_id=?`, source, target)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE hl_showcases SET group_id=(
		SELECT id FROM hl_groups WHERE campaign_id=hl_showcases.campaign_id AND station_id=hl_showcases.station_id
	) WHERE campaign_id=? AND scope='group'`, target)
	return err
}

func copySessionRoster(ctx context.Context, tx *sql.Tx, kind string, source, target int64, created string) error {
	query := `SELECT class_name,name,student_number,0 FROM students WHERE activity_id=? ORDER BY id`
	args := []any{source}
	if kind == "hl" {
		query = `SELECT s.class_name,s.name,s.student_code,dst.id FROM hl_students s
			JOIN hl_groups src ON src.id=s.group_id
			JOIN hl_groups dst ON dst.campaign_id=? AND dst.group_no=src.group_no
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
		if kind == "hl" {
			_, err = tx.ExecContext(ctx, `INSERT INTO hl_students(campaign_id,class_name,name,student_code,group_id,token,created_at) VALUES(?,?,?,?,?,?,?)`,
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
