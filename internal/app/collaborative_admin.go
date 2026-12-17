package app

import (
	"context"
	"database/sql"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"sweet-camp/internal/access"
	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/submission"
	"sweet-camp/web"
)

func (a *App) registerCollaborativeAdmin(funcs template.FuncMap) error {
	adminPages := []string{
		"collaborative_admin_dash",
		"collaborative_admin_campaigns",
		"collaborative_admin_stations",
		"collaborative_admin_groups",
		"collaborative_admin_students",
		"collaborative_admin_upload",
		"collaborative_admin_inbox",
		"collaborative_admin_publish",
		"collaborative_admin_preview",
	}
	for _, name := range adminPages {
		t, err := template.New("collaborative_admin_base.html").Funcs(funcs).ParseFS(web.Files, "templates/teacher_header.html", "templates/collaborative/admin/collaborative_admin_base.html", "templates/collaborative/admin/"+name+".html")
		if err != nil {
			return err
		}
		a.collaborativeViews[name] = t
	}

	// Read bounded forms before taking the lock. Archive/restore must not race
	// a write that has already checked this campaign, including roster imports.
	var archiveMu sync.RWMutex
	post := func(path string, next http.HandlerFunc, archivedActions ...string) {
		a.mux.HandleFunc("POST /admin/collaborative/"+path, a.adminOnly(func(w http.ResponseWriter, r *http.Request) {
			if !a.parseCollaborativeAdminPost(w, r, path == "students") {
				return
			}
			if path == "campaigns" {
				archiveMu.Lock()
				defer archiveMu.Unlock()
			} else {
				archiveMu.RLock()
				defer archiveMu.RUnlock()
			}
			camp, ok := a.collaborativeAdminCampaignFromQuery(w, r)
			if !ok {
				return
			}
			if camp.Archived && !slices.Contains(archivedActions, r.FormValue("action")) {
				a.fail(w, r, http.StatusForbidden, "本期活动已归档。如需修改，请先在“活动与限额”中重新开放活动。")
				return
			}
			next(w, r.WithContext(context.WithValue(r.Context(), collaborativeAdminCampaignKey{}, camp)))
		}))
	}

	a.mux.HandleFunc("GET /admin/collaborative", a.adminOnly(a.collaborativeAdminDash))
	a.mux.HandleFunc("GET /admin/collaborative/campaigns", a.adminOnly(a.collaborativeAdminCampaigns))
	post("campaigns", a.collaborativeAdminCampaigns, "restore", "set_default", "create")
	a.mux.HandleFunc("GET /admin/collaborative/stations", a.adminOnly(a.collaborativeAdminStations))
	post("stations", a.collaborativeAdminStations)
	a.mux.HandleFunc("GET /admin/collaborative/groups", a.adminOnly(a.collaborativeAdminGroups))
	post("groups", a.collaborativeAdminGroups)
	a.mux.HandleFunc("GET /admin/collaborative/students", a.adminOnly(a.collaborativeAdminStudents))
	post("students", a.collaborativeAdminStudents, "preview")
	a.mux.HandleFunc("GET /admin/collaborative/students/template.csv", a.adminOnly(a.collaborativeAdminStudentTemplate))
	a.mux.HandleFunc("GET /admin/collaborative/qr/share", a.adminOnly(a.collaborativeAdminQRShare))
	a.mux.HandleFunc("GET /admin/collaborative/qr/{token}", a.adminOnly(a.collaborativeAdminQRStudent))
	a.mux.HandleFunc("GET /admin/collaborative/qr-zip", a.adminOnly(a.collaborativeAdminQRZip))
	a.mux.HandleFunc("GET /admin/collaborative/upload", a.adminOnly(a.collaborativeAdminUpload))
	// Streaming uploads enforce explicit backfill confirmation separately.
	a.mux.HandleFunc("POST /admin/collaborative/upload", a.adminOnly(a.collaborativeAdminUpload))
	a.mux.HandleFunc("GET /admin/collaborative/inbox", a.adminOnly(a.collaborativeAdminInbox))
	post("inbox/add-to-draft", a.collaborativeAdminAddToDraft)
	a.mux.HandleFunc("GET /admin/collaborative/assets/{id}/file", a.adminOnly(a.collaborativeAdminAssetFile))
	post("assets/{id}", a.collaborativeAdminAssetAction)
	a.mux.HandleFunc("GET /admin/collaborative/publish", a.adminOnly(a.collaborativeAdminPublish))
	post("publish", a.collaborativeAdminPublish, "withdraw")
	a.mux.HandleFunc("GET /admin/collaborative/publish/preview", a.adminOnly(a.collaborativeAdminPublishPreview))
	a.mux.HandleFunc("GET /admin/collaborative/export", a.adminOnly(a.collaborativeAdminExport))
	return nil
}

func (a *App) collaborativeAdminRequireMember(w http.ResponseWriter, r *http.Request, campaignID int64) bool {
	if access.Role(r.Context(), "collaborative", campaignID) != "" {
		return true
	}
	a.fail(w, r, http.StatusForbidden, "你没有本期活动的访问权限")
	return false
}

