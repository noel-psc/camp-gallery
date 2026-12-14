package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"net/http"

	"sweet-camp/internal/access"
)

type teamCandidate struct {
	teamTeacher
	ID         int64
	Role, Skip string
}

type teamPreview struct {
	From         int64
	Members      []teamCandidate
	Add          int
	Confirmation string
}

func (a *App) loadTeamSources(ctx context.Context, team *teamPage, from string) error {
	target := team.Focus
	if !target.Archived && target.Number > 1 {
		rows, err := a.db.QueryContext(ctx, `SELECT s.session_no,s.kind,s.school,s.held_on FROM project_sessions d
			JOIN project_sessions s ON s.project_id=d.project_id AND s.session_no<d.session_no
			WHERE d.kind=? AND d.activity_id=? AND EXISTS (
				SELECT 1 FROM teacher_roles r WHERE r.kind=s.kind AND r.activity_id=s.activity_id
			) ORDER BY s.session_no DESC`, target.Kind, target.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p teamPeriod
			if err := rows.Scan(&p.Number, &p.Kind, &p.School, &p.HeldOn); err != nil {
				return err
			}
			team.Sources = append(team.Sources, p)
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	if from != "" {
		var err error
		team.Preview, err = a.previewTeam(ctx, a.db, access.Scope{Kind: target.Kind, ID: target.ID}, from)
		return err
	}
	return nil
}

type teamReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// Resolve the source by project and session number, even when the two periods
// have different kinds or the same activity ID. Rebuild this plan on commit.
func (a *App) previewTeam(ctx context.Context, db teamReader, target access.Scope, from string) (*teamPreview, error) {
	number, err := parseID(from)
	if err != nil {
		return nil, &teamProblem{400, "请选择要复用的期次"}
	}
	rows, err := db.QueryContext(ctx, `SELECT d.project_id,d.session_no,s.kind,s.activity_id,
		t.id,t.username,t.display_name,t.enabled,r.role,assigned.role IS NOT NULL,owner.teacher_id IS NOT NULL
		FROM project_sessions d JOIN (`+teamPeriods+`) p ON p.kind=d.kind AND p.id=d.activity_id
		JOIN project_sessions s ON s.project_id=d.project_id AND s.session_no<d.session_no
		JOIN teacher_roles r ON r.kind=s.kind AND r.activity_id=s.activity_id
		JOIN teachers t ON t.id=r.teacher_id
		LEFT JOIN teacher_roles assigned ON assigned.kind=d.kind AND assigned.activity_id=d.activity_id AND assigned.teacher_id=t.id
		LEFT JOIN teacher_roles owner ON owner.kind=d.kind AND owner.activity_id=d.activity_id AND owner.role='owner'
		WHERE p.archived=0 AND d.kind=? AND d.activity_id=? AND s.session_no=?
		ORDER BY r.role DESC,t.id`, nil, target.Kind, target.ID, number)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	plan := &teamPreview{From: number}
	hash := sha256.New()
	for rows.Next() {
		var projectID, destination, sourceID int64
		var kind string
		var assigned, hasOwner bool
		var m teamCandidate
		if err := rows.Scan(&projectID, &destination, &kind, &sourceID, &m.ID, &m.Username, &m.DisplayName, &m.Enabled, &m.Role, &assigned, &hasOwner); err != nil {
			return nil, err
		}
		if len(plan.Members) == 0 {
			fmt.Fprintf(hash, "%d:%d:%s:%d:%d:%s:%d\n", projectID, number, kind, sourceID, destination, target.Kind, target.ID)
		}
		switch {
		case !m.Enabled:
			m.Skip = "账号已停用"
		case assigned:
			m.Skip = "已在本期任职"
		case m.Role == "owner" && hasOwner:
			m.Skip = "本期已有负责人"
		default:
			plan.Add++
		}
		fmt.Fprintf(hash, "%d:%q:%q:%s:%s\n", m.ID, m.Username, m.DisplayName, m.Role, m.Skip)
		plan.Members = append(plan.Members, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(plan.Members) == 0 {
		return nil, &teamProblem{404, "找不到可复用的往期分工，请重新选择期次"}
	}
	plan.Confirmation = a.sign("team-copy", fmt.Sprintf("%x", hash.Sum(nil)))
	return plan, nil
}

func (a *App) copyTeam(r *http.Request) (string, error) {
	ctx := r.Context()
	if access.From(ctx) != nil {
		return "", &teamProblem{403, "只有总管理员可以复用往期分工"}
	}
	target, err := teamScope(r.PostForm)
	if err != nil {
		return "", err
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	plan, err := a.previewTeam(ctx, tx, target, r.PostForm.Get("from_period"))
	if err != nil {
		return "", err
	}
	if plan.Add == 0 || !hmac.Equal([]byte(plan.Confirmation), []byte(r.PostForm.Get("confirmation"))) {
		return "", &teamProblem{409, "请重新预览教师分工，核对后再确认"}
	}
	for _, m := range plan.Members {
		if m.Skip == "" {
			if _, err := tx.ExecContext(ctx, `INSERT INTO teacher_roles(teacher_id,kind,activity_id,role) VALUES(?,?,?,?)`, m.ID, target.Kind, target.ID, m.Role); err != nil {
				return "", err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	for _, m := range plan.Members {
		if m.Skip == "" {
			label := "复用助教"
			if m.Role == "owner" {
				label = "复用负责人"
			}
			a.audit(r, target.Kind, target.ID, label, m.ID)
		}
	}
	return fmt.Sprintf("已从第%d期添加 %d 位教师。", plan.From, plan.Add), nil
}
