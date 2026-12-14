package project

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/identity"
	"sweet-camp/internal/session"
)

var ErrRosterGroups = errors.New("往期名单中有本期未设置的小组，请增加小组数或另行导入名单")

func SeedSession(ctx context.Context, tx *sql.Tx, kind, title, heldOn, deadline string, configID, rosterID int64, now time.Time, options ...collaborative.Course) (int64, error) {
	created := now.In(session.Shanghai).Format(time.RFC3339)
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
		var cfg collaborative.Campaign
		var err error
		if configID != 0 {
			cfg, err = collaborative.ScanCampaign(tx.QueryRowContext(ctx, "SELECT "+collaborative.CampaignColumns+" FROM collaborative_sessions WHERE id=?", configID))
			if err != nil {
				return 0, err
			}
			cfg.Slug, cfg.ShareToken = "", ""
			cfg.Archived, cfg.IsDefault = false, false
		} else {
			cfg = collaborative.NewCampaign(options...)
		}
		cfg.Title, cfg.ActivityDate, cfg.Deadline = title, heldOn, deadline
		id, err = collaborative.SeedCampaignTx(tx, cfg)
		if err != nil {
			return 0, err
		}
	default:
		return 0, fmt.Errorf("未知项目类型：%s", kind)
	}
	if rosterID != 0 {
		if err := CopyRoster(ctx, tx, kind, rosterID, id, created); err != nil {
			return 0, err
		}
	}
	return id, nil
}

func CopyGroupStudents(ctx context.Context, tx *sql.Tx, source, target int64) error {
	rows, err := tx.QueryContext(ctx, `SELECT class_name,name,student_code FROM session_students WHERE campaign_id=? ORDER BY id`, source)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var class, name, number string
		if err := rows.Scan(&class, &name, &number); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO students(activity_id,class_name,name,student_number,token) VALUES(?,?,?,?,?)`, target, class, name, number, identity.Token()); err != nil {
			return err
		}
	}
	return rows.Err()
}

// A draft is a read-only preview, not a new enrollment. Recheck both scopes on
// every visit, even when the link came from the session creation redirect.

func CopyRoster(ctx context.Context, tx *sql.Tx, kind string, source, target int64, created string) error {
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
				return ErrRosterGroups
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO session_students(campaign_id,class_name,name,student_code,group_id,token,created_at) VALUES(?,?,?,?,?,?,?)`,
				target, className, name, code, groupID, identity.Token(), created)
		} else {
			_, err = tx.ExecContext(ctx, `INSERT INTO students(activity_id,class_name,name,student_number,token) VALUES(?,?,?,?,?)`,
				target, className, name, code, identity.Token())
		}
		if err != nil {
			return err
		}
	}
	return rows.Err()
}
