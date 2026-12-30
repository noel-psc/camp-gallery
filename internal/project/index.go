package project

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"sweet-camp/internal/access"
	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/textutil"
)

type Project struct {
	Course                         collaborative.Course
	ID                             int64
	Kind, Title, Description, Task string
	Sessions                       []Session
}
type Session struct {
	ID, Number, Capacity, Students, Works int64
	Kind, School, HeldOn, Title, Task     string
	Archived, StoryPrompts, CanManage     bool
	Historical                            bool
}

func (s Session) ManagementURL() string {
	if s.Kind == "collaborative" {
		if s.Historical {
			return fmt.Sprintf("/admin/collaborative/inbox?campaign=%d", s.ID)
		}
		return fmt.Sprintf("/admin/collaborative/students?campaign=%d", s.ID)
	}
	return fmt.Sprintf("/admin?activity=%d", s.ID)
}

func (s Session) WorksURL() string {
	if s.Kind == "collaborative" {
		return fmt.Sprintf("/admin/collaborative/inbox?campaign=%d", s.ID)
	}
	return fmt.Sprintf("/admin?activity=%d&view=works", s.ID)
}
type Index struct {
	Collaborative bool
	List          []Project
	Current       *Project
	Form          string
}

func List(ctx context.Context, db *sql.DB, selected int64) (*Index, error) {
	return list(ctx, db, selected, "", true)
}

// Browse needs roster sizes only when choosing a list to copy. Work totals
// belong to the JSON inventory, never the teacher's project picker.
func Browse(ctx context.Context, db *sql.DB, selected int64, form string) (*Index, error) {
	return list(ctx, db, selected, form, false)
}

func list(ctx context.Context, db *sql.DB, selected int64, form string, inventory bool) (*Index, error) {
	rows, err := db.QueryContext(ctx, `SELECT p.id,p.kind,p.title,p.description,p.task,coalesce(d.groups_count,4),coalesce(d.stations_count,5),coalesce(d.map_enabled,0),coalesce(d.historical,0),s.activity_id,s.session_no,s.school,s.held_on,s.capacity,s.task,
 coalesce(d.groups_only,1),coalesce(d.no_finale,1),coalesce(s.kind,''),coalesce(s.story_prompts,0),
 coalesce(i.title,h.title,''),coalesce(i.archived,h.archived,0),coalesce(h.historical,0),
 CASE WHEN NOT ? THEN 0 WHEN s.kind='individual' THEN (SELECT count(*) FROM students WHERE activity_id=i.id) ELSE (SELECT count(*) FROM session_students WHERE campaign_id=h.id) END,
 CASE WHEN NOT ? THEN 0 WHEN s.kind='individual' THEN (SELECT count(*) FROM works w JOIN students st ON st.id=w.student_id WHERE st.activity_id=i.id) ELSE (SELECT count(*) FROM group_assets WHERE campaign_id=h.id AND deleted_by_student=0) END
 FROM projects p LEFT JOIN project_sessions s ON s.project_id=p.id LEFT JOIN activities i ON s.kind='individual' AND i.id=s.activity_id LEFT JOIN collaborative_sessions h ON s.kind='collaborative' AND h.id=s.activity_id
 LEFT JOIN course_defaults d ON p.id=d.project_id
 WHERE ?=0 OR p.id=? ORDER BY p.id DESC,s.session_no DESC`, inventory || form == "session", inventory, selected, selected)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	page := &Index{Form: form}
	for rows.Next() {
		var p Project
		var s Session
		var id, no, capacity sql.NullInt64
		var school, date, task sql.NullString
		if err := rows.Scan(&p.ID, &p.Kind, &p.Title, &p.Description, &p.Task, &p.Course.Groups, &p.Course.Stations, &p.Course.Map, &p.Course.Historical, &id, &no, &school, &date, &capacity, &task, &p.Course.GroupsOnly, &p.Course.NoFinale, &s.Kind, &s.StoryPrompts, &s.Title, &s.Archived, &s.Historical, &s.Students, &s.Works); err != nil {
			return nil, err
		}
		if access.Role(ctx, s.Kind, id.Int64) == "" {
			continue
		}
		n := len(page.List)
		if n == 0 || page.List[n-1].ID != p.ID {
			page.List = append(page.List, p)
			n++
		}
		if id.Valid {
			s.CanManage = access.CanManage(ctx, s.Kind, id.Int64)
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

// The march theme is printed verbatim. The period is already shown by the
// project list and session picker, separately from the public title.
func (p Project) SessionTitle(number int64) string {
	if p.Kind == "collaborative" && p.Title == collaborative.MarchTitle {
		return p.Title
	}
	return textutil.Truncate(p.Title, 60) + fmt.Sprintf(" · 第%d期", number)
}

func (p Project) IconAsset() string {
	if p.Title == "一纸千年" {
		return "paper-lesson.svg"
	}
	if p.Course.Historical || p.Title == collaborative.MarchTitle {
		return "march-hills.svg"
	}
	return ""
}

func (p Project) IconMonogram() string {
	trimmed := strings.TrimSpace(p.Title)
	if trimmed == "" {
		return "研"
	}
	for _, r := range trimmed {
		return string(r)
	}
	return "研"
}

func (p Project) Next() int64 {
	if len(p.Sessions) == 0 {
		return 1
	}
	return p.Sessions[0].Number + 1
}
