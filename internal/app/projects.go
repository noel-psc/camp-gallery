package app

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"sweet-camp/internal/access"
	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/project"
)

func (a *App) projects(w http.ResponseWriter, r *http.Request) {
	var id int64
	var err error
	if raw := r.PathValue("project"); raw != "" {
		id, err = parseID(raw)
		if err != nil {
			a.fail(w, r, 404, "没有找到项目")
			return
		}
	}
	if r.Method == http.MethodPost {
		if !a.parseForm(w, r) {
			return
		}
		next, err := a.saveProject(r, id)
		var invalid *uploadError
		if errors.As(err, &invalid) {
			a.fail(w, r, invalid.Code, invalid.Message)
			return
		}
		if errors.Is(err, sql.ErrNoRows) {
			a.fail(w, r, 404, "没有找到项目或指定期次")
			return
		}
		if err != nil {
			a.internal(w, r, err)
			return
		}
		http.Redirect(w, r, next, 303)
		return
	}
	var page *project.Index
	api := wantsJSON(r)
	if api {
		page, err = project.List(r.Context(), a.db, id)
	} else {
		query := r.URL.Query()
		form := ""
		switch {
		case id == 0 && query.Get("new") == "project", id != 0 && query.Get("edit") == "project":
			form = "project"
		case id != 0 && query.Get("new") == "session":
			form = "session"
		}
		if form != "" && access.From(r.Context()) != nil {
			a.fail(w, r, 403, "仅总管理员可管理项目")
			return
		}
		if id == 0 && form == "project" {
			page = &project.Index{Form: form, Collaborative: query.Get("kind") == "collaborative"}
		} else {
			page, err = project.Browse(r.Context(), a.db, id, form)
		}
	}
	if errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, 404, "没有找到项目")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if api {
		writeJSON(w, http.StatusOK, page.List)
		return
	}
	title := "研学项目"
	switch {
	case page.Form == "session":
		title = fmt.Sprintf("开设第%d期", page.Current.Next())
	case page.Form == "project" && page.Current != nil:
		title = "编辑项目"
	case page.Form == "project":
		title = "新建项目"
	case page.Current != nil:
		title = page.Current.Title
	}
	a.render(w, r, "projects", Page{Title: title, ActiveNav: "projects", Projects: page}, 200)
}

