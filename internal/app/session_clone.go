package app

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"sweet-camp/internal/access"
)

func (a *App) draftRoster(ctx context.Context, campaign, period int64) (string, error) {
	var kind string
	var source int64
	err := a.db.QueryRowContext(ctx, `SELECT src.kind,src.activity_id FROM project_sessions dst
 JOIN project_sessions src ON src.project_id=dst.project_id AND src.session_no<dst.session_no
 WHERE dst.kind='collaborative' AND dst.activity_id=? AND src.session_no=?`, campaign, period).Scan(&kind, &source)
	if err != nil {
		return "", err
	}
	if !access.CanManage(ctx, kind, source) || !access.CanManage(ctx, "collaborative", campaign) {
		return "", sql.ErrNoRows
	}
	query := `SELECT class_name,student_number,name FROM students WHERE activity_id=? ORDER BY id`
	if kind == "collaborative" {
		query = `SELECT class_name,student_code,name FROM session_students WHERE campaign_id=? ORDER BY id`
	}
	rows, err := a.db.QueryContext(ctx, query, source)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var text strings.Builder
	for rows.Next() {
		var class, number, name string
		if err := rows.Scan(&class, &number, &name); err != nil {
			return "", err
		}
		if text.Len() > 0 {
			text.WriteByte('\n')
		}
		fmt.Fprintf(&text, "%s\t%s\t%s\t", strings.Join(strings.Fields(class), " "), number, strings.Join(strings.Fields(name), " "))
	}
	return text.String(), rows.Err()
}
