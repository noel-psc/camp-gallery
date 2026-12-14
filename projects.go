package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// An activity or campaign remains the owner of all existing student URLs and
// permissions. Titles are not identities, even when the school also matches.
const projectSchema = `CREATE TABLE IF NOT EXISTS projects(
 id INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT NOT NULL CHECK(kind IN ('individual','collaborative')),
 title TEXT NOT NULL, description TEXT NOT NULL DEFAULT '',task TEXT NOT NULL DEFAULT '', UNIQUE(id,kind));
 CREATE TABLE IF NOT EXISTS project_sessions(
 project_id INTEGER NOT NULL, session_no INTEGER NOT NULL CHECK(session_no>0),kind TEXT NOT NULL,activity_id INTEGER NOT NULL,
 school TEXT NOT NULL DEFAULT '',held_on TEXT NOT NULL DEFAULT '',capacity INTEGER NOT NULL DEFAULT 0 CHECK(capacity>=0),task TEXT NOT NULL DEFAULT '',
 PRIMARY KEY(kind,activity_id), UNIQUE(project_id,session_no), FOREIGN KEY(project_id,kind) REFERENCES projects(id,kind));
 ` + projectTriggers

const projectTriggers = `CREATE TRIGGER IF NOT EXISTS new_individual_project AFTER INSERT ON activities BEGIN
 INSERT INTO projects(kind,title) VALUES('individual',NEW.title);
 INSERT INTO project_sessions(project_id,session_no,kind,activity_id) VALUES(last_insert_rowid(),1,'individual',NEW.id); END;
 CREATE TRIGGER IF NOT EXISTS project_session_date AFTER UPDATE OF activity_date ON collaborative_sessions BEGIN
 UPDATE project_sessions SET held_on=NEW.activity_date WHERE kind='collaborative' AND activity_id=NEW.id; END;
 CREATE TRIGGER IF NOT EXISTS new_group_project AFTER INSERT ON collaborative_sessions BEGIN
 INSERT INTO projects(kind,title,description) VALUES('collaborative',NEW.title,NEW.intro);
 INSERT INTO project_sessions(project_id,session_no,kind,activity_id,held_on) VALUES(last_insert_rowid(),1,'collaborative',NEW.id,NEW.activity_date); END;`

// Project kind is a default. Only the pair (kind, activity_id) identifies the
// backing activity; IDs in the two activity tables can coincide.
func migrateSessionChoices(tx *sql.Tx, existing bool) error {
	var current bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('project_sessions') WHERE name='story_prompts')`).Scan(&current); err != nil || current {
		return err
	}
	_, err := tx.Exec(`DROP TRIGGER IF EXISTS new_individual_project;
 DROP TRIGGER IF EXISTS new_group_project;
 DROP TRIGGER IF EXISTS project_session_date;
 ALTER TABLE project_sessions RENAME TO old_project_sessions;
 CREATE TABLE project_sessions(
 project_id INTEGER NOT NULL REFERENCES projects(id),session_no INTEGER NOT NULL CHECK(session_no>0),
 kind TEXT NOT NULL CHECK(kind IN ('individual','collaborative')),activity_id INTEGER NOT NULL,
 school TEXT NOT NULL DEFAULT '',held_on TEXT NOT NULL DEFAULT '',capacity INTEGER NOT NULL DEFAULT 0 CHECK(capacity>=0),task TEXT NOT NULL DEFAULT '',
 story_prompts INTEGER NOT NULL DEFAULT 0 CHECK(story_prompts=0 OR (kind='individual' AND story_prompts=1)),
 PRIMARY KEY(kind,activity_id), UNIQUE(project_id,session_no));
 INSERT INTO project_sessions SELECT project_id,session_no,kind,activity_id,school,held_on,capacity,task,
   (? AND kind='individual' AND activity_id=1) FROM old_project_sessions;
 DROP TABLE old_project_sessions;`+projectTriggers, existing)
	return err
}

func migrateProjects(tx *sql.Tx) error {
	_, err := tx.Exec(projectSchema)
	if err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT kind,id,title,description,held_on FROM (
 SELECT 'individual' kind,id,title,'' description,'' held_on FROM activities UNION ALL
 SELECT 'collaborative',id,title,intro,activity_date FROM collaborative_sessions) x WHERE NOT EXISTS(SELECT 1 FROM project_sessions s WHERE s.kind=x.kind AND s.activity_id=x.id) ORDER BY kind,id`)
	if err != nil {
		return err
	}
	type oldSession struct {
		kind, title, description, date string
		id                             int64
	}
	var old []oldSession
	for rows.Next() {
		var s oldSession
		if err := rows.Scan(&s.kind, &s.id, &s.title, &s.description, &s.date); err != nil {
			rows.Close()
			return err
		}
		old = append(old, s)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	for _, s := range old {
		res, err := tx.Exec(`INSERT INTO projects(kind,title,description) VALUES(?,?,?)`, s.kind, s.title, s.description)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if _, err = tx.Exec(`INSERT INTO project_sessions(project_id,session_no,kind,activity_id,held_on) VALUES(?,1,?,?,?)`, id, s.kind, s.id, s.date); err != nil {
			return err
		}
	}
	return migrateProjectMaterials(tx)
}

