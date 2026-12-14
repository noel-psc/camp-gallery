package app

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"sweet-camp/internal/access"
	"sweet-camp/internal/individual"
)

type workbenchEntry struct {
	ProjectID, SessionNo         int64
	ProjectTitle, School, HeldOn string
	individual.Activity
	Collaborative, IsDefault, CampPublished, HasFinale bool
	GroupPublished, GroupCount, Missing                int
	SharePath                                          string
	CanManage                                          bool
}

type workbenchSection struct {
	Status, Label string
	Entries       []workbenchEntry
}

type workbenchPage struct {
	Filter   string
	Sections []workbenchSection
	Total    int
}

func (a *App) workbench(w http.ResponseWriter, r *http.Request) {
	filter := r.URL.Query().Get("status")
	switch filter {
	case "", "active", "closed", "archived":
	default:
		a.fail(w, r, 400, "请选择全部、进行中、已截止或已归档")
		return
	}
	board, err := a.listWorkbench(r.Context(), a.now())
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if err := a.attachProjectPeriods(r.Context(), board); err != nil {
		a.internal(w, r, err)
		return
	}
	board.Filter = filter
	a.render(w, r, "workbench", Page{Title: "活动工作台 · SWEET少年", ActiveNav: "workbench", Workbench: board}, 200)
}

func (a *App) listWorkbench(ctx context.Context, now time.Time) (*workbenchPage, error) {
	const (
		active = iota
		closed
		archived
	)
	board := &workbenchPage{Sections: []workbenchSection{
		active:   {Status: "active", Label: "进行中"},
		closed:   {Status: "closed", Label: "已截止"},
		archived: {Status: "archived", Label: "已归档"},
	}}
	add := func(entry workbenchEntry) {
		kind := "individual"
		if entry.Collaborative {
			kind = "collaborative"
		}
		if access.Role(ctx, kind, entry.ID) == "" {
			return
		}
		entry.CanManage = access.CanManage(ctx, kind, entry.ID)
		section := &board.Sections[active]
		if entry.Archived {
			section = &board.Sections[archived]
		} else if !entry.Editable(now) {
			section = &board.Sections[closed]
		}
		entry.Missing = entry.Students - entry.Submitted
		section.Entries = append(section.Entries, entry)
		board.Total++
	}
	activities, err := individual.ListActivities(ctx, a.db)
	if err != nil {
		return nil, err
	}
	for _, activity := range activities {
		add(workbenchEntry{Activity: activity})
	}

	// Count every visible material, but only individual submissions (including
	// teacher uploads on someone's behalf) count towards student participation.
	rows, err := a.db.QueryContext(ctx, `SELECT c.id,c.title,c.deadline,c.archived,c.is_default,c.share_token,
		(SELECT count(*) FROM session_students WHERE campaign_id=c.id),
		coalesce(a.submitted,0),coalesce(a.works,0),
		(SELECT count(*) FROM session_groups WHERE campaign_id=c.id),
		(SELECT count(*) FROM session_showcases WHERE campaign_id=c.id AND scope='group' AND published_version_id IS NOT NULL),
		EXISTS (SELECT 1 FROM session_showcases WHERE campaign_id=c.id AND scope='camp' AND published_version_id IS NOT NULL),
		EXISTS (SELECT 1 FROM session_showcases WHERE campaign_id=c.id AND scope='camp')
		FROM collaborative_sessions c LEFT JOIN (
			SELECT campaign_id,count(DISTINCT CASE WHEN scope='student' THEN student_id END) AS submitted,count(*) AS works
			FROM group_assets WHERE deleted_by_student=0 GROUP BY campaign_id
		) a ON a.campaign_id=c.id ORDER BY c.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		entry := workbenchEntry{Collaborative: true}
		var share string
		if err := rows.Scan(&entry.ID, &entry.Title, &entry.Deadline, &entry.Archived, &entry.IsDefault, &share,
			&entry.Students, &entry.Submitted, &entry.Works, &entry.GroupCount, &entry.GroupPublished, &entry.CampPublished, &entry.HasFinale); err != nil {
			return nil, err
		}
		entry.SharePath = "/c/" + url.PathEscape(share)
		add(entry)
	}
	return board, rows.Err()
}

func (a *App) attachProjectPeriods(ctx context.Context, board *workbenchPage) error {
	visible := make(map[access.Scope]*workbenchEntry, board.Total)
	for _, section := range board.Sections {
		for i := range section.Entries {
			entry := &section.Entries[i]
			kind := "individual"
			if entry.Collaborative {
				kind = "collaborative"
			}
			visible[access.Scope{Kind: kind, ID: entry.ID}] = entry
		}
	}
	rows, err := a.db.QueryContext(ctx, `SELECT s.kind,s.activity_id,s.project_id,s.session_no,p.title,s.school,s.held_on FROM project_sessions s JOIN projects p ON p.id=s.project_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key access.Scope
		var id, number int64
		var title, school, heldOn string
		if err := rows.Scan(&key.Kind, &key.ID, &id, &number, &title, &school, &heldOn); err != nil {
			return err
		}
		if e := visible[key]; e != nil {
			e.ProjectID, e.SessionNo, e.ProjectTitle, e.School, e.HeldOn = id, number, title, school, heldOn
		}
	}
	return rows.Err()
}
