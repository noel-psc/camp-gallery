package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"

	"sweet-camp/internal/access"
	"sweet-camp/internal/individual"
	"sweet-camp/internal/project"
)

// The same numeric ID can refer to a personal and a group activity.
// Resolve the parent project from the authorized period, never from the URL of a different tab.
type periodNav struct {
	ProjectID, ID            int64
	Number                   int
	Kind, Project, Title     string
	School, HeldOn, Task     string
	Description              string
	StoryPrompts, Historical bool
}

func (a *App) periodNav(ctx context.Context, kind string, id int64) (*periodNav, error) {
	p := &periodNav{ID: id, Kind: kind}
	err := a.db.QueryRowContext(ctx, `SELECT p.id,p.title,s.session_no,s.school,s.held_on,s.task,coalesce(i.title,c.title),p.description,s.story_prompts,coalesce(c.historical,0)
		FROM project_sessions s JOIN projects p ON p.id=s.project_id
		LEFT JOIN activities i ON s.kind='individual' AND i.id=s.activity_id
		LEFT JOIN collaborative_sessions c ON s.kind='collaborative' AND c.id=s.activity_id
		WHERE s.kind=? AND s.activity_id=?`, kind, id).Scan(
		&p.ProjectID, &p.Project, &p.Number, &p.School, &p.HeldOn, &p.Task, &p.Title, &p.Description, &p.StoryPrompts, &p.Historical)
	if err != nil {
		return nil, err
	}
	// Only a custom session title adds information beside the project name and number.
	if p.Title == p.Project || p.Title == (project.Project{Title: p.Project, Kind: kind}).SessionTitle(int64(p.Number)) {
		p.Title = ""
	}
	return p, nil
}

func courseURL(kind string, id int64) string {
	return fmt.Sprintf("/admin/sessions/%s/%d", kind, id)
}

func (p periodNav) ManagementURL() string {
	if p.Historical {
		return fmt.Sprintf("/admin/collaborative/inbox?campaign=%d", p.ID)
	}
	return rosterURL(p.Kind, p.ID)
}

func rosterURL(kind string, id int64) string {
	if kind == "collaborative" {
		return fmt.Sprintf("/admin/collaborative/students?campaign=%d", id)
	}
	return fmt.Sprintf("/admin?activity=%d", id)
}

// A course can be projected in class. Do not load the roster or any private works.
func (a *App) individualCourse(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("courseID"))
	if err != nil {
		a.fail(w, r, 404, "没有找到本期活动")
		return
	}
	if access.Role(r.Context(), "individual", id) == "" {
		a.fail(w, r, 403, "你没有本期活动的权限")
		return
	}
	activity, err := individual.GetActivity(r.Context(), a.db, id)
	if errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, 404, "没有找到本期活动")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	a.render(w, r, "course", Page{Title: activity.Title, Activity: activity, ActiveNav: "course"}, 200)
}