type campProject struct {
	Course                         courseSettings
	ID                             int64
	Kind, Title, Description, Task string
	Sessions                       []projectSession
}
type projectSession struct {
	ID, Number, Capacity, Students, Works int64
	Kind, School, HeldOn, Title, Task     string
	Archived, StoryPrompts, CanManage     bool
}
type projectPage struct {
	Collaborative bool
	List          []campProject
	Current       *campProject
}

func (a *App) projectIndex(ctx context.Context, selected int64) (*projectPage, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT p.id,p.kind,p.title,p.description,p.task,coalesce(d.groups_count,4),coalesce(d.stations_count,5),coalesce(d.map_enabled,0),coalesce(d.historical,0),s.activity_id,s.session_no,s.school,s.held_on,s.capacity,s.task,
 coalesce(d.groups_only,1),coalesce(d.no_finale,1),coalesce(s.kind,''),coalesce(s.story_prompts,0),
 coalesce(i.title,h.title,''),coalesce(i.archived,h.archived,0),
 CASE s.kind WHEN 'individual' THEN (SELECT count(*) FROM students WHERE activity_id=i.id) ELSE (SELECT count(*) FROM session_students WHERE campaign_id=h.id) END,
 CASE s.kind WHEN 'individual' THEN (SELECT count(*) FROM works w JOIN students st ON st.id=w.student_id WHERE st.activity_id=i.id) ELSE (SELECT count(*) FROM group_assets WHERE campaign_id=h.id AND deleted_by_student=0) END
 FROM projects p LEFT JOIN project_sessions s ON s.project_id=p.id LEFT JOIN activities i ON s.kind='individual' AND i.id=s.activity_id LEFT JOIN collaborative_sessions h ON s.kind='collaborative' AND h.id=s.activity_id
 LEFT JOIN course_defaults d ON p.id=d.project_id
 WHERE ?=0 OR p.id=? ORDER BY p.id DESC,s.session_no DESC`, selected, selected)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	page := new(projectPage)
	for rows.Next() {
		var p campProject
		var s projectSession
		var id, no, capacity sql.NullInt64
		var school, date, task sql.NullString
		if err := rows.Scan(&p.ID, &p.Kind, &p.Title, &p.Description, &p.Task, &p.Course.Groups, &p.Course.Stations, &p.Course.Map, &p.Course.Historical, &id, &no, &school, &date, &capacity, &task, &p.Course.GroupsOnly, &p.Course.NoFinale, &s.Kind, &s.StoryPrompts, &s.Title, &s.Archived, &s.Students, &s.Works); err != nil {
			return nil, err
		}
		if staffRole(ctx, s.Kind, id.Int64) == "" {
			continue
		}
		n := len(page.List)
		if n == 0 || page.List[n-1].ID != p.ID {
			page.List = append(page.List, p)
			n++
		}
		if id.Valid {
			s.CanManage = staffCanManage(ctx, s.Kind, id.Int64)
			s.ID, s.Number, s.Capacity, s.School, s.HeldOn, s.Task = id.Int64, no.Int64, capacity.Int64, school.String, date.String, task.String
			entry := &page.List[n-1]
			entry.Sessions = append(entry.Sessions, s)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if selected != 0 {
		if len(page.List) == 0 {
			return nil, sql.ErrNoRows
		}
		page.Current = &page.List[0]
	}
	return page, nil
}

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
	page, err := a.projectIndex(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, 404, "没有找到项目")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	page.Collaborative = r.URL.Query().Get("kind") == "collaborative"
	a.render(w, r, "projects", Page{Title: "研学项目 · SWEET少年", ActiveNav: "projects", Projects: page}, 200)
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
	var kind, projectTitle, task string
	if id > 0 {
		if err := tx.QueryRowContext(ctx, `SELECT kind,title,task FROM projects WHERE id=?`, id).Scan(&kind, &projectTitle, &task); err != nil {
			return "", err
		}
	}
	if staffFrom(ctx) != nil && field("action") != "task" {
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
			defaults, err := projectCourse(ctx, tx, id)
			if err != nil {
				return "", err
			}
			course, err := readCourse(r.PostForm, defaults)
			if err != nil {
				return "", err
			}
			if err := saveCourse(ctx, tx, id, course); err != nil {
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
		if !staffCanManage(ctx, kind, activity) {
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
		capacity, numErr := strconv.Atoi(field("capacity"))
		if school == "" || utf8.RuneCountInString(school) > 80 || dateErr != nil || timeErr != nil || numErr != nil || capacity < 1 || capacity > 100000 {
			return invalid("请填写学校、举办日期、预计人数和上传截止时间")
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
			title = truncate(projectTitle, 60) + fmt.Sprintf(" · 第%d期", number)
		}
		if utf8.RuneCountInString(title) > 80 {
			return invalid("本期名称不能超过 80 字")
		}
		var course courseSettings
		if kind == "collaborative" && configID == 0 {
			defaults, err := projectCourse(ctx, tx, id)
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
		activity, err := seedProjectSession(ctx, tx, kind, title, date, deadline.Format(time.RFC3339), configID, copyID, a.now(), course)

		if err != nil {
			return "", err
		}
		if kind == "individual" && sourceKind == "collaborative" {
			if err := copyGroupStudents(ctx, tx, rosterID, activity); err != nil {
				return "", err
			}
		}
		// Legacy create routes always start a standalone project. Reassign this new,
		// uncommitted session before any upload or permission can reference it.
		var temporary int64
		if err := tx.QueryRowContext(ctx, `SELECT project_id FROM project_sessions WHERE kind=? AND activity_id=?`, kind, activity).Scan(&temporary); err != nil {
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
			return fmt.Sprintf("/admin/collaborative/students?campaign=%d&from_period=%d", activity, rosterPeriod), nil
		}
		return fmt.Sprintf("/admin/projects/%d", id), nil
	default:
		return invalid("请选择要执行的操作")
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	a.audit(r, "project", id, "保存研学项目", 0)
	return fmt.Sprintf("/admin/projects/%d", id), nil
}
func (p campProject) Summary() string {
	schools := map[string]bool{}
	var students, works int64
	for _, s := range p.Sessions {
		if s.School != "" {
			schools[s.School] = true
		}
		students += s.Students
		works += s.Works
	}
	return fmt.Sprintf("共 %d 期，已登记 %d 所学校，%d 人次，%d 件作品", len(p.Sessions), len(schools), students, works)
}
func (p campProject) Next() int64 {
	if len(p.Sessions) == 0 {
		return 1
	}
	return p.Sessions[0].Number + 1
}