func (a *App) saveProject(r *http.Request, id int64) (string, error) {
	ctx := r.Context()
	field := func(key string) string { return strings.TrimSpace(r.PostForm.Get(key)) }
	invalid := func(msg string) (string, error) { return "", &uploadError{400, msg} }
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var current project.Project
	if id > 0 {
		if err := tx.QueryRowContext(ctx, `SELECT kind,title,task FROM projects WHERE id=?`, id).Scan(&current.Kind, &current.Title, &current.Task); err != nil {
			return "", err
		}
	}
	kind, task := current.Kind, current.Task
	if access.From(ctx) != nil && field("action") != "task" {
		return "", &uploadError{403, "仅总管理员可管理项目"}
	}
	switch field("action") {
	case "project":
		title, desc, defaultTask := field("title"), field("description"), field("task")
		if title == "" || utf8.RuneCountInString(title) > 80 || utf8.RuneCountInString(desc) > 4000 || utf8.RuneCountInString(defaultTask) > 2000 {
			return invalid("请检查项目名称、介绍和任务长度")
		}
		if id == 0 || field("kind") != "" {
			kind = field("kind")
			if kind != "individual" && kind != "collaborative" {
				return invalid("请选择项目类型")
			}
		}
		if id == 0 {
			result, err := tx.ExecContext(ctx, `INSERT INTO projects(kind,title,description,task) VALUES(?,?,?,?)`, kind, title, desc, defaultTask)
			if err != nil {
				return "", err
			}
			id, err = result.LastInsertId()
			if err != nil {
				return "", err
			}
		} else if _, err := tx.ExecContext(ctx, `UPDATE projects SET kind=?,title=?,description=?,task=? WHERE id=?`, kind, title, desc, defaultTask, id); err != nil {
			return "", err
		}
		if kind == "collaborative" {
			defaults, err := project.LoadCourse(ctx, tx, id)
			if err != nil {
				return "", err
			}
			course, err := readCourse(r.PostForm, defaults)
			if err != nil {
				return "", err
			}
			if err := project.SaveCourse(ctx, tx, id, course); err != nil {
				return "", err
			}
		}
	case "task":
		period, err := parseID(field("number"))
		if err != nil {
			return "", sql.ErrNoRows
		}
		var activity int64
		var archived bool
		if err := tx.QueryRowContext(ctx, `SELECT s.kind,s.activity_id,coalesce(i.archived,c.archived) FROM project_sessions s
 LEFT JOIN activities i ON s.kind='individual' AND i.id=s.activity_id
 LEFT JOIN collaborative_sessions c ON s.kind='collaborative' AND c.id=s.activity_id
 WHERE s.project_id=? AND s.session_no=?`, id, period).Scan(&kind, &activity, &archived); err != nil {
			return "", err
		}
		if !access.CanManage(ctx, kind, activity) {
			return "", &uploadError{403, "仅负责人可修改本期任务"}
		}
		if archived {
			return "", &uploadError{409, "本期已归档，不能修改任务"}
		}
		task = field("task")
		if utf8.RuneCountInString(task) > 2000 {
			return invalid("本期任务不能超过 2000 字")
		}
		if _, err = tx.ExecContext(ctx, `UPDATE project_sessions SET task=?,story_prompts=? WHERE project_id=? AND session_no=?`, task, kind == "individual" && field("story_prompts") == "1", id, period); err != nil {
			return "", err
		}
		if err := tx.Commit(); err != nil {
			return "", err
		}
		a.audit(r, kind, activity, "修改本期任务", id)
		return fmt.Sprintf("/admin/projects/%d#period-%d", id, period), nil
	case "session":
		if id == 0 {
			return invalid("请先选择研学项目")
		}
		school, date := field("school"), field("held_on")
		_, dateErr := time.Parse("2006-01-02", date)
		deadline, timeErr := parseDeadlineInput(field("deadline"))
		if school == "" || utf8.RuneCountInString(school) > 80 || dateErr != nil || timeErr != nil {
			return invalid("请填写参加学校、举办日期和上传截止时间")
		}
		var capacity int
		if raw := field("capacity"); raw != "" {
			capacity, err = strconv.Atoi(raw)
			if err != nil || capacity < 1 || capacity > 100000 {
				return invalid("预计人数可留空，填写时请输入 1 到 100000 之间的整数")
			}
		}
		var number int64
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(session_no),0)+1 FROM project_sessions WHERE project_id=?`, id).Scan(&number); err != nil {
			return "", err
		}
		if field("number") != strconv.FormatInt(number, 10) {
			return "", &uploadError{409, "已开设新一期，请刷新后核对期次"}
		}
		if selected := field("kind"); selected != "" {
			kind = selected
		}
		if kind != "individual" && kind != "collaborative" {
			return invalid("请选择本期征集方式")
		}
		var configID, rosterID, rosterPeriod int64
		var sourceKind string
		if raw := field("config_period"); raw != "" {
			period, err := parseID(raw)
			if err != nil {
				return invalid("请选择有效的课程来源")
			}
			if err := tx.QueryRowContext(ctx, `SELECT activity_id,task FROM project_sessions WHERE project_id=? AND session_no=? AND kind=?`, id, period, kind).Scan(&configID, &task); err != nil {
				return "", err
			}
		}
		if r.PostForm.Has("task") {
			task = field("task")
		}
		if utf8.RuneCountInString(task) > 2000 {
			return invalid("本期任务不能超过 2000 字")
		}
		if raw := field("roster_period"); raw != "" {
			rosterPeriod, err = parseID(raw)
			if err != nil {
				return invalid("请选择有效的名单来源")
			}
			if err := tx.QueryRowContext(ctx, `SELECT kind,activity_id FROM project_sessions WHERE project_id=? AND session_no=?`, id, rosterPeriod).Scan(&sourceKind, &rosterID); err != nil {
				return "", err
			}
		}
		title := field("title")
		if title == "" {
			current.Kind = kind
			title = current.SessionTitle(number)
		}
		if utf8.RuneCountInString(title) > 80 {
			return invalid("本期名称不能超过 80 字")
		}
		var course collaborative.Course
		if kind == "collaborative" && configID == 0 {
			defaults, err := project.LoadCourse(ctx, tx, id)
			if err != nil {
				return "", err
			}
			course, err = readCourse(r.PostForm, defaults)
			if err != nil {
				return "", err
			}
		}
		keepGroups := kind == "collaborative" && sourceKind == kind && field("copy_groups") == "1"
		if keepGroups {
			var highest int
			if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(g.group_no),0) FROM session_students s JOIN session_groups g ON g.id=s.group_id WHERE s.campaign_id=?`, rosterID).Scan(&highest); err != nil {
				return "", err
			}
			var groups int
			if configID != 0 {
				if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM session_groups WHERE campaign_id=?`, configID).Scan(&groups); err != nil {
					return "", err
				}
			} else {
				groups = course.Groups
			}
			keepGroups = highest <= groups
		}
		draft := kind == "collaborative" && rosterID != 0 && !keepGroups
		copyID := rosterID
		if draft || kind != sourceKind {
			copyID = 0
		}
		activity, err := project.SeedSession(ctx, tx, kind, title, date, deadline.Format(time.RFC3339), configID, copyID, a.now(), course)

		if err != nil {
			return "", err
		}
		if kind == "individual" && sourceKind == "collaborative" {
			if err := project.CopyGroupStudents(ctx, tx, rosterID, activity); err != nil {
				return "", err
			}
		}
		// Legacy create routes always start a standalone project. Reassign this new,
		// uncommitted session before any upload or permission can reference it.
		var temporary int64
		period := periodNav{Kind: kind, ID: activity}
		if err := tx.QueryRowContext(ctx, `SELECT s.project_id,coalesce(c.historical,0)
			FROM project_sessions s LEFT JOIN collaborative_sessions c ON s.kind='collaborative' AND c.id=s.activity_id
			WHERE s.kind=? AND s.activity_id=?`, kind, activity).Scan(&temporary, &period.Historical); err != nil {
			return "", err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE project_sessions SET project_id=?,session_no=?,school=?,held_on=?,capacity=?,task=?,story_prompts=? WHERE kind=? AND activity_id=?`, id, number, school, date, capacity, task, kind == "individual" && field("story_prompts") == "1", kind, activity); err != nil {
			return "", err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM projects WHERE id=?`, temporary); err != nil {
			return "", err
		}
		if err := tx.Commit(); err != nil {
			return "", err
		}
		a.audit(r, kind, activity, "开设新一期", id)
		if draft {
			return rosterURL(kind, activity) + fmt.Sprintf("&from_period=%d", rosterPeriod), nil
		}
		return period.ManagementURL(), nil
	default:
		return invalid("请选择要执行的操作")
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	a.audit(r, "project", id, "保存研学项目", 0)
	return fmt.Sprintf("/admin/projects/%d", id), nil
}
