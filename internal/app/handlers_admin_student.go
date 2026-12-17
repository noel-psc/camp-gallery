package app

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"sweet-camp/internal/access"
	"sweet-camp/internal/individual"
	"sweet-camp/internal/roster"
)

func (a *App) manageStudent(w http.ResponseWriter, r *http.Request) {
	child, err := individual.GetStudent(r.Context(), a.db, r.PathValue("token"))
	if errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, 404, "学生不存在")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if !access.CanManage(r.Context(), "individual", child.ActivityID) {
		a.fail(w, r, 403, "无权管理该学生")
		return
	}
	activity, err := individual.GetActivity(r.Context(), a.db, child.ActivityID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	page := Page{Title: "学生信息 · " + activity.Title, ActiveNav: "students", Student: child, Activity: activity, CanManage: true}
	if r.Method == http.MethodGet {
		a.render(w, r, "student", page, 200)
		return
	}
	if !a.parseForm(w, r) {
		return
	}
	if activity.Archived {
		a.fail(w, r, http.StatusForbidden, "本期已归档，恢复后才能修改名单")
		return
	}
	showError := func(message string) { page.Error = message; a.render(w, r, "student", page, 400) }
	notice := "学生信息已保存，原二维码和作品保持不变"
	action := r.FormValue("action")
	if action == "delete" {
		if r.FormValue("confirm_delete") != "yes" {
			showError("请确认删除学生及其全部作品")
			return
		}
		tx, err := a.db.BeginTx(r.Context(), nil)
		if err != nil {
			a.internal(w, r, err)
			return
		}
		defer tx.Rollback()
		var archived bool
		err = tx.QueryRowContext(r.Context(), `SELECT a.archived FROM students s JOIN activities a ON a.id=s.activity_id WHERE s.id=? AND s.token=?`, child.ID, child.Token).Scan(&archived)
		if errors.Is(err, sql.ErrNoRows) {
			a.fail(w, r, 404, "学生不存在")
			return
		}
		if err != nil {
			a.internal(w, r, err)
			return
		}
		if archived {
			a.fail(w, r, http.StatusForbidden, "本期已归档，恢复后才能修改名单")
			return
		}
		rows, err := tx.QueryContext(r.Context(), "SELECT filename,preview_filename FROM works WHERE student_id=?", child.ID)
		if err != nil {
			a.internal(w, r, err)
			return
		}
		var files [][2]string
		for rows.Next() {
			var file, preview string
			if err = rows.Scan(&file, &preview); err != nil {
				rows.Close()
				a.internal(w, r, err)
				return
			}
			files = append(files, [2]string{file, preview})
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			a.internal(w, r, err)
			return
		}
		for _, query := range []string{"DELETE FROM upload_batches WHERE student_id=?", "DELETE FROM works WHERE student_id=?", "DELETE FROM students WHERE id=?"} {
			if _, err = tx.ExecContext(r.Context(), query, child.ID); err != nil {
				a.internal(w, r, err)
				return
			}
		}
		if err = tx.Commit(); err != nil {
			a.internal(w, r, err)
			return
		}
		a.removeWorkFilesIfUnreferenced("individual", child.ActivityID, files...)
		notice = "学生及其作品已删除，原二维码已失效"
	} else if action == "save" {
		page.Student.ClassName = strings.TrimSpace(r.FormValue("class_name"))
		page.Student.Name = strings.Join(strings.Fields(r.FormValue("name")), " ")
		page.Student.StudentNumber = strings.TrimSpace(r.FormValue("student_number"))
		if n := len([]rune(page.Student.ClassName)); n < 1 || n > 80 {
			showError("班级须为 1–80 个字")
			return
		}
		if n := len([]rune(page.Student.Name)); n < 1 || n > 80 {
			showError("姓名须为 1–80 个字")
			return
		}
		if !roster.ValidNumber(page.Student.StudentNumber) {
			showError("学号须为 1–32 位字母、数字或连字符")
			return
		}
		result, err := a.db.ExecContext(r.Context(), `UPDATE students SET class_name=?,name=?,student_number=?
			WHERE id=? AND token=? AND EXISTS (SELECT 1 FROM activities WHERE id=students.activity_id AND archived=0)`,
			page.Student.ClassName, page.Student.Name, page.Student.StudentNumber, child.ID, child.Token)
		if err != nil {
			if strings.Contains(err.Error(), "UNIQUE constraint failed") {
				showError("本期该班已有相同学号，请核对后保存")
				return
			}
			a.internal(w, r, err)
			return
		}
		if n, _ := result.RowsAffected(); n == 0 {
			a.fail(w, r, http.StatusConflict, "名单或活动状态有变，请返回名单核对")
			return
		}
	} else {
		showError("无效操作")
		return
	}
	a.live.rosterChanged(child.ActivityID)
	a.audit(r, "individual", child.ActivityID, map[string]string{"delete": "删除学生与作品", "save": "修改学生"}[action], child.ID)
	http.Redirect(w, r, fmt.Sprintf("/admin?activity=%d&notice=%s", child.ActivityID, url.QueryEscape(notice)), 303)
}
