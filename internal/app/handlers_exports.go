package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"

	"sweet-camp/internal/access"
	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/export"
	"sweet-camp/internal/individual"
	"sweet-camp/internal/jobs"
	"sweet-camp/internal/session"
)

func (a *App) registerExports() {
	a.mux.HandleFunc("GET /admin/exports", a.adminOnly(a.exportCenter))
	a.mux.HandleFunc("POST /admin/exports", a.adminOnly(a.requestExport))
	a.mux.HandleFunc("GET /admin/exports/{id}", a.adminOnly(a.downloadExport))
	a.cleanExports(context.Background())
}

func exportRequester(ctx context.Context) int64 {
	if staff := access.From(ctx); staff != nil {
		return staff.ID
	}
	return 0
}

var errExportRate = errors.New("申请导出过于频繁，请一分钟后再试")

// A second click while the same ZIP is queued or running goes straight to
// that request. Keep the check and insert together on the SQLite connection.
func (a *App) submitExport(ctx context.Context, j jobs.Job) (id int64, created bool, err error) {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	err = tx.QueryRowContext(ctx, `SELECT id FROM jobs WHERE kind='export' AND scope=? AND activity_id=?
 AND teacher_id=? AND state IN ('queued','running') ORDER BY id DESC LIMIT 1`, j.Scope, j.ActivityID, j.TeacherID).Scan(&id)
	if err == nil {
		return id, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
	var recent int
	err = tx.QueryRowContext(ctx, `SELECT count(*) FROM jobs WHERE kind='export' AND teacher_id=? AND created_at>?`,
		j.TeacherID, a.now().Add(-time.Minute).Unix()).Scan(&recent)
	if err != nil {
		return 0, false, err
	}
	if recent >= 6 {
		return 0, false, errExportRate
	}
	id, err = jobs.Enqueue(ctx, tx, j)
	if err != nil {
		return 0, false, err
	}
	return id, true, tx.Commit()
}

func (a *App) requestExport(w http.ResponseWriter, r *http.Request) {
	if !a.parseForm(w, r) {
		return
	}
	query := r.URL.Query()
	if len(query["activity"])+len(query["campaign"]) != 1 {
		a.fail(w, r, 400, "请选择一期活动")
		return
	}
	scope, raw := "individual", query.Get("activity")
	if query.Has("campaign") {
		scope, raw = "collaborative", query.Get("campaign")
	}
	id, err := parseID(raw)
	if err != nil {
		a.fail(w, r, 400, "活动编号无效")
		return
	}
	ctx := r.Context()
	if !access.CanManage(ctx, scope, id) {
		a.fail(w, r, 403, "仅负责人可导出本期资料")
		return
	}
	if scope == "collaborative" {
		_, err = collaborative.GetCampaignByID(ctx, a.db, id)
	} else {
		_, err = individual.GetActivity(ctx, a.db, id)
	}
	if errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, 404, "所选活动不存在")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	jobID, created, err := a.submitExport(ctx, jobs.Job{Kind: "export", Scope: scope, ActivityID: id, TeacherID: exportRequester(ctx)})
	if errors.Is(err, errExportRate) {
		w.Header().Set("Retry-After", "60")
		a.fail(w, r, 429, err.Error())
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if created {
		a.worker.Wake()
		a.audit(r, scope, id, "申请导出资料", jobID)
	}
	if r.PostForm.Get("from") == "desk" {
		http.Redirect(w, r, fmt.Sprintf("/admin/sessions/%s/%d#desk-export", scope, id), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/admin/exports#export-%d", jobID), http.StatusSeeOther)
}

type exportsPage struct {
	Entries []exportEntry
	Pending bool
}

type exportEntry struct {
	ID, ActivityID      int64
	Scope, Title, State string
	Created, Expires    string
	Size                string
	created, updated    int64
	object              string
	size                int64
}

func (e *exportEntry) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&e.ID, &e.Scope, &e.ActivityID, &e.Title, &e.State, &e.created, &e.updated, &e.object, &e.size)
}

// Both the listing and file lookup are private to the requester. Even when
// two periods have the same numeric ID, only the original scope can match.
const exportQuery = `SELECT j.id,j.scope,j.activity_id,COALESCE(a.title,c.title),j.state,j.created_at,j.updated_at,
 COALESCE(o.filename,''),COALESCE(o.size_bytes,0)
 FROM jobs j LEFT JOIN activities a ON j.scope='individual' AND a.id=j.activity_id
 LEFT JOIN collaborative_sessions c ON j.scope='collaborative' AND c.id=j.activity_id
 LEFT JOIN export_objects o ON o.job_id=j.id AND o.size_bytes IS NOT NULL
 WHERE j.kind='export' AND j.teacher_id=? AND (a.id IS NOT NULL OR c.id IS NOT NULL)`

func (e exportEntry) Pending() bool { return e.State == "queued" || e.State == "running" }

func (a *App) prepareExport(e *exportEntry, now time.Time) error {
	const layout = "01月02日 15:04"
	e.Created = time.Unix(e.created, 0).In(session.Shanghai).Format(layout)
	if e.State != "done" {
		return nil
	}
	expires := time.Unix(e.updated, 0).Add(exportLifetime)
	if !expires.After(now) {
		e.State = "expired"
		return nil
	}
	if e.object == "" {
		info, err := os.Stat(a.exportPath(e.ID))
		if os.IsNotExist(err) {
			e.State = "missing"
			return nil
		}
		if err != nil {
			return err
		}
		e.size = info.Size()
	} else if a.objects == nil {
		e.State = "missing"
		return nil
	}
	e.Expires = expires.In(session.Shanghai).Format(layout)
	if e.size < 1<<20 {
		e.Size = fmt.Sprintf("%.1f KB", float64(e.size)/1024)
	} else {
		e.Size = humanBytes(e.size)
	}
	return nil
}

func (a *App) listExports(ctx context.Context) (*exportsPage, error) {
	now := a.now()
	rows, err := a.db.QueryContext(ctx, exportQuery+` AND (j.state IN ('queued','running') OR j.updated_at>?) ORDER BY j.id DESC`,
		exportRequester(ctx), now.Add(-2*exportLifetime).Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	page := &exportsPage{}
	for rows.Next() {
		var e exportEntry
		if err := e.scan(rows); err != nil {
			return nil, err
		}
		if !access.CanManage(ctx, e.Scope, e.ActivityID) {
			continue
		}
		page.Pending = page.Pending || e.Pending()
		page.Entries = append(page.Entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// File metadata is not needed while holding the database connection.
	for i := range page.Entries {
		if err := a.prepareExport(&page.Entries[i], now); err != nil {
			return nil, err
		}
	}
	return page, nil
}

func (a *App) exportCenter(w http.ResponseWriter, r *http.Request) {
	if !access.From(r.Context()).ManagesActivities() {
		a.fail(w, r, 403, "仅负责人可导出资料")
		return
	}
	page, err := a.listExports(r.Context())
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if page.Pending {
		// Refresh the document, not the #export-ID fragment from the POST redirect.
		w.Header().Set("Refresh", "5; url=/admin/exports")
	}
	a.render(w, r, "exports", Page{Title: "下载中心", ActiveNav: "exports", Exports: page}, 200)
}

func (a *App) downloadExport(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		a.fail(w, r, 404, "未找到导出记录")
		return
	}
	ctx := r.Context()
	var e exportEntry
	err = e.scan(a.db.QueryRowContext(ctx, exportQuery+" AND j.id=?", exportRequester(ctx), id))
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !access.CanManage(ctx, e.Scope, e.ActivityID)) {
		a.fail(w, r, 404, "未找到导出记录")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if e.State != "done" {
		a.fail(w, r, 409, "文件尚未生成，请在下载中心查看进度")
		return
	}
	completed := time.Unix(e.updated, 0)
	remaining := completed.Add(exportLifetime).Sub(a.now())
	if remaining <= 0 {
		a.fail(w, r, 410, "文件已过期，请重新导出")
		return
	}
	if e.object != "" {
		if a.objects == nil {
			a.fail(w, r, 410, "文件不可用，请重新导出")
			return
		}
		ttl := min(workMediaTTL, remaining.Truncate(time.Second))
		if ttl == 0 {
			a.fail(w, r, 410, "文件已过期，请重新导出")
			return
		}
		a.redirectSignedObject(a.objects, w, r, "exports/"+e.object, export.Filename(e.Scope, e.Title, completed), true, ttl)
		return
	}
	file, err := os.Open(a.exportPath(id))
	if os.IsNotExist(err) {
		a.fail(w, r, 410, "文件已清理，请重新导出")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	defer file.Close()
	export.SetHeaders(w, e.Scope, e.Title, completed)
	http.ServeContent(pacedWriter{ResponseWriter: w, ctx: ctx, budget: a.downloadBudget}, r, "export.zip", completed, file)
}
