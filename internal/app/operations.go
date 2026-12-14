package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"sweet-camp/internal/access"
	"sweet-camp/internal/individual"
	"sweet-camp/internal/session"
)

type operationRow struct {
	ID, ActivityID, ResourceID               int64
	Actor, Scope, Label, State, Detail, When string
	Attempts                                 int
}
type operationsPage struct {
	Tab, Next string
	Rows      []operationRow
}

// Actions are server-defined labels. Never persist request URLs, form data or filenames.
func (a *App) audit(r *http.Request, scope string, activityID int64, action string, resourceID int64) {
	var teacher int64
	if s := access.From(r.Context()); s != nil {
		teacher = s.ID
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 3*time.Second)
	defer cancel()
	if _, err := a.db.ExecContext(ctx, `INSERT INTO audit_events(teacher_id,scope,activity_id,action,resource_id) VALUES(?,?,?,?,?)`, teacher, scope, activityID, action, resourceID); err != nil {
		a.logger.Error("audit record failed", "action", action, "error", err)
	}
}

// Individual submissions use the student's public form even when a teacher helps.
func (a *App) auditIndividualHelp(r *http.Request, child individual.Student, action string) {
	if _, err := r.Cookie("camp_admin"); err != nil {
		return
	}
	if teacher, err := a.currentTeacher(r); err == nil && teacher != nil {
		r = access.WithStaff(r, teacher)
		if access.Role(r.Context(), "individual", child.ActivityID) == "" {
			return
		}
	} else if !a.isAdmin(r) {
		return
	}
	a.audit(r, "individual", child.ActivityID, action, child.ID)
}
func (a *App) auditTeam(r *http.Request) {
	action := r.PostForm.Get("action")
	label := map[string]string{
		"create": "创建账号", "rename": "修改教师姓名", "enable": "启用账号", "disable": "停用账号",
		"reset": "重置教师密码", "owner": "指定负责人", "assistant": "添加助教", "remove": "移除教师分工",
	}[action]
	scope, period := "team", int64(0)
	if action == "owner" || action == "assistant" || action == "remove" {
		scope = r.PostForm.Get("kind")
		period, _ = parseID(r.PostForm.Get("activity_id"))
	}
	var id int64
	if err := a.db.QueryRow("SELECT id FROM teachers WHERE username=?", strings.TrimSpace(r.PostForm.Get("username"))).Scan(&id); err != nil {
		a.logger.Error("audit teacher lookup", "error", err)
		return
	}
	a.audit(r, scope, period, label, id)
}
func (a *App) operations(w http.ResponseWriter, r *http.Request) {
	if access.From(r.Context()) != nil {
		a.fail(w, r, 403, "只有总管理员可以查看全站记录")
		return
	}
	page := &operationsPage{Tab: r.URL.Query().Get("tab")}
	before := int64(1<<63 - 1)
	if raw := r.URL.Query().Get("before"); raw != "" {
		var err error
		before, err = parseID(raw)
		if err != nil {
			a.fail(w, r, 400, "页码无效")
			return
		}
	}
	const maxRows = 40
	var query string
	switch page.Tab {
	case "audit":
		query = `SELECT e.id,e.scope,e.activity_id,e.resource_id,coalesce(t.username,'总管理员'),e.action,'','',0,e.created_at FROM audit_events e LEFT JOIN teachers t ON t.id=e.teacher_id WHERE e.id<?`
	case "", "failed", "active":
		query = `SELECT e.id,e.scope,e.activity_id,e.resource_id,coalesce(t.username,CASE WHEN e.kind='preview' THEN '系统' ELSE '总管理员' END),CASE WHEN e.kind='preview' THEN '图片预览' ELSE '打包作品' END,e.state,e.last_error,e.attempts,e.updated_at FROM jobs e LEFT JOIN teachers t ON t.id=e.teacher_id WHERE e.id<?`
		if page.Tab == "failed" {
			query += ` AND e.state='failed'`
		}
		if page.Tab == "active" {
			query += ` AND e.state IN ('queued','running')`
		}
	default:
		a.fail(w, r, 400, "无效的任务筛选")
		return
	}
	rows, err := a.db.QueryContext(r.Context(), query+" ORDER BY e.id DESC LIMIT ?", before, maxRows+1)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		if len(page.Rows) == maxRows {
			page.Next = "/admin/operations?tab=" + page.Tab + "&before=" + strconv.FormatInt(page.Rows[maxRows-1].ID, 10)
			break
		}
		var item operationRow
		var stamp int64
		if err = rows.Scan(&item.ID, &item.Scope, &item.ActivityID, &item.ResourceID, &item.Actor, &item.Label, &item.State, &item.Detail, &item.Attempts, &stamp); err != nil {
			a.internal(w, r, err)
			return
		}
		item.When = time.Unix(stamp, 0).In(session.Shanghai).Format("2006-01-02 15:04:05")
		page.Rows = append(page.Rows, item)
	}
	if err = rows.Err(); err != nil {
		a.internal(w, r, err)
		return
	}
	rows.Close()
	a.render(w, r, "operations", Page{Title: "任务与记录", ActiveNav: "operations", Operations: page}, 200)
}
func (a *App) retryJob(w http.ResponseWriter, r *http.Request) {
	if access.From(r.Context()) != nil {
		a.fail(w, r, 403, "只有总管理员可以重试后台任务")
		return
	}
	if !a.parseForm(w, r) {
		return
	}
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		a.fail(w, r, 400, "任务编号无效")
		return
	}
	var scope string
	var period int64
	err = a.db.QueryRowContext(r.Context(), `UPDATE jobs SET state='queued',attempts=0,available_at=unixepoch(),updated_at=unixepoch(),last_error='' WHERE id=? AND state='failed' RETURNING scope,activity_id`, id).Scan(&scope, &period)
	if errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, 409, "任务不存在或已不在失败列表，请刷新")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	a.audit(r, scope, period, "重试后台任务", id)
	a.worker.Wake()
	http.Redirect(w, r, "/admin/operations?notice="+url.QueryEscape(fmt.Sprintf("任务 #%d 已重新排队", id)), 303)
}
