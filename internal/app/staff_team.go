package app

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"sweet-camp/internal/access"
)

type teamTeacher struct {
	Username, DisplayName string
	Enabled               bool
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
	Focus    *teamPeriod
	Sources  []teamPeriod
	Preview  *teamPreview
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

func teamScope(values url.Values) (access.Scope, error) {
	kind := values.Get("kind")
	id, err := parseID(values.Get("activity_id"))
	if err != nil || (kind != "collaborative" && kind != "individual") {
		return access.Scope{}, &teamProblem{400, "请选择有效的活动期次"}
	}
	return access.Scope{Kind: kind, ID: id}, nil
}

func (a *App) loadTeam(ctx context.Context, query url.Values) (*teamPage, error) {
	var focus access.Scope
	var err error
	if query.Get("kind") != "" || query.Get("activity_id") != "" || query.Get("from_period") != "" {
		focus, err = teamScope(query)
		if err != nil {
			return nil, err
		}
	}
	manager := teamManager(ctx)
	if manager != nil && query.Get("from_period") != "" {
		return nil, &teamProblem{403, "只有总管理员可以复用往期分工"}
	}
	team := &teamPage{}
	rows, err := a.db.QueryContext(ctx, `SELECT p.kind,p.id,p.title,p.archived,
		pr.title,s.session_no,s.school,s.held_on,coalesce(r.role,''),coalesce(t.username,''),coalesce(t.display_name,''),coalesce(t.enabled,0)
		FROM (`+teamPeriods+`) p
		JOIN project_sessions s ON s.kind=p.kind AND s.activity_id=p.id
		JOIN projects pr ON pr.id=s.project_id
		LEFT JOIN teacher_roles r ON r.kind=p.kind AND r.activity_id=p.id
		LEFT JOIN teachers t ON t.id=r.teacher_id
		WHERE ?2='' OR (p.kind=?2 AND p.id=?3)
		ORDER BY p.archived,p.kind DESC,p.id DESC,t.username`, manager, focus.Kind, focus.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var period *teamPeriod
	for rows.Next() {
		var p teamPeriod
		var role string
		var t teamTeacher
		if err := rows.Scan(&p.Kind, &p.ID, &p.Title, &p.Archived, &p.Project, &p.Number, &p.School, &p.HeldOn, &role, &t.Username, &t.DisplayName, &t.Enabled); err != nil {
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
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if manager != nil && len(team.Periods) == 0 {
		return nil, &teamProblem{403, "只有总管理员和本期负责人可以管理教师分工"}
	}
	if focus.ID != 0 {
		if period == nil {
			return nil, &teamProblem{404, "活动不存在"}
		}
		team.Focus = period
		if manager == nil {
			if err := a.loadTeamSources(ctx, team, query.Get("from_period")); err != nil {
				return nil, err
			}
		}
	}
	// An owner can search colleagues from periods they manage, never the site directory.
	rows, err = a.db.QueryContext(ctx, `SELECT username,display_name,enabled FROM teachers
		WHERE ?1 IS NULL OR (enabled=1 AND id<>?1 AND id IN (
			SELECT r.teacher_id FROM teacher_roles r JOIN (`+teamPeriods+`) p ON p.kind=r.kind AND p.id=r.activity_id
		)) ORDER BY username`, manager)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var t teamTeacher
		if err := rows.Scan(&t.Username, &t.DisplayName, &t.Enabled); err != nil {
			return nil, err
		}
		team.Teachers = append(team.Teachers, t)
	}
	return team, rows.Err()
}

func (a *App) staffTeam(w http.ResponseWriter, r *http.Request) {
	var err error
	if r.Method == http.MethodPost {
		if !a.parseForm(w, r) {
			return
		}
		var notice string
		if r.PostForm.Get("action") == "copy" {
			notice, err = a.copyTeam(r)
		} else {
			notice, err = a.updateTeam(r.Context(), r.PostForm)
			if err == nil {
				a.auditTeam(r)
			}
		}
		if err == nil {
			query := url.Values{"notice": {notice}}
			if period, e := teamScope(r.PostForm); e == nil {
				query.Set("kind", period.Kind)
				query.Set("activity_id", fmt.Sprint(period.ID))
			}
			http.Redirect(w, r, "/admin/team?"+query.Encode(), http.StatusSeeOther)
			return
		}
	} else {
		var team *teamPage
		team, err = a.loadTeam(r.Context(), r.URL.Query())
		if err == nil {
			title := "教师团队"
			if team.Focus != nil {
				title = "本期教师分工"
			}
			a.render(w, r, "team", Page{Title: title, ActiveNav: "team", Team: team, CanManage: true}, 200)
			return
		}
	}
	if problem, ok := err.(*teamProblem); ok {
		a.fail(w, r, problem.status, problem.message)
	} else {
		a.internal(w, r, err)
	}
}

type teamProblem struct {
	status  int
	message string
}

func (p *teamProblem) Error() string { return p.message }

var teacherName = regexp.MustCompile(`^[\pL\pN_.@-]+$`)
var invalidTeacherDisplayName = regexp.MustCompile(`[\p{Cc}\p{Cf}\p{Zl}\p{Zp}]`)

func validDisplayName(name string) bool {
	return utf8.ValidString(name) && utf8.RuneCountInString(name) <= 40 && !invalidTeacherDisplayName.MatchString(name)
}

func (a *App) updateTeam(ctx context.Context, form url.Values) (string, error) {
	action := form.Get("action")
	name := strings.TrimSpace(form.Get("username"))
	if access.From(ctx) != nil && action != "assistant" && action != "remove" {
		return "", &teamProblem{403, "只有总管理员可以管理账号或指定负责人"}
	}
	if len(name) > 48 || !teacherName.MatchString(name) || strings.EqualFold(name, "admin") {
		return "", &teamProblem{400, "用户名可用中英文、数字和 . _ @ -，最多 48 字节，不能使用 admin"}
	}
	displayName := strings.TrimSpace(form.Get("display_name"))
	if action == "create" && strings.EqualFold(name, a.administrator.Username) {
		return "", &teamProblem{400, "该账号由总管理员使用，请换一个登录账号"}
	}
	if (action == "create" || action == "rename") && !validDisplayName(displayName) {
		return "", &teamProblem{400, "教师姓名最多 40 个字，不能包含换行或控制字符"}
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
			result, err = a.db.ExecContext(ctx, `INSERT INTO teachers(username,display_name,password_hash) VALUES(?,?,?) ON CONFLICT(username) DO NOTHING`, name, displayName, hash)
			notice = "账号已创建。请在对应期次指定负责人或添加助教。"
		} else {
			result, err = a.db.ExecContext(ctx, `UPDATE teachers SET password_hash=?,revision=revision+1 WHERE username=?`, hash, name)
			notice = "密码已重置，请通知教师重新登录。"
		}
	case "rename":
		result, err = a.db.ExecContext(ctx, `UPDATE teachers SET display_name=? WHERE username=?`, displayName, name)
		notice = "教师姓名已保存，登录账号不变。"
	case "disable":
		result, err = a.db.ExecContext(ctx, `UPDATE teachers SET enabled=0,revision=revision+1 WHERE username=?`, name)
		notice = "账号已停用，教师已退出登录。"
	case "enable":
		result, err = a.db.ExecContext(ctx, `UPDATE teachers SET enabled=1 WHERE username=?`, name)
		notice = "账号已启用，原有活动分工已恢复。"
	case "owner", "assistant", "remove":
		period, err := teamScope(form)
		if err != nil {
			return "", err
		}
		return a.changeTeamRole(ctx, period.Kind, period.ID, name, action)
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
