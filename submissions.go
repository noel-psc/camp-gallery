package main

import (
	"context"
	"encoding/csv"
	"net/http"
	"strconv"
)

type submissionProgress struct {
	Submitted int
	Assets    int
}

// Follow the student's current group after reassignment. Shared work counts as
// material for its group, never as a submission by each group member.
const groupProgressSQL = `SELECT COALESCE(s.group_id,a.group_id) AS group_id,count(DISTINCT s.id) AS submitted,count(*) AS assets
	FROM group_assets a LEFT JOIN session_students s ON s.id=a.student_id AND s.campaign_id=a.campaign_id
	WHERE a.campaign_id=? AND a.deleted_by_student=0 AND COALESCE(s.group_id,a.group_id) IS NOT NULL
	GROUP BY COALESCE(s.group_id,a.group_id)`

func (a *App) groupProgress(ctx context.Context, campaign int64) (map[int64]submissionProgress, error) {
	rows, err := a.db.QueryContext(ctx, groupProgressSQL, campaign)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := make(map[int64]submissionProgress, collaborativeMaxGroups)
	for rows.Next() {
		var id int64
		var p submissionProgress
		if err := rows.Scan(&id, &p.Submitted, &p.Assets); err != nil {
			return nil, err
		}
		counts[id] = p
	}
	return counts, rows.Err()
}

func matchesSubmission(filter string, count int) bool {
	return filter == "" || filter == "submitted" && count > 0 || filter == "missing" && count == 0
}

// The caller supplies the same filtered rows rendered on the roster page.
func writeSubmissions(w http.ResponseWriter, activity string, personal []Student, grouped []CollaborativeStudent) error {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="submissions.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	if _, err := w.Write([]byte("\xef\xbb\xbf")); err != nil {
		return err
	}
	out := csv.NewWriter(w)
	if err := out.Write([]string{"活动", "班级", "编号", "姓名", "小组", "个人作品数", "提交状态"}); err != nil {
		return err
	}
	row := func(class, number, name, group string, count int) error {
		status := "未提交"
		if count > 0 {
			status = "已提交"
		}
		return out.Write([]string{csvCell(activity), csvCell(class), csvCell(number), csvCell(name), csvCell(group), strconv.Itoa(count), status})
	}
	for _, s := range personal {
		if err := row(s.ClassName, s.StudentNumber, s.Name, "", s.Count); err != nil {
			return err
		}
	}
	for _, s := range grouped {
		if err := row(s.ClassName, s.StudentCode, s.Name, s.GroupName, s.AssetCount); err != nil {
			return err
		}
	}
	out.Flush()
	return out.Error()
}
