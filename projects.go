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
 CREATE TRIGGER IF NOT EXISTS new_individual_project AFTER INSERT ON activities BEGIN
 INSERT INTO projects(kind,title) VALUES('individual',NEW.title);
 INSERT INTO project_sessions(project_id,session_no,kind,activity_id) VALUES(last_insert_rowid(),1,'individual',NEW.id); END;
 CREATE TRIGGER IF NOT EXISTS project_session_date AFTER UPDATE OF activity_date ON collaborative_sessions BEGIN
 UPDATE project_sessions SET held_on=NEW.activity_date WHERE kind='collaborative' AND activity_id=NEW.id; END;
 CREATE TRIGGER IF NOT EXISTS new_group_project AFTER INSERT ON collaborative_sessions BEGIN
 INSERT INTO projects(kind,title,description) VALUES('collaborative',NEW.title,NEW.intro);
 INSERT INTO project_sessions(project_id,session_no,kind,activity_id,held_on) VALUES(last_insert_rowid(),1,'collaborative',NEW.id,NEW.activity_date); END;`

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
	School, HeldOn, Title, Task           string
	Archived                              bool
}
type projectPage struct {
	Collaborative bool
	List          []campProject
	Current       *campProject
}

func (a *App) projectIndex(ctx context.Context, selected int64) (*projectPage, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT p.id,p.kind,p.title,p.description,p.task,coalesce(d.groups_count,4),coalesce(d.stations_count,5),coalesce(d.map_enabled,0),coalesce(d.historical,0),s.activity_id,s.session_no,s.school,s.held_on,s.capacity,s.task,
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
		if err := rows.Scan(&p.ID, &p.Kind, &p.Title, &p.Description, &p.Task, &p.Course.Groups, &p.Course.Stations, &p.Course.Map, &p.Course.Historical, &id, &no, &school, &date, &capacity, &task, &s.Title, &s.Archived, &s.Students, &s.Works); err != nil {
			return nil, err
		}
		if staffRole(ctx, p.Kind, id.Int64) == "" {
			continue
		}
		n := len(page.List)
		if n == 0 || page.List[n-1].ID != p.ID {
			page.List = append(page.List, p)
			n++
		}
		if id.Valid {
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
		if staffFrom(r.Context()) != nil {
			a.fail(w, r, 403, "仅总管理员可管理项目和开设新一期")
			return
		}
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
		http.Redirect(w, r, fmt.Sprintf("/admin/projects/%d", next), 303)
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

func (a *App) saveProject(r *http.Request, id int64) (int64, error) {
	ctx := r.Context()
	field := func(key string) string { return strings.TrimSpace(r.PostForm.Get(key)) }
	invalid := func(msg string) (int64, error) { return 0, &uploadError{400, msg} }
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var kind, projectTitle, task string
	if id > 0 {
		if err := tx.QueryRowContext(ctx, `SELECT kind,title,task FROM projects WHERE id=?`, id).Scan(&kind, &projectTitle, &task); err != nil {
			return 0, err
		}
	}
	switch field("action") {
	case "project":
		title, desc, defaultTask := field("title"), field("description"), field("task")
		if title == "" || utf8.RuneCountInString(title) > 80 || utf8.RuneCountInString(desc) > 4000 || utf8.RuneCountInString(defaultTask) > 2000 {
			return invalid("请检查项目名称、介绍和任务长度")
		}
		if id == 0 {
			kind = field("kind")
			if kind != "individual" && kind != "collaborative" {
				return invalid("请选择项目类型")
			}
			result, err := tx.ExecContext(ctx, `INSERT INTO projects(kind,title,description,task) VALUES(?,?,?,?)`, kind, title, desc, defaultTask)
			if err != nil {
				return 0, err
			}
			id, err = result.LastInsertId()
			if err != nil {
				return 0, err
			}
		} else if _, err := tx.ExecContext(ctx, `UPDATE projects SET title=?,description=?,task=? WHERE id=?`, title, desc, defaultTask, id); err != nil {
			return 0, err
		}
		if kind == "collaborative" {
			defaults, err := projectCourse(ctx, tx, id)
			if err != nil {
				return 0, err
			}
			course, err := readCourse(r.PostForm, defaults)
			if err != nil {
				return 0, err
			}
			if err := saveCourse(ctx, tx, id, course); err != nil {
				return 0, err
			}
		}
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
			return 0, err
		}
		if field("number") != strconv.FormatInt(number, 10) {
			return 0, &uploadError{409, "已开设新一期，请刷新后核对期次"}
		}
		var configID, rosterID int64
		for key, dest := range map[string]*int64{"config_id": &configID, "roster_id": &rosterID} {
			raw := field(key)
			if raw == "" {
				continue
			}
			source, err := parseID(raw)
			if err != nil {
				return invalid("请选择有效的往期来源")
			}
			var snapshot string
			if err := tx.QueryRowContext(ctx, `SELECT task FROM project_sessions WHERE project_id=? AND activity_id=?`, id, source).Scan(&snapshot); err != nil {
				return 0, err
			}
			*dest = source
			if key == "config_id" {
				task = snapshot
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
				return 0, err
			}
			course, err = readCourse(r.PostForm, defaults)
			if err != nil {
				return 0, err
			}
		}
		activity, err := seedProjectSession(ctx, tx, kind, title, date, deadline.Format(time.RFC3339), configID, rosterID, a.now(), course)
		if errors.Is(err, errCollaborativeRosterGroups) {
			return invalid("往期名单中有小组超出本期范围，请增加小组数或单独导入名单")
		}
		if err != nil {
			return 0, err
		}
		// Legacy create routes always start a standalone project. Reassign this new,
		// uncommitted session before any upload or permission can reference it.
		var temporary int64
		if err := tx.QueryRowContext(ctx, `SELECT project_id FROM project_sessions WHERE kind=? AND activity_id=?`, kind, activity).Scan(&temporary); err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE project_sessions SET project_id=?,session_no=?,school=?,held_on=?,capacity=?,task=? WHERE kind=? AND activity_id=?`, id, number, school, date, capacity, task, kind, activity); err != nil {
			return 0, err
		}
		if err := copySessionPage(ctx, tx, id, kind, activity, field("page_source")); err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM projects WHERE id=?`, temporary); err != nil {
			return 0, err
		}
		if err := tx.Commit(); err != nil {
			return 0, err
		}
		a.audit(r, kind, activity, "开设新一期", id)
		return id, nil
	default:
		return invalid("请选择要执行的操作")
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	a.audit(r, "project", id, "保存研学项目", 0)
	return id, nil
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
func (a *App) sessionTask(ctx context.Context, kind string, id int64) (string, error) {
	var task string
	err := a.db.QueryRowContext(ctx, `SELECT task FROM project_sessions WHERE kind=? AND activity_id=?`, kind, id).Scan(&task)
	return task, err
}