func (a *App) collaborativeAdminRequireManage(w http.ResponseWriter, r *http.Request, campaignID int64) bool {
	if access.CanManage(r.Context(), "collaborative", campaignID) {
		return true
	}
	a.fail(w, r, http.StatusForbidden, "只有本期负责人或总管理员可以执行此操作")
	return false
}

func (a *App) collaborativeAdminRequireRoot(w http.ResponseWriter, r *http.Request) bool {
	if access.From(r.Context()) == nil {
		return true
	}
	a.fail(w, r, http.StatusForbidden, "只有总管理员可以执行此操作")
	return false
}

func (a *App) parseCollaborativeAdminPost(w http.ResponseWriter, r *http.Request, roster bool) bool {
	if !roster || !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data") {
		return a.parseForm(w, r)
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(30 * time.Second))
	if err := r.ParseMultipartForm(4 << 20); err != nil {
		a.fail(w, r, 400, "上传名单文件过大或格式无效")
		return false
	}
	if !a.validCSRF(r, r.FormValue("csrf")) {
		a.fail(w, r, 403, "页面已过期，请刷新后重试")
		return false
	}
	return true
}

type collaborativeAdminCampaignKey struct{}

func (a *App) collaborativeAdminCampaignFromQuery(w http.ResponseWriter, r *http.Request) (collaborative.Campaign, bool) {
	if camp, ok := r.Context().Value(collaborativeAdminCampaignKey{}).(collaborative.Campaign); ok {
		if !a.collaborativeAdminRequireMember(w, r, camp.ID) {
			return collaborative.Campaign{}, false
		}
		return camp, true
	}
	raw := r.URL.Query().Get("campaign")
	var camp collaborative.Campaign
	var err error
	if raw != "" {
		id, parseErr := parseID(raw)
		if parseErr != nil {
			a.fail(w, r, 400, "无效的活动编号")
			return collaborative.Campaign{}, false
		}
		camp, err = collaborative.GetCampaignByID(r.Context(), a.db, id)
	} else {
		camp, err = collaborative.GetDefaultCampaign(r.Context(), a.db)
	}
	if errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, 404, "协作活动不存在")
		return collaborative.Campaign{}, false
	}
	if err != nil {
		a.internal(w, r, err)
		return collaborative.Campaign{}, false
	}
	if !a.collaborativeAdminRequireMember(w, r, camp.ID) {
		return collaborative.Campaign{}, false
	}
	return camp, true
}

func (a *App) collaborativeAdminBasePage(ctx context.Context, camp collaborative.Campaign, activeNav, adminPath, title string) (collaborativePage, error) {
	campaigns, err := collaborative.ListCampaigns(ctx, a.db, camp.ID)
	if err != nil {
		return collaborativePage{}, err
	}
	if access.From(ctx) != nil {
		filtered := campaigns[:0]
		for _, c := range campaigns {
			if access.Role(ctx, "collaborative", c.ID) != "" {
				filtered = append(filtered, c)
			}
		}
		campaigns = filtered
	}
	for i := range campaigns {
		if period := &campaigns[i]; period.ID == camp.ID {
			camp.SessionNo, camp.School, camp.HeldOn = period.SessionNo, period.School, period.HeldOn
			break
		}
	}
	groups, err := collaborative.ListGroups(ctx, a.db, camp.ID)
	if err != nil {
		return collaborativePage{}, err
	}
	return collaborativePage{
		Title:            title,
		ActiveNav:        activeNav,
		Campaign:         camp,
		Campaigns:        campaigns,
		Groups:           groups,
		SharePath:        "/c/" + url.PathEscape(camp.ShareToken),
		CurrentAdminPath: adminPath,
		PublicShareURL:   strings.TrimRight(a.cfg.PublicBaseURL, "/") + "/c/" + url.PathEscape(camp.ShareToken),
		CanManage:        access.CanManage(ctx, "collaborative", camp.ID),
		Staff:            access.From(ctx),
	}, nil
}

func (a *App) collaborativeAdminDash(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.collaborativeAdminCampaignFromQuery(w, r)
	if !ok {
		return
	}
	if err := collaborative.LoadProgress(r.Context(), a.db, &camp); err != nil {
		a.internal(w, r, err)
		return
	}
	page, err := a.collaborativeAdminBasePage(r.Context(), camp, "dash", "/admin/collaborative", "本期概览 · "+camp.Title)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	views, _, _, _, err := a.loadCollaborativeRouteBundle(r.Context(), camp, false)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	page.Stations = views
	if camp.GroupsOnly {
		err = a.db.QueryRowContext(r.Context(), `SELECT task FROM project_sessions WHERE kind='collaborative' AND activity_id=?`, camp.ID).Scan(&page.SessionTask)
		if err != nil {
			a.internal(w, r, err)
			return
		}
	}
	page.Progress, err = submission.ByGroup(r.Context(), a.db, camp.ID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if free, err := diskFree(a.cfg.DataDir); err == nil {
		page.FreeSpace = humanBytes(free)
	} else {
		page.FreeSpace = "暂不可用"
	}
	a.collaborativeRender(w, r, "collaborative_admin_dash", page, 200)
}
