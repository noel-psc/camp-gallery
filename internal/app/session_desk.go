package app

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"

	"sweet-camp/internal/access"
	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/individual"
)

func (e workbenchEntry) Kind() string {
	if e.Collaborative {
		return "collaborative"
	}
	return "individual"
}

type sessionDesk struct {
	workbenchEntry
	SharePath, Task, ExportState string
	Capacity, TeacherCount       int
	GroupsOnly, DefaultDisplay   bool
}

func (d sessionDesk) Unpublished() int { return d.GroupCount - d.GroupPublished }

func (a *App) sessionDesk(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	id, err := parseID(r.PathValue("id"))
	if err != nil || (kind != "individual" && kind != "collaborative") {
		a.fail(w, r, 404, "没有找到本期活动")
		return
	}
	ctx := r.Context()
	if access.Role(ctx, kind, id) == "" {
		a.fail(w, r, 403, "你没有本期活动的权限")
		return
	}
	d, err := a.loadSessionDesk(ctx, kind, id)
	if errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, 404, "没有找到本期活动")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	a.render(w, r, "session", Page{Title: d.Title + " · 本期工作台", ActiveNav: "session", Session: d, CanManage: d.CanManage}, 200)
}

func (a *App) loadSessionDesk(ctx context.Context, kind string, id int64) (*sessionDesk, error) {
	d := &sessionDesk{}
	d.CanManage = access.CanManage(ctx, kind, id)
	err := a.db.QueryRowContext(ctx, `SELECT s.project_id,s.session_no,p.title,s.school,s.held_on,s.task,s.capacity,
		(SELECT count(*) FROM teacher_roles r JOIN teachers t ON t.id=r.teacher_id WHERE t.enabled=1 AND r.kind=s.kind AND r.activity_id=s.activity_id)
		FROM project_sessions s JOIN projects p ON p.id=s.project_id WHERE s.kind=? AND s.activity_id=?`, kind, id).Scan(
		&d.ProjectID, &d.SessionNo, &d.ProjectTitle, &d.School, &d.HeldOn, &d.Task, &d.Capacity, &d.TeacherCount)
	if err != nil {
		return nil, err
	}
	if kind == "collaborative" {
		camp, err := collaborative.GetCampaignByID(ctx, a.db, id)
		if err != nil {
			return nil, err
		}
		counts, err := a.liveDashboard(ctx, id)
		if err != nil {
			return nil, err
		}
		d.Activity = individual.Activity{ID: id, Title: camp.Title, Archived: camp.Archived, Deadline: camp.Deadline, Students: counts.Students, Submitted: counts.Submitted, Works: counts.Works}
		d.Collaborative, d.GroupsOnly, d.HasFinale = true, camp.GroupsOnly, !camp.NoFinale
		d.GroupPublished, d.GroupCount, d.CampPublished = counts.GroupPublished, counts.GroupCount, counts.CampPublished
		d.SharePath = "/c/" + url.PathEscape(camp.ShareToken)
		d.DefaultDisplay = camp.IsDefault
	} else {
		d.Activity, err = individual.ActivityProgress(ctx, a.db, id)
		if err != nil {
			return nil, err
		}
	}
	d.Missing = d.Students - d.Submitted
	if d.CanManage {
		err = a.db.QueryRowContext(ctx, `SELECT state FROM jobs WHERE kind='export' AND teacher_id=? AND scope=? AND activity_id=? ORDER BY id DESC LIMIT 1`, exportRequester(ctx), kind, id).Scan(&d.ExportState)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	return d, nil
}
