package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"

	"sweet-camp/internal/access"
	"sweet-camp/internal/project"
)

// The same numeric ID can refer to a personal and a group activity.
// Resolve the parent project from the authorized period, never from the URL of a different tab.
type periodNav struct {
	ProjectID, ID        int64
	Number               int
	Kind, Project, Title string
	School, HeldOn, Task string
}

func (a *App) periodNav(ctx context.Context, kind string, id int64) (*periodNav, error) {
	p := &periodNav{ID: id, Kind: kind}
	err := a.db.QueryRowContext(ctx, `SELECT p.id,p.title,s.session_no,s.school,s.held_on,s.task,coalesce(i.title,c.title)
		FROM project_sessions s JOIN projects p ON p.id=s.project_id
		LEFT JOIN activities i ON s.kind='individual' AND i.id=s.activity_id
		LEFT JOIN collaborative_sessions c ON s.kind='collaborative' AND c.id=s.activity_id
		WHERE s.kind=? AND s.activity_id=?`, kind, id).Scan(
		&p.ProjectID, &p.Project, &p.Number, &p.School, &p.HeldOn, &p.Task, &p.Title)
	if err != nil {
		return nil, err
	}
	// Only a custom session title adds information beside the project name and number.
	if p.Title == p.Project || p.Title == (project.Project{Title: p.Project, Kind: kind}).SessionTitle(int64(p.Number)) {
		p.Title = ""
	}
	return p, nil
}

func rosterURL(kind string, id int64) string {
	if kind == "collaborative" {
		return fmt.Sprintf("/admin/collaborative/students?campaign=%d", id)
	}
	return fmt.Sprintf("/admin?activity=%d", id)
}

// Previously bookmarked period links still open the selected class, including archived ones.
func (a *App) redirectPeriod(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	id, err := parseID(r.PathValue("id"))
	if err != nil || (kind != "individual" && kind != "collaborative") {
		a.fail(w, r, 404, "没有找到本期活动")
		return
	}
	if access.Role(r.Context(), kind, id) == "" {
		a.fail(w, r, 403, "你没有本期活动的权限")
		return
	}
	var exists int
	err = a.db.QueryRowContext(r.Context(), `SELECT 1 FROM project_sessions WHERE kind=? AND activity_id=?`, kind, id).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, 404, "没有找到本期活动")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	http.Redirect(w, r, rosterURL(kind, id), http.StatusSeeOther)
}
