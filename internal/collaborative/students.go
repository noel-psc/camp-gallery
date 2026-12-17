package collaborative

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"sweet-camp/internal/identity"
	"sweet-camp/internal/roster"
	"sweet-camp/internal/session"
)

func GetStudentByToken(ctx context.Context, db *sql.DB, token string) (Student, error) {
	var s Student
	err := db.QueryRowContext(ctx, `SELECT s.id,s.campaign_id,s.class_name,s.student_code,s.name,s.group_id,s.token,s.token_reset_at,s.created_at,
		g.group_no,g.name,st.station_no,st.name,st.history_order
		FROM session_students s
		JOIN session_groups g ON g.id=s.group_id AND g.campaign_id=s.campaign_id
		JOIN session_stations st ON st.id=g.station_id AND st.campaign_id=g.campaign_id
		WHERE s.token=?`, token).Scan(
		&s.ID, &s.CampaignID, &s.ClassName, &s.StudentCode, &s.Name, &s.GroupID, &s.Token, &s.TokenResetAt, &s.CreatedAt,
		&s.GroupNo, &s.GroupName, &s.StationNo, &s.StationName, &s.HistoryOrder)
	return s, err
}

func GetStudentByID(ctx context.Context, db *sql.DB, campaignID, studentID int64) (Student, error) {
	var s Student
	err := db.QueryRowContext(ctx, `SELECT s.id,s.campaign_id,s.class_name,s.student_code,s.name,s.group_id,s.token,s.token_reset_at,s.created_at,
		g.group_no,g.name,st.station_no,st.name,st.history_order
		FROM session_students s
		JOIN session_groups g ON g.id=s.group_id AND g.campaign_id=s.campaign_id
		JOIN session_stations st ON st.id=g.station_id AND st.campaign_id=g.campaign_id
		WHERE s.campaign_id=? AND s.id=?`, campaignID, studentID).Scan(
		&s.ID, &s.CampaignID, &s.ClassName, &s.StudentCode, &s.Name, &s.GroupID, &s.Token, &s.TokenResetAt, &s.CreatedAt,
		&s.GroupNo, &s.GroupName, &s.StationNo, &s.StationName, &s.HistoryOrder)
	return s, err
}

type collaborativeReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func ListStudents(ctx context.Context, db collaborativeReader, campaignID int64) ([]Student, error) {
	rows, err := db.QueryContext(ctx, `SELECT s.id,s.campaign_id,s.class_name,s.student_code,s.name,s.group_id,s.token,s.token_reset_at,s.created_at,
		g.group_no,g.name,st.station_no,st.name,st.history_order,
		(SELECT count(*) FROM group_assets a WHERE a.student_id=s.id AND a.campaign_id=s.campaign_id AND a.deleted_by_student=0)
		FROM session_students s
		JOIN session_groups g ON g.id=s.group_id AND g.campaign_id=s.campaign_id
		JOIN session_stations st ON st.id=g.station_id AND st.campaign_id=g.campaign_id
		WHERE s.campaign_id=?
		ORDER BY g.group_no ASC, s.class_name ASC, s.student_code ASC, s.id ASC`, campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Student
	for rows.Next() {
		var s Student
		if err := rows.Scan(&s.ID, &s.CampaignID, &s.ClassName, &s.StudentCode, &s.Name, &s.GroupID, &s.Token, &s.TokenResetAt, &s.CreatedAt,
			&s.GroupNo, &s.GroupName, &s.StationNo, &s.StationName, &s.HistoryOrder, &s.AssetCount); err != nil {
			return nil, err
		}
		list = append(list, s)
	}
	return list, rows.Err()
}

// ListMembers reads only the fields used for grouping and matching roster imports.
func ListMembers(ctx context.Context, db collaborativeReader, campaignID int64) ([]Student, error) {
	rows, err := db.QueryContext(ctx, `SELECT s.id,s.class_name,s.student_code,s.name,g.group_no
		FROM session_students s
		JOIN session_groups g ON g.id=s.group_id AND g.campaign_id=s.campaign_id
		WHERE s.campaign_id=? ORDER BY g.group_no,s.class_name,s.student_code,s.id`, campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var members []Student
	for rows.Next() {
		var s Student
		if err := rows.Scan(&s.ID, &s.ClassName, &s.StudentCode, &s.Name, &s.GroupNo); err != nil {
			return nil, err
		}
		members = append(members, s)
	}
	return members, rows.Err()
}

func PreviewRoster(ctx context.Context, db *sql.DB, campaignID int64, raw string) (roster.Preview, error) {
	var groupCount int
	var historical bool
	if err := db.QueryRowContext(ctx, `SELECT historical,(SELECT count(*) FROM session_groups WHERE campaign_id=collaborative_sessions.id)
		FROM collaborative_sessions WHERE id=?`, campaignID).Scan(&historical, &groupCount); err != nil {
		return roster.Preview{}, err
	}
	parsed, err := roster.ParseGroups(raw, groupCount)
	if err != nil {
		return roster.Preview{}, err
	}
	existing, err := ListMembers(ctx, db, campaignID)
	if err != nil {
		return roster.Preview{}, err
	}
	byKey := make(map[string]Student, len(existing))
	for _, s := range existing {
		byKey[s.ClassName+"\x00"+s.StudentCode] = s
	}
	seen := map[string]int{}
	var out roster.Preview
	for _, row := range parsed {
		if row.Status == "error" {
			out.ErrorCount++
			out.Rows = append(out.Rows, row)
			continue
		}
		key := row.ClassName + "\x00" + row.StudentCode
		if firstLine, dup := seen[key]; dup {
			row.Status = "error"
			row.Detail = fmt.Sprintf("批内同班同号重复（与第 %d 行冲突）", firstLine)
			out.ErrorCount++
			out.Rows = append(out.Rows, row)
			continue
		}
		seen[key] = row.Line
		if old, exists := byKey[key]; exists {
			row.ExistingID = old.ID
			if old.Name == row.Name && old.GroupNo == row.GroupNo {
				row.Status = "unchanged"
				if historical {
					row.Detail = "成员信息不变"
				} else {
					row.Detail = "保留原个人空间与二维码"
				}
				out.Unchanged++
			} else {
				row.Status = "update_conflict"
				row.Detail = fmt.Sprintf("同号信息不同：原为“%s / 第%d组”，勾选确认后才会更新", old.Name, old.GroupNo)
				if !historical {
					row.Detail += "（保留二维码与作品）"
				}
				out.ConflictCount++
			}
		} else {
			row.Status = "new"
			if historical {
				row.Detail = "新增成员"
			} else {
				row.Detail = "新增学生并生成个人二维码"
			}
			out.NewCount++
		}
		out.Rows = append(out.Rows, row)
	}
	return out, nil
}

func CommitRoster(ctx context.Context, db *sql.DB, campaignID int64, raw string, applyConflicts bool) (added, updated, kept int, err error) {
	preview, err := PreviewRoster(ctx, db, campaignID, raw)
	if err != nil {
		return 0, 0, 0, err
	}
	if preview.ErrorCount > 0 {
		return 0, 0, 0, fmt.Errorf("名单存在 %d 处错误，请修正后再导入", preview.ErrorCount)
	}
	if preview.ConflictCount > 0 && !applyConflicts {
		return 0, 0, 0, fmt.Errorf("检测到 %d 条同号冲突，请核对后勾选“确认更新同号差异信息”", preview.ConflictCount)
	}
	groups, err := ListGroups(ctx, db, campaignID)
	if err != nil {
		return 0, 0, 0, err
	}
	groupIDByNo := make(map[int]int64, len(groups))
	for _, g := range groups {
		groupIDByNo[g.GroupNo] = g.ID
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, 0, err
	}
	defer tx.Rollback()
	nowStr := time.Now().In(session.Shanghai).Format(time.RFC3339)
	for _, row := range preview.Rows {
		gid := groupIDByNo[row.GroupNo]
		if gid == 0 {
			return 0, 0, 0, fmt.Errorf("第 %d 行小组不存在", row.Line)
		}
		switch row.Status {
		case "new":
			if _, err := tx.ExecContext(ctx, `INSERT INTO session_students (campaign_id,class_name,student_code,name,group_id,token,created_at) VALUES (?,?,?,?,?,?,?)`,
				campaignID, row.ClassName, row.StudentCode, row.Name, gid, identity.Token(), nowStr); err != nil {
				return 0, 0, 0, err
			}
			added++
		case "unchanged":
			kept++
		case "update_conflict":
			if _, err := tx.ExecContext(ctx, `UPDATE session_students SET name=?, group_id=? WHERE id=? AND campaign_id=?`,
				row.Name, gid, row.ExistingID, campaignID); err != nil {
				return 0, 0, 0, err
			}
			updated++
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, 0, err
	}
	return added, updated, kept, nil
}

func ResetStudentToken(ctx context.Context, db *sql.DB, campaignID, studentID int64, now time.Time) (string, error) {
	newToken := identity.Token()
	res, err := db.ExecContext(ctx, `UPDATE session_students SET token=?, token_reset_at=? WHERE id=? AND campaign_id=?`,
		newToken, now.In(session.Shanghai).Format(time.RFC3339), studentID, campaignID)
	if err != nil {
		return "", err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return "", sql.ErrNoRows
	}
	return newToken, nil
}
