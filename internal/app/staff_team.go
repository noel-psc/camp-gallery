package app

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"sweet-camp/internal/access"
)

type teamTeacher struct {
	Username string
	Enabled  bool
}

type teamPeriod struct {
	Kind, Title, Project, School, HeldOn string
	ID, Number                           int64
	Archived                             bool
	Owner                                teamTeacher
	Assistants                           []teamTeacher
}

type teamPage struct {
	Teachers []teamTeacher
	Periods  []teamPeriod
}

// The same scope applies to the roster and to changes made from an open form.
const teamPeriods = `WITH periods(kind,id,title,archived) AS (
	SELECT 'collaborative',id,title,archived FROM collaborative_sessions UNION ALL
	SELECT 'individual',id,title,archived FROM activities
) SELECT kind,id,title,archived FROM periods p
WHERE ?1 IS NULL OR EXISTS (
	SELECT 1 FROM teacher_roles r JOIN teachers t ON t.id=r.teacher_id
	WHERE r.teacher_id=?1 AND t.enabled=1 AND r.kind=p.kind AND r.activity_id=p.id AND r.role='owner'
)`

func teamManager(ctx context.Context) any {
	if staff := access.From(ctx); staff != nil {
		return staff.ID
	}
	return nil
}

func (a *App) loadTeam(ctx context.Context) (*teamPage, error) {
	team := &teamPage{}
	if access.From(ctx) == nil {
		rows, err := a.db.QueryContext(ctx, `SELECT username,enabled FROM teachers ORDER BY username`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var t teamTeacher
			if err := rows.Scan(&t.Username, &t.Enabled); err != nil {
				return nil, err
			}
			team.Teachers = append(team.Teachers, t)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	rows, err := a.db.QueryContext(ctx, `SELECT p.kind,p.id,p.title,p.archived,
		pr.title,s.session_no,s.school,s.held_on,coalesce(r.role,''),coalesce(t.username,''),coalesce(t.enabled,0)
		FROM (`+teamPeriods+`) p
		JOIN project_sessions s ON s.kind=p.kind AND s.activity_id=p.id
		JOIN projects pr ON pr.id=s.project_id
		LEFT JOIN teacher_roles r ON r.kind=p.kind AND r.activity_id=p.id
		LEFT JOIN teachers t ON t.id=r.teacher_id
		ORDER BY p.archived,p.kind DESC,p.id DESC,t.username`, teamManager(ctx))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var period *teamPeriod
	for rows.Next() {
		var p teamPeriod
		var role string
		var t teamTeacher
		if err := rows.Scan(&p.Kind, &p.ID, &p.Title, &p.Archived, &p.Project, &p.Number, &p.School, &p.HeldOn, &role, &t.Username, &t.Enabled); err != nil {
			return nil, err
		}
		if period == nil || p.ID != period.ID || p.Kind != period.Kind {
			team.Periods = append(team.Periods, p)
			period = &team.Periods[len(team.Periods)-1]
		}
		switch role {
		case "owner":
			period.Owner = t
		case "assistant":
			period.Assistants = append(period.Assistants, t)
		}
	}
	return team, rows.Err()
}

func (a *App) staffTeam(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		if !a.parseForm(w, r) {
			return
		}
		notice, err := a.updateTeam(r.Context(), r.PostForm)
		if problem, ok := err.(*teamProblem); ok {
			a.fail(w, r, problem.status, problem.message)
		} else if err != nil {
			a.internal(w, r, err)
		} else {
			a.auditTeam(r)
			http.Redirect(w, r, "/admin/team?notice="+url.QueryEscape(notice), http.StatusSeeOther)
		}
		return
	}
	team, err := a.loadTeam(r.Context())
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if access.From(r.Context()) != nil && len(team.Periods) == 0 {
		a.fail(w, r, 403, "只有总管理员和本期负责人可以管理教师分工")
		return
	}
	a.render(w, r, "team", Page{Title: "教师管理 · SWEET少年", ActiveNav: "team", Team: team, CanManage: true}, 200)
}

type teamProblem struct {
	status  int
	message string
}

func (p *teamProblem) Error() string { return p.message }

var teacherName = regexp.MustCompile(`^[\pL\pN_.@-]+$`)

func (a *App) updateTeam(ctx context.Context, form url.Values) (string, error) {
	action := form.Get("action")
	name := strings.TrimSpace(form.Get("username"))
	if access.From(ctx) != nil && action != "assistant" && action != "remove" {
		return "", &teamProblem{403, "只有总管理员可以管理账号或指定负责人"}
	}
	if len(name) > 48 || !teacherName.MatchString(name) || strings.EqualFold(name, "admin") {
		return "", &teamProblem{400, "用户名可用中英文、数字和 . _ @ -，最多 48 字节，不能使用 admin"}
	}
	var result sql.Result
	var err error
	var notice string
	switch action {
	case "create", "reset":
		hash, hashErr := access.HashTeacherPassword(form.Get("password"))
		if hashErr != nil {
			return "", &teamProblem{400, hashErr.Error()}
		}
		if action == "create" {
			result, err = a.db.ExecContext(ctx, `INSERT INTO teachers(username,password_hash) VALUES(?,?) ON CONFLICT(username) DO NOTHING`, name, hash)
			notice = "账号已创建。请在下方为这位教师分配活动。"
		} else {
			result, err = a.db.ExecContext(ctx, `UPDATE teachers SET password_hash=?,revision=revision+1 WHERE username=?`, hash, name)
			notice = "密码已重置，请通知教师重新登录。"
		}
	case "disable":
		result, err = a.db.ExecContext(ctx, `UPDATE teachers SET enabled=0,revision=revision+1 WHERE username=?`, name)
		notice = "账号已停用，教师已退出登录。"
	case "enable":
		result, err = a.db.ExecContext(ctx, `UPDATE teachers SET enabled=1 WHERE username=?`, name)
		notice = "账号已启用，原有活动分工已恢复。"
	case "owner", "assistant", "remove":
		kind := form.Get("kind")
		id, err := parseID(form.Get("activity_id"))
		if err != nil || (kind != "collaborative" && kind != "individual") {
			return "", &teamProblem{400, "请选择有效的活动期次"}
		}
		return a.changeTeamRole(ctx, kind, id, name, action)
	default:
		return "", &teamProblem{400, "无法识别此操作"}
	}
	if err != nil {
		return "", err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return "", err
	}
	if changed == 0 {
		if action == "create" {
			return "", &teamProblem{409, "用户名已被使用，请换一个用户名"}
		}
		return "", &teamProblem{404, "找不到这个教师账号"}
	}
	return notice, nil
}

func (a *App) changeTeamRole(ctx context.Context, kind string, id int64, name, action string) (string, error) {
	if !access.CanManage(ctx, kind, id) {
		return "", &teamProblem{403, "你不能管理这期活动的教师分工"}
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	// Check the current owner inside the same transaction as the assignment.
	var title string
	err = tx.QueryRowContext(ctx, `SELECT title FROM (`+teamPeriods+`) WHERE kind=? AND id=?`, teamManager(ctx), kind, id).Scan(&title)
	if err == sql.ErrNoRows {
		if access.From(ctx) != nil {
			return "", &teamProblem{403, "你已不再负责这期活动，请刷新工作台"}
		}
		return "", &teamProblem{404, "活动不存在"}
	}
	if err != nil {
		return "", err
	}
	var teacherID int64
	var enabled bool
	var role string
	err = tx.QueryRowContext(ctx, `SELECT t.id,t.enabled,coalesce(r.role,'') FROM teachers t
		LEFT JOIN teacher_roles r ON r.teacher_id=t.id AND r.kind=? AND r.activity_id=?
		WHERE t.username=?`, kind, id, name).Scan(&teacherID, &enabled, &role)
	if err != nil && err != sql.ErrNoRows {
		return "", err
	}
	if action == "remove" {
		if role == "" {
			return "", &teamProblem{404, "这位教师不在本期名单中，请刷新后重试"}
		}
	} else if !enabled {
		return "", &teamProblem{400, "请核对用户名，或联系总管理员确认账号已启用"}
	}
	if role == "owner" && access.From(ctx) != nil {
		return "", &teamProblem{403, "只有总管理员可以变更负责人"}
	}
	var notice string
	switch action {
	case "owner":
		if _, err := tx.ExecContext(ctx, `DELETE FROM teacher_roles WHERE kind=? AND activity_id=? AND role='owner'`, kind, id); err != nil {
			return "", err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO teacher_roles(teacher_id,kind,activity_id,role) VALUES(?,?,?,'owner')
			ON CONFLICT(teacher_id,kind,activity_id) DO UPDATE SET role='owner'`, teacherID, kind, id)
		notice = "已指定负责人"
	case "assistant":
		if role != "" {
			return "", &teamProblem{409, "这位教师已在本期任职，请先移除原分工"}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO teacher_roles(teacher_id,kind,activity_id,role) VALUES(?,?,?,'assistant')`, teacherID, kind, id)
		notice = "已添加助教"
	case "remove":
		_, err = tx.ExecContext(ctx, `DELETE FROM teacher_roles WHERE teacher_id=? AND kind=? AND activity_id=?`, teacherID, kind, id)
		notice = "已移除教师"
	}
	if err != nil {
		return "", err
	}
	label := "个人创作"
	if kind == "collaborative" {
		label = "小组研学"
	}
	return fmt.Sprintf("%s #%d「%s」%s", label, id, title, notice), tx.Commit()
}
