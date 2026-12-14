package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

func (a *App) registerCollaborativeAdmin(funcs template.FuncMap) error {
	adminPages := []string{
		"collaborative_admin_dash",
		"collaborative_admin_campaigns",
		"collaborative_admin_stations",
		"collaborative_admin_groups",
		"collaborative_admin_students",
		"collaborative_admin_qr",
		"collaborative_admin_upload",
		"collaborative_admin_inbox",
		"collaborative_admin_publish",
		"collaborative_admin_preview",
	}
	for _, name := range adminPages {
		t, err := template.New("collaborative_admin_base.html").Funcs(funcs).ParseFS(assets, "templates/collaborative_admin_base.html", "templates/"+name+".html")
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
	a.mux.HandleFunc("GET /admin/collaborative/qr", a.adminOnly(a.collaborativeAdminQR))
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
	if staffRole(r.Context(), "collaborative", campaignID) != "" {
		return true
	}
	a.fail(w, r, http.StatusForbidden, "你没有本期活动的访问权限")
	return false
}

func (a *App) collaborativeAdminRequireManage(w http.ResponseWriter, r *http.Request, campaignID int64) bool {
	if staffCanManage(r.Context(), "collaborative", campaignID) {
		return true
	}
	a.fail(w, r, http.StatusForbidden, "只有本期负责人或总管理员可以执行此操作")
	return false
}

func (a *App) collaborativeAdminRequireRoot(w http.ResponseWriter, r *http.Request) bool {
	if staffFrom(r.Context()) == nil {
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

func (a *App) collaborativeAdminCampaignFromQuery(w http.ResponseWriter, r *http.Request) (CollaborativeCampaign, bool) {
	if camp, ok := r.Context().Value(collaborativeAdminCampaignKey{}).(CollaborativeCampaign); ok {
		if !a.collaborativeAdminRequireMember(w, r, camp.ID) {
			return CollaborativeCampaign{}, false
		}
		return camp, true
	}
	raw := r.URL.Query().Get("campaign")
	var camp CollaborativeCampaign
	var err error
	if raw != "" {
		id, parseErr := parseID(raw)
		if parseErr != nil {
			a.fail(w, r, 400, "无效的活动编号")
			return CollaborativeCampaign{}, false
		}
		camp, err = getCollaborativeCampaignByID(r.Context(), a.db, id)
	} else {
		camp, err = getDefaultCollaborativeCampaign(r.Context(), a.db)
	}
	if errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, 404, "协作活动不存在")
		return CollaborativeCampaign{}, false
	}
	if err != nil {
		a.internal(w, r, err)
		return CollaborativeCampaign{}, false
	}
	if !a.collaborativeAdminRequireMember(w, r, camp.ID) {
		return CollaborativeCampaign{}, false
	}
	return camp, true
}

func (a *App) collaborativeAdminBasePage(ctx context.Context, camp CollaborativeCampaign, activeNav, adminPath, title string) (collaborativePage, error) {
	campaigns, err := listCollaborativeCampaigns(ctx, a.db, camp.ID)
	if err != nil {
		return collaborativePage{}, err
	}
	if staffFrom(ctx) != nil {
		filtered := campaigns[:0]
		for _, c := range campaigns {
			if staffRole(ctx, "collaborative", c.ID) != "" {
				filtered = append(filtered, c)
			}
		}
		campaigns = filtered
	}
	groups, err := listCollaborativeGroups(ctx, a.db, camp.ID)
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
		CanManage:        staffCanManage(ctx, "collaborative", camp.ID),
		Staff:            staffFrom(ctx),
	}, nil
}

func (a *App) collaborativeAdminDash(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.collaborativeAdminCampaignFromQuery(w, r)
	if !ok {
		return
	}
	if err := loadCollaborativeProgress(r.Context(), a.db, &camp); err != nil {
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
	page.Progress, err = a.groupProgress(r.Context(), camp.ID)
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

func parsePositiveInt64(raw string, minVal, maxVal, fallback int64) int64 {
	v, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || v < minVal || v > maxVal {
		return fallback
	}
	return v
}

func (a *App) collaborativeAdminCampaigns(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.collaborativeAdminCampaignFromQuery(w, r)
	if !ok {
		return
	}
	if r.Method == http.MethodPost && !a.collaborativeAdminRequireRoot(w, r) {
		return
	}
	if r.Method == http.MethodPost {
		var notice string
		switch r.FormValue("action") {
		case "save":
			title := strings.TrimSpace(r.FormValue("title"))
			deadline, err := parseDeadlineInput(r.FormValue("deadline"))
			if title == "" || len([]rune(title)) > 80 || err != nil {
				a.fail(w, r, 400, "请填写活动名称和有效的北京时间截止时间")
				return
			}
			_, err = a.db.ExecContext(r.Context(), `UPDATE collaborative_sessions SET
				title=?, subtitle=?, intro=?, activity_date=?, deadline=?, map_enabled=?,
				about_bg=?, about_school=?, about_method=?, about_sources=?, about_guide=?,
				max_image_mb=?, max_video_mb=?, max_text_chars=?,
				max_submit_images=?, max_submit_videos=?, max_submit_mb=?,
				max_publish_images=?, max_publish_videos=?
				WHERE id=?`,
				title, truncate(r.FormValue("subtitle"), 120), strings.TrimSpace(r.FormValue("intro")),
				truncate(r.FormValue("activity_date"), 80), deadline.Format(time.RFC3339), boolToInt(!camp.GroupsOnly && r.FormValue("map_enabled") == "1"),
				strings.TrimSpace(r.FormValue("about_bg")), strings.TrimSpace(r.FormValue("about_school")),
				strings.TrimSpace(r.FormValue("about_method")), strings.TrimSpace(r.FormValue("about_sources")),
				strings.TrimSpace(r.FormValue("about_guide")),
				parsePositiveInt64(r.FormValue("max_image_mb"), 1, 50, camp.MaxImageMB),
				parsePositiveInt64(r.FormValue("max_video_mb"), 1, 200, camp.MaxVideoMB),
				parsePositiveInt64(r.FormValue("max_text_chars"), 100, 20000, int64(camp.MaxTextChars)),
				parsePositiveInt64(r.FormValue("max_submit_images"), 1, 30, int64(camp.MaxSubmitImages)),
				parsePositiveInt64(r.FormValue("max_submit_videos"), 1, 10, int64(camp.MaxSubmitVideos)),
				parsePositiveInt64(r.FormValue("max_submit_mb"), 1, 500, camp.MaxSubmitMB),
				parsePositiveInt64(r.FormValue("max_publish_images"), 1, 30, int64(camp.MaxPublishImages)),
				parsePositiveInt64(r.FormValue("max_publish_videos"), 1, 10, int64(camp.MaxPublishVideos)),
				camp.ID)
			if err != nil {
				a.internal(w, r, err)
				return
			}
			notice = "活动信息与限额设置已保存"
		case "archive":
			if _, err := a.db.ExecContext(r.Context(), "UPDATE collaborative_sessions SET archived=1 WHERE id=?", camp.ID); err != nil {
				a.internal(w, r, err)
				return
			}
			notice = "本期活动已归档，公开页面仍可浏览"
		case "restore":
			if _, err := a.db.ExecContext(r.Context(), "UPDATE collaborative_sessions SET archived=0 WHERE id=?", camp.ID); err != nil {
				a.internal(w, r, err)
				return
			}
			notice = "活动已重新开放"
		case "set_default":
			tx, err := a.db.BeginTx(r.Context(), nil)
			if err != nil {
				a.internal(w, r, err)
				return
			}
			defer tx.Rollback()
			if _, err := tx.ExecContext(r.Context(), "UPDATE collaborative_sessions SET is_default=0"); err != nil {
				a.internal(w, r, err)
				return
			}
			if _, err := tx.ExecContext(r.Context(), "UPDATE collaborative_sessions SET is_default=1 WHERE id=?", camp.ID); err != nil {
				a.internal(w, r, err)
				return
			}
			if err := tx.Commit(); err != nil {
				a.internal(w, r, err)
				return
			}
			notice = "已设为 /collaborative 默认展示期"
		case "create":
			title := strings.TrimSpace(r.FormValue("title"))
			deadline, err := parseDeadlineInput(r.FormValue("deadline"))
			if title == "" || len([]rune(title)) > 80 || err != nil {
				a.fail(w, r, 400, "请填写新活动名称和有效的北京时间截止时间")
				return
			}
			tx, err := a.db.BeginTx(r.Context(), nil)
			if err != nil {
				a.internal(w, r, err)
				return
			}
			defer tx.Rollback()
			course, err := readCourse(r.PostForm, courseSettings{Groups: 9, Stations: 10})
			if err != nil {
				a.fail(w, r, 400, err.Error())
				return
			}
			cfg := newCollaborativeCourse(course)
			cfg.Title, cfg.Deadline = title, deadline.Format(time.RFC3339)
			cfg.ActivityDate, cfg.IsDefault = truncate(r.FormValue("activity_date"), 80), r.FormValue("is_default") == "1"
			newID, err := seedCollaborativeCampaignTx(tx, cfg)
			if err != nil {
				a.internal(w, r, err)
				return
			}
			if err := tx.Commit(); err != nil {
				a.internal(w, r, err)
				return
			}
			a.audit(r, "collaborative", newID, "新建活动", 0)
			http.Redirect(w, r, fmt.Sprintf("/admin/collaborative?campaign=%d&notice=%s", newID, url.QueryEscape("协作活动已创建")), 303)
			return
		default:
			a.fail(w, r, 400, "无效操作")
			return
		}
		a.audit(r, "collaborative", camp.ID, notice, 0)
		http.Redirect(w, r, fmt.Sprintf("/admin/collaborative/campaigns?campaign=%d&notice=%s", camp.ID, url.QueryEscape(notice)), 303)
		return
	}
	page, err := a.collaborativeAdminBasePage(r.Context(), camp, "campaigns", "/admin/collaborative/campaigns", "活动与限额 · "+camp.Title)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	a.collaborativeRender(w, r, "collaborative_admin_campaigns", page, 200)
}

func (a *App) collaborativeAdminStations(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.collaborativeAdminCampaignFromQuery(w, r)
	if !ok {
		return
	}
	if camp.GroupsOnly {
		if r.Method == http.MethodGet {
			http.Redirect(w, r, fmt.Sprintf("/admin/collaborative/groups?campaign=%d", camp.ID), http.StatusSeeOther)
		} else {
			a.fail(w, r, 400, "本期各组共用同一项任务，请在小组设置中修改组名")
		}
		return
	}
	if r.Method == http.MethodPost && !a.collaborativeAdminRequireRoot(w, r) {
		return
	}
	if r.Method == http.MethodPost {
		stationID, err := parseID(r.FormValue("station_id"))
		if err != nil {
			a.fail(w, r, 400, "站点编号无效")
			return
		}
		name := truncate(r.FormValue("name"), 40)
		if name == "" {
			a.fail(w, r, 400, "站点名称不能为空")
			return
		}
		histOrder := int(parsePositiveInt64(r.FormValue("history_order"), 1, int64(camp.StationCount), 0))
		if histOrder == 0 {
			a.fail(w, r, 400, fmt.Sprintf("课程排序须为 1–%d", camp.StationCount))
			return
		}
		sourceURL := strings.TrimSpace(r.FormValue("source_url"))
		if !validHTTPURL(sourceURL) {
			a.fail(w, r, 400, "资料来源网址必须以 http:// 或 https:// 开头")
			return
		}
		tx, err := a.db.BeginTx(r.Context(), nil)
		if err != nil {
			a.internal(w, r, err)
			return
		}
		defer tx.Rollback()
		var curOrder, mapX, mapY int
		if err := tx.QueryRowContext(r.Context(), "SELECT history_order,map_x,map_y FROM session_stations WHERE id=? AND campaign_id=?", stationID, camp.ID).Scan(&curOrder, &mapX, &mapY); err != nil {
			a.fail(w, r, 404, "站点不存在")
			return
		}
		if camp.MapEnabled {
			mapX = int(parsePositiveInt64(r.FormValue("map_x"), 20, 980, -1))
			mapY = int(parsePositiveInt64(r.FormValue("map_y"), 20, 600, -1))
			if mapX < 0 || mapY < 0 {
				a.fail(w, r, 400, "地图坐标越界")
				return
			}
		}
		if curOrder != histOrder {
			var otherID int64
			err := tx.QueryRowContext(r.Context(), "SELECT id FROM session_stations WHERE campaign_id=? AND history_order=?", camp.ID, histOrder).Scan(&otherID)
			if err == nil && otherID != stationID {
				if _, err := tx.ExecContext(r.Context(), "UPDATE session_stations SET history_order=? WHERE id=?", -curOrder, otherID); err != nil {
					a.internal(w, r, err)
					return
				}
				if _, err := tx.ExecContext(r.Context(), "UPDATE session_stations SET history_order=? WHERE id=?", histOrder, stationID); err != nil {
					a.internal(w, r, err)
					return
				}
				if _, err := tx.ExecContext(r.Context(), "UPDATE session_stations SET history_order=? WHERE id=?", curOrder, otherID); err != nil {
					a.internal(w, r, err)
					return
				}
			}
		}
		if _, err := tx.ExecContext(r.Context(), `UPDATE session_stations SET
			name=?, history_order=?, hist_time=?, location=?, map_x=?, map_y=?, story=?, source_label=?, source_url=?, task_summary=?
			WHERE id=? AND campaign_id=?`,
			name, histOrder, truncate(r.FormValue("hist_time"), 80), truncate(r.FormValue("location"), 120),
			mapX, mapY, strings.TrimSpace(r.FormValue("story")), truncate(r.FormValue("source_label"), 120),
			sourceURL, strings.TrimSpace(r.FormValue("task_summary")), stationID, camp.ID); err != nil {
			a.internal(w, r, err)
			return
		}
		if err := tx.Commit(); err != nil {
			a.internal(w, r, err)
			return
		}
		a.audit(r, "collaborative", camp.ID, "保存站点", stationID)
		http.Redirect(w, r, fmt.Sprintf("/admin/collaborative/stations?campaign=%d&notice=%s", camp.ID, url.QueryEscape("站点内容已保存")), 303)
		return
	}
	page, err := a.collaborativeAdminBasePage(r.Context(), camp, "stations", "/admin/collaborative/stations", "站点与任务 · "+camp.Title)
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
	a.collaborativeRender(w, r, "collaborative_admin_stations", page, 200)
}

func (a *App) collaborativeAdminGroups(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.collaborativeAdminCampaignFromQuery(w, r)
	if !ok {
		return
	}
	if r.Method == http.MethodPost && !a.collaborativeAdminRequireRoot(w, r) {
		return
	}
	if r.Method == http.MethodPost {
		gid, err := parseID(r.FormValue("group_id"))
		if err != nil {
			a.fail(w, r, 400, "小组编号无效")
			return
		}
		name := truncate(r.FormValue("name"), 40)
		if name == "" {
			a.fail(w, r, 400, "小组名称不能为空")
			return
		}
		tx, err := a.db.BeginTx(r.Context(), nil)
		if err != nil {
			a.internal(w, r, err)
			return
		}
		defer tx.Rollback()
		var stationID int64
		err = tx.QueryRowContext(r.Context(), `UPDATE session_groups SET name=? WHERE id=? AND campaign_id=? RETURNING station_id`, name, gid, camp.ID).Scan(&stationID)
		if errors.Is(err, sql.ErrNoRows) {
			a.fail(w, r, 404, "小组不存在")
			return
		}
		if err != nil {
			a.internal(w, r, err)
			return
		}
		if camp.GroupsOnly {
			if _, err := tx.ExecContext(r.Context(), `UPDATE session_stations SET name=? WHERE id=? AND campaign_id=?`, name, stationID, camp.ID); err != nil {
				a.internal(w, r, err)
				return
			}
		}
		if err := tx.Commit(); err != nil {
			a.internal(w, r, err)
			return
		}
		a.audit(r, "collaborative", camp.ID, "修改小组", gid)
		http.Redirect(w, r, fmt.Sprintf("/admin/collaborative/groups?campaign=%d&notice=%s", camp.ID, url.QueryEscape("小组名称已更新")), 303)
		return
	}
	page, err := a.collaborativeAdminBasePage(r.Context(), camp, "groups", "/admin/collaborative/groups", "小组设置 · "+camp.Title)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	a.collaborativeRender(w, r, "collaborative_admin_groups", page, 200)
}

func (a *App) collaborativeAdminStudentTemplate(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.collaborativeAdminCampaignFromQuery(w, r)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="collaborative_roster_template.csv"`)
	fmt.Fprintf(w, "\xef\xbb\xbf班级,学号或编号,姓名,小组号(1-%d)\n四年级1班,001,张小明,1\n四年级1班,002,李小红,%d\n", camp.GroupCount, min(2, camp.GroupCount))
}

func (a *App) collaborativeAdminStudents(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.collaborativeAdminCampaignFromQuery(w, r)
	if !ok {
		return
	}
	page, err := a.collaborativeAdminBasePage(r.Context(), camp, "students", "/admin/collaborative/students", "名单与二维码 · "+camp.Title)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if !camp.Archived && page.CanManage {
		if raw := r.URL.Query().Get("from_period"); raw != "" && r.Method == http.MethodGet {
			period, parseErr := parseID(raw)
			if parseErr != nil {
				a.fail(w, r, 400, "请选择有效的来源期次")
				return
			}
			page.RosterText, err = a.draftRoster(r.Context(), camp.ID, period)
			if errors.Is(err, sql.ErrNoRows) {
				a.fail(w, r, 404, "未找到可复用的来源期次")
				return
			}
			if err != nil {
				a.internal(w, r, err)
				return
			}
			page.Notice = fmt.Sprintf("已带入第%d期名单草稿，尚未导入。请补齐编号和本期组号，再预览确认。", period)
		}
		page.RosterSources, err = listActivities(r.Context(), a.db)
		if err != nil {
			a.internal(w, r, err)
			return
		}
		page.RosterSources = slices.DeleteFunc(page.RosterSources, func(source Activity) bool {
			return !staffCanManage(r.Context(), "individual", source.ID)
		})
	}
	if r.Method == http.MethodPost && !a.collaborativeAdminRequireManage(w, r, camp.ID) {
		return
	}
	if r.Method == http.MethodPost {
		formVal := r.FormValue
		rosterText := formVal("roster_text")
		applyConflicts := formVal("apply_conflicts") == "1"
		if r.MultipartForm != nil {
			if file, _, err := r.FormFile("roster_file"); err == nil {
				data, readErr := io.ReadAll(io.LimitReader(file, 1<<20))
				file.Close()
				if readErr == nil && len(strings.TrimSpace(string(data))) > 0 {
					rosterText = string(data)
				}
			}
		}

		switch formVal("action") {
		case "prefill":
			id, err := parseID(formVal("source_activity"))
			i := slices.IndexFunc(page.RosterSources, func(s Activity) bool { return s.ID == id })
			if err != nil || i < 0 {
				page.Error = "请选择有效的来源活动"
				break
			}
			page.RosterSourceID = id
			students, err := listStudents(r.Context(), a.db, id)
			if err != nil {
				a.internal(w, r, err)
				return
			}
			if len(students) == 0 {
				page.Error = "来源活动暂无学生，请选择其他期次"
				break
			}
			var draft strings.Builder
			for _, student := range students {
				if draft.Len() != 0 {
					draft.WriteByte('\n')
				}
				fmt.Fprintf(&draft, "%s\t%s\t%s\t", strings.Join(strings.Fields(student.ClassName), " "), student.StudentNumber, student.Name)
			}
			page.RosterText = draft.String()
			page.Notice = fmt.Sprintf("已从「%s」#%d 带入 %d 人，尚未导入。请补齐编号和组号，再预览检查冲突。", page.RosterSources[i].Title, id, len(students))
		case "preview":
			page.RosterText = rosterText
			prev, err := previewCollaborativeRoster(r.Context(), a.db, camp.ID, rosterText)
			if err != nil {
				page.Error = err.Error()
			} else {
				page.Preview = &prev
			}
		case "commit":
			page.RosterText = rosterText
			added, updated, kept, err := commitCollaborativeRoster(r.Context(), a.db, camp.ID, rosterText, applyConflicts)
			if err != nil {
				page.Error = err.Error()
				if prev, pErr := previewCollaborativeRoster(r.Context(), a.db, camp.ID, rosterText); pErr == nil {
					page.Preview = &prev
				}
			} else {
				msg := fmt.Sprintf("导入完成：新增 %d 人，更新 %d 人，保留原码 %d 人", added, updated, kept)
				a.audit(r, "collaborative", camp.ID, "导入名单", 0)
				http.Redirect(w, r, fmt.Sprintf("/admin/collaborative/students?campaign=%d&notice=%s", camp.ID, url.QueryEscape(msg)), 303)
				return
			}
		case "add_one":
			cls := truncate(formVal("class_name"), 80)
			code := strings.TrimSpace(formVal("student_code"))
			name := strings.Join(strings.Fields(formVal("name")), " ")
			gno, ok := parseCollaborativeGroupNo(formVal("group_no"))
			if cls == "" || !numberPattern.MatchString(code) || name == "" || len([]rune(name)) > 80 || !ok || gno > camp.GroupCount {
				page.Error = fmt.Sprintf("请完整填写班级、1–32位学号或编号、姓名和小组号（1–%d）", camp.GroupCount)
			} else {
				grp, err := getCollaborativeGroupByNo(r.Context(), a.db, camp.ID, gno)
				if err != nil {
					a.internal(w, r, err)
					return
				}
				_, err = a.db.ExecContext(r.Context(), `INSERT INTO session_students (campaign_id,class_name,student_code,name,group_id,token,created_at) VALUES (?,?,?,?,?,?,?)`,
					camp.ID, cls, code, name, grp.ID, randomID(), a.now().In(shanghai).Format("2006-01-02T15:04:05-07:00"))
				if err != nil {
					if strings.Contains(err.Error(), "UNIQUE") {
						page.Error = "该班已有相同学号或编号的学生，请勿重复新增"
					} else {
						a.internal(w, r, err)
						return
					}
				} else {
					a.audit(r, "collaborative", camp.ID, "新增学生", 0)
					http.Redirect(w, r, fmt.Sprintf("/admin/collaborative/students?campaign=%d&notice=%s", camp.ID, url.QueryEscape("已新增学生并生成个人二维码")), 303)
					return
				}
			}
		case "update_student":
			sid, err := parseID(formVal("student_id"))
			name := strings.Join(strings.Fields(formVal("name")), " ")
			gno, ok := parseCollaborativeGroupNo(formVal("group_no"))
			if err != nil || name == "" || len([]rune(name)) > 80 || !ok || gno > camp.GroupCount {
				page.Error = fmt.Sprintf("姓名或小组号无效（本期小组号为 1–%d）", camp.GroupCount)
			} else {
				grp, err := getCollaborativeGroupByNo(r.Context(), a.db, camp.ID, gno)
				if err != nil {
					a.internal(w, r, err)
					return
				}
				if _, err := a.db.ExecContext(r.Context(), "UPDATE session_students SET name=?, group_id=? WHERE id=? AND campaign_id=?", name, grp.ID, sid, camp.ID); err != nil {
					a.internal(w, r, err)
					return
				}
				a.audit(r, "collaborative", camp.ID, "修改学生", sid)
				http.Redirect(w, r, fmt.Sprintf("/admin/collaborative/students?campaign=%d&notice=%s", camp.ID, url.QueryEscape("学生信息已更新，原二维码与已提交作品保留不变")), 303)
				return
			}
		case "reset_token":
			sid, err := parseID(formVal("student_id"))
			if err != nil {
				page.Error = "无效学生编号"
			} else if _, err := resetCollaborativeStudentToken(r.Context(), a.db, camp.ID, sid, a.now()); err != nil {
				a.internal(w, r, err)
				return
			} else {
				a.audit(r, "collaborative", camp.ID, "重置学生访问码", sid)
				http.Redirect(w, r, fmt.Sprintf("/admin/collaborative/students?campaign=%d&notice=%s", camp.ID, url.QueryEscape("个人访问码已重置：旧二维码已立即失效，原作品保留，请点击“补打码”打印新标签")), 303)
				return
			}
		default:
			page.Error = "无效操作"
		}
	}

	students, err := listCollaborativeStudents(r.Context(), a.db, camp.ID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	page.GroupFilter, _ = strconv.Atoi(r.URL.Query().Get("group"))
	page.Search = truncate(r.URL.Query().Get("q"), 80)
	page.Submission = r.URL.Query().Get("submission")
	page.ClassFilter = r.URL.Query().Get("class")
	classes := make(map[string]bool)
	for _, st := range students {
		if !classes[st.ClassName] {
			classes[st.ClassName] = true
			page.Classes = append(page.Classes, st.ClassName)
		}
		if !matchesSubmission(page.Submission, st.AssetCount) || page.ClassFilter != "" && page.ClassFilter != st.ClassName {
			continue
		}
		if page.GroupFilter > 0 && st.GroupNo != page.GroupFilter {
			continue
		}
		if page.Search != "" && !strings.Contains(strings.ToLower(st.Name+" "+st.StudentCode+" "+st.ClassName), strings.ToLower(page.Search)) {
			continue
		}
		page.Students = append(page.Students, st)
	}
	if r.Method == http.MethodGet && r.URL.Query().Get("format") == "csv" {
		if !a.collaborativeAdminRequireManage(w, r, camp.ID) {
			return
		}
		if err := writeSubmissions(w, camp.Title, nil, page.Students); err != nil {
			a.logger.Error("export submissions", "error", err)
		}
		return
	}
	slices.Sort(page.Classes)
	code := 200
	if page.Error != "" {
		code = 400
	}
	a.collaborativeRender(w, r, "collaborative_admin_students", page, code)
}

func (a *App) collaborativeAdminQR(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.collaborativeAdminCampaignFromQuery(w, r)
	if !ok {
		return
	}
	if !a.collaborativeAdminRequireManage(w, r, camp.ID) {
		return
	}
	page, err := a.collaborativeAdminBasePage(r.Context(), camp, "students", "/admin/collaborative/qr", "打印二维码标签 · "+camp.Title)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	page.OnlyShare = r.URL.Query().Get("only_share") == "1"
	page.GroupFilter, _ = strconv.Atoi(r.URL.Query().Get("group"))
	page.ClassFilter = strings.TrimSpace(r.URL.Query().Get("class"))
	singleID, _ := strconv.ParseInt(r.URL.Query().Get("student"), 10, 64)
	page.StudentIDFilter = singleID
	if !page.OnlyShare {
		students, err := listCollaborativeStudents(r.Context(), a.db, camp.ID)
		if err != nil {
			a.internal(w, r, err)
			return
		}
		for _, st := range students {
			if singleID > 0 && st.ID != singleID {
				continue
			}
			if page.GroupFilter > 0 && st.GroupNo != page.GroupFilter {
				continue
			}
			if page.ClassFilter != "" && st.ClassName != page.ClassFilter {
				continue
			}
			page.Students = append(page.Students, st)
		}
	}
	a.collaborativeRender(w, r, "collaborative_admin_qr", page, 200)
}

func (a *App) collaborativeAdminUpload(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.collaborativeAdminCampaignFromQuery(w, r)
	if !ok {
		return
	}
	if r.Method == http.MethodPost {
		mode := r.URL.Query().Get("mode")
		var source string
		switch mode {
		case "student":
			source = "teacher_for_student"
		case "group":
			source = "teacher_group"
		case "camp":
			if camp.NoFinale {
				a.fail(w, r, 400, "本期未设置全营成果")
				return
			}
			source = "teacher_camp"
		default:
			a.fail(w, r, 400, "无效上传模式")
			return
		}
		notice := "教师上传已保存，请核对后决定是否加入发布草稿"
		if camp.Archived {
			notice = "补录素材已保存到素材收集箱，未加入草稿。"
		}
		a.handleCollaborativeUpload(w, r, collaborativeUploadTarget{
			Campaign:               camp,
			Scope:                  mode,
			Source:                 source,
			IsTeacher:              true,
			RequireBackfillConfirm: camp.Archived,
			RedirectURL:            fmt.Sprintf("/admin/collaborative/inbox?campaign=%d&notice=%s", camp.ID, url.QueryEscape(notice)),
			AllowAutoDraft:         !camp.Archived && (mode == "group" || mode == "camp"),
		})
		return
	}
	page, err := a.collaborativeAdminBasePage(r.Context(), camp, "upload", "/admin/collaborative/upload", "教师代传 · "+camp.Title)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	students, err := listCollaborativeStudents(r.Context(), a.db, camp.ID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	page.Students = students
	page.RequestID = randomID()
	a.collaborativeRender(w, r, "collaborative_admin_upload", page, 200)
}

func (a *App) collaborativeAdminInbox(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.collaborativeAdminCampaignFromQuery(w, r)
	if !ok {
		return
	}
	page, err := a.collaborativeAdminBasePage(r.Context(), camp, "inbox", "/admin/collaborative/inbox", "素材收集箱 · "+camp.Title)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	views, _, _, _, err := a.loadCollaborativeRouteBundle(r.Context(), camp, false)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	students, err := listCollaborativeStudents(r.Context(), a.db, camp.ID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	page.Stations = views
	page.Students = students
	q := r.URL.Query()
	page.StationIDFilter, _ = parseID(q.Get("station"))
	page.GroupIDFilter, _ = parseID(q.Get("group"))
	page.StudentIDFilter, _ = parseID(q.Get("student"))
	page.KindFilter = q.Get("kind")
	page.SourceFilter = q.Get("source")
	filter := CollaborativeAssetFilter{
		CampaignID: camp.ID,
		StationID:  page.StationIDFilter,
		GroupID:    page.GroupIDFilter,
		StudentID:  page.StudentIDFilter,
		Kind:       page.KindFilter,
		Source:     page.SourceFilter,
	}
	page.Inbox, err = paginateCollaborativeInbox(r.Context(), a.db, filter, q.Get("page"))
	if err != nil {
		a.internal(w, r, err)
		return
	}
	filter.Limit = collaborativeInboxPageSize
	filter.Offset = (page.Inbox.Page - 1) * collaborativeInboxPageSize
	page.Assets, err = listCollaborativeAssets(r.Context(), a.db, filter)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	a.collaborativeRender(w, r, "collaborative_admin_inbox", page, 200)
}

func (a *App) collaborativeAdminAddToDraft(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.collaborativeAdminCampaignFromQuery(w, r)
	if !ok {
		return
	}
	if !a.parseForm(w, r) {
		return
	}
	rawIDs := r.PostForm["asset_id"]
	if len(rawIDs) == 0 || len(rawIDs) > collaborativeInboxPageSize {
		a.fail(w, r, 400, "请勾选本页要加入草稿的素材")
		return
	}
	ids := make([]int64, 0, len(rawIDs))
	seen := make(map[int64]bool, len(rawIDs))
	for _, raw := range rawIDs {
		id, err := parseID(raw)
		if err != nil {
			a.fail(w, r, 400, "素材编号无效")
			return
		}
		if !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	batch := len(rawIDs) > 1 || r.PostForm.Get("batch") == "1"
	var targetStationID int64
	var role string
	if camp.NoFinale && validShowcaseRole(r.PostForm.Get("role")) != "gallery" {
		a.fail(w, r, 400, "本期未设置全营成果")
		return
	}
	if !batch {
		role = r.PostForm.Get("role")
		if noRaw := r.PostForm.Get("station_no"); noRaw != "" {
			no, err := strconv.Atoi(noRaw)
			if err != nil || no < 1 {
				a.fail(w, r, 400, "目标草稿无效")
				return
			}
			st, err := getCollaborativeStationByNo(r.Context(), a.db, camp.ID, no)
			if errors.Is(err, sql.ErrNoRows) {
				a.fail(w, r, 400, "目标草稿无效")
				return
			}
			if err != nil {
				a.internal(w, r, err)
				return
			}
			targetStationID = st.ID
		} else if sidRaw := r.PostForm.Get("station_id"); sidRaw != "" {
			sid, err := parseID(sidRaw)
			if err != nil {
				a.fail(w, r, 400, "目标草稿无效")
				return
			}
			targetStationID = sid
		}
		if validShowcaseRole(role) != "gallery" && (!camp.Historical || targetStationID != camp.FinaleID) {
			a.fail(w, r, 400, "该展示板块仅用于长征路线的全营成果")
			return
		}
	}
	stationID, changed, err := a.addCollaborativeInboxDrafts(r.Context(), camp.ID, ids, targetStationID, role)
	if errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, 404, "素材或成果草稿不存在")
		return
	}
	if errors.Is(err, errCollaborativeOptimisticLock) || errors.Is(err, errCollaborativeAssetMissing) {
		a.fail(w, r, 409, err.Error())
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if changed > 0 {
		a.audit(r, "collaborative", camp.ID, "素材加入草稿", stationID)
	}
	notice := "已加入草稿"
	if changed == 0 {
		notice = "所选素材已在草稿中"
	} else if batch {
		notice = fmt.Sprintf("已将 %d 条素材加入各自的草稿", changed)
		if skipped := len(ids) - changed; skipped > 0 {
			notice += fmt.Sprintf("，另有 %d 条已在草稿中", skipped)
		}
	}
	returnTo := strings.TrimSpace(r.PostForm.Get("return_to"))
	if !(returnTo == "/admin/collaborative" || strings.HasPrefix(returnTo, "/admin/collaborative/") || strings.HasPrefix(returnTo, "/admin/collaborative?")) ||
		strings.ContainsAny(returnTo, "\\\r\n") {
		if batch {
			returnTo = fmt.Sprintf("/admin/collaborative/inbox?campaign=%d", camp.ID)
		} else {
			returnTo = fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d", camp.ID, stationID)
		}
	}
	sep := "?"
	if strings.Contains(returnTo, "?") {
		sep = "&"
	}
	http.Redirect(w, r, returnTo+sep+"notice="+url.QueryEscape(notice), 303)
}

func (a *App) collaborativeAdminAssetFile(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.collaborativeAdminCampaignFromQuery(w, r)
	if !ok {
		return
	}
	assetID, err := parseID(r.PathValue("id"))
	if err != nil {
		a.fail(w, r, 404, "素材不存在")
		return
	}
	ast, err := getCollaborativeAsset(r.Context(), a.db, camp.ID, assetID)
	if errors.Is(err, sql.ErrNoRows) || ast.Filename == "" {
		a.fail(w, r, 404, "素材文件不存在")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	a.serveCollaborativeFile(w, r, camp.ID, ast.Filename, ast.PreviewFilename, ast.OriginalName, ast.MimeType, ast.Filename, false)
}

func (a *App) collaborativeAdminAssetAction(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.collaborativeAdminCampaignFromQuery(w, r)
	if !ok {
		return
	}
	if r.FormValue("action") != "delete" {
		a.fail(w, r, 400, "无效操作")
		return
	}
	assetID, err := parseID(r.PathValue("id"))
	if err != nil {
		a.fail(w, r, 404, "素材不存在")
		return
	}
	ast, err := getCollaborativeAsset(r.Context(), a.db, camp.ID, assetID)
	if errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, 404, "素材不存在")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	var refs int
	if err := a.db.QueryRowContext(r.Context(), "SELECT count(*) FROM session_publish_items WHERE source_asset_id=?", assetID).Scan(&refs); err != nil {
		a.internal(w, r, err)
		return
	}
	if refs > 0 {
		if _, err := a.db.ExecContext(r.Context(), "UPDATE group_assets SET deleted_by_student=1 WHERE id=? AND campaign_id=?", assetID, camp.ID); err != nil {
			a.internal(w, r, err)
			return
		}
	} else {
		if _, err := a.db.ExecContext(r.Context(), "DELETE FROM group_assets WHERE id=? AND campaign_id=?", assetID, camp.ID); err != nil {
			a.internal(w, r, err)
			return
		}
		a.removeWorkFilesIfUnreferenced("collaborative", camp.ID, [2]string{ast.Filename, ast.PreviewFilename})
	}
	a.audit(r, "collaborative", camp.ID, "移除素材", assetID)
	returnTo := r.FormValue("return_to")
	if strings.HasPrefix(returnTo, "/admin/collaborative/") && !strings.HasPrefix(returnTo, "//") {
		sep := "?"
		if strings.Contains(returnTo, "?") {
			sep = "&"
		}
		http.Redirect(w, r, returnTo+sep+"notice="+url.QueryEscape("素材已移除（已发布快照不受影响）"), 303)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/admin/collaborative/inbox?campaign=%d&notice=%s", camp.ID, url.QueryEscape("素材已移除（已发布快照不受影响）")), 303)
}

func (a *App) buildCollaborativeDraftEntries(ctx context.Context, campaignID int64, sh CollaborativeShowcase) ([]collaborativeDraftEntry, error) {
	draftItems := decodeCollaborativeDraftItems(sh.DraftItemsJSON)
	out := make([]collaborativeDraftEntry, 0, len(draftItems))
	for _, it := range draftItems {
		ast, err := getCollaborativeAsset(ctx, a.db, campaignID, it.AssetID)
		if errors.Is(err, sql.ErrNoRows) {
			out = append(out, collaborativeDraftEntry{Missing: true, Asset: CollaborativeAsset{ID: it.AssetID, Title: "原素材已移除，请返回草稿核对"}, Role: validShowcaseRole(it.Role)})
			continue
		}
		if err != nil {
			return nil, err
		}
		if sh.Scope == "group" && ast.StudentID != 0 && (ast.GroupID != sh.GroupID || ast.StationID != sh.StationID) {
			out = append(out, collaborativeDraftEntry{Missing: true, Asset: CollaborativeAsset{ID: it.AssetID, Title: "学生已调组，素材不再属于本组"}})
			continue
		}
		out = append(out, collaborativeDraftEntry{Asset: ast, Role: validShowcaseRole(it.Role), Caption: it.Caption})
	}
	return out, nil
}

func (a *App) resolveAdminStationID(ctx context.Context, campID int64, raw string) (int64, error) {
	if raw != "" {
		if id, err := parseID(raw); err == nil {
			return id, nil
		}
	}
	st, err := getCollaborativeStationByNo(ctx, a.db, campID, 1)
	if err != nil {
		return 0, err
	}
	return st.ID, nil
}

func (a *App) collaborativeAdminPublish(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.collaborativeAdminCampaignFromQuery(w, r)
	if !ok {
		return
	}
	stationID, err := a.resolveAdminStationID(r.Context(), camp.ID, r.URL.Query().Get("station"))
	if err != nil {
		a.internal(w, r, err)
		return
	}
	sh, err := getCollaborativeShowcaseByStation(r.Context(), a.db, camp.ID, stationID)
	if errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, 404, "成果草稿不存在")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}

	if r.Method == http.MethodPost {
		action := r.FormValue("action")
		add := r.FormValue("add_asset_id")
		if len(r.Form["action"]) > 1 || len(r.Form["add_asset_id"]) > 1 || (action != "" && add != "") {
			a.fail(w, r, 400, "请一次只选择一个操作")
			return
		}
		if raw := r.FormValue("showcase_id"); raw != "" && raw != strconv.FormatInt(sh.ID, 10) {
			a.fail(w, r, 409, "编辑对象已变更，请刷新页面后重新确认")
			return
		}
		if add != "" {
			action = "save_draft"
		}
		if (action == "publish" || action == "withdraw") && !a.collaborativeAdminRequireManage(w, r, camp.ID) {
			return
		}
		switch action {
		case "save_draft", "save_and_preview", "publish":
			// All three operations require a valid draft and expected version.
		case "withdraw":
			publishedID, err := parseID(r.FormValue("published_version_id"))
			if err != nil {
				a.fail(w, r, 409, "请刷新页面，核对当前公开版本后再撤回")
				return
			}
			if err := withdrawCollaborativeShowcase(r.Context(), a.db, camp.ID, sh.ID, publishedID, a.now()); err != nil {
				if errors.Is(err, errCollaborativeOptimisticLock) {
					a.fail(w, r, 409, "公开版本已变更，请刷新页面后重新确认")
					return
				}
				a.internal(w, r, err)
				return
			}
			a.audit(r, "collaborative", camp.ID, "撤回展示", sh.ID)
			http.Redirect(w, r, fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d&notice=%s", camp.ID, stationID, url.QueryEscape("已撤回公开发布，草稿和素材已保留")), 303)
			return
		default:
			a.fail(w, r, 400, "无效操作")
			return
		}

		expectedVer, err := strconv.ParseInt(r.FormValue("draft_version"), 10, 64)
		if err != nil || expectedVer < 1 {
			a.fail(w, r, 400, "草稿版本无效，请刷新页面")
			return
		}
		var items []CollaborativeDraftItem
		for _, rawID := range r.Form["item_asset_id"] {
			aid, err := parseID(rawID)
			if err != nil {
				a.fail(w, r, 400, "素材编号无效")
				return
			}
			role := validShowcaseRole(r.FormValue("item_role_" + rawID))
			if role != "gallery" && (!camp.Historical || !sh.IsFinale) {
				a.fail(w, r, 400, "该展示板块仅用于长征路线的全营成果")
				return
			}
			items = append(items, CollaborativeDraftItem{
				AssetID: aid,
				Role:    role,
				Caption: r.FormValue("item_caption_" + rawID),
			})
		}
		var coverID int64
		if raw := r.FormValue("cover_asset_id"); raw != "" {
			coverID, err = parseID(raw)
			if err != nil {
				a.fail(w, r, 400, "封面编号无效")
				return
			}
		}
		sh.DraftTitle = r.FormValue("draft_title")
		sh.DraftSummary = r.FormValue("draft_summary")
		sh.DraftProcess = r.FormValue("draft_process")
		sh.DraftReflection = r.FormValue("draft_reflection")
		sh.DraftCoverAssetID = coverID

		if add != "" {
			id, err := parseID(add)
			if err != nil {
				a.fail(w, r, 400, "素材编号无效")
				return
			}
			ast, err := getCollaborativeAsset(r.Context(), a.db, camp.ID, id)
			if errors.Is(err, sql.ErrNoRows) || (err == nil && ast.StationID != stationID) {
				a.fail(w, r, 409, "候选素材已变更，请刷新页面后重新确认")
				return
			}
			if err != nil {
				a.internal(w, r, err)
				return
			}
			items = append(items, CollaborativeDraftItem{AssetID: id, Role: "gallery"})
			if sh.DraftCoverAssetID == 0 && ast.Kind == "image" {
				sh.DraftCoverAssetID = id
			}
			ensureCollaborativeDraftTitle(&sh)
		}
		if action == "publish" {
			if _, err := saveAndPublishCollaborativeShowcase(r.Context(), a.db, camp, sh, expectedVer, items, a.now()); err != nil {
				if errors.Is(err, errCollaborativeOptimisticLock) || errors.Is(err, errCollaborativeAssetMissing) {
					a.fail(w, r, 409, err.Error())
					return
				}
				a.fail(w, r, 400, err.Error())
				return
			}
			a.audit(r, "collaborative", camp.ID, "发布成果", sh.ID)
			http.Redirect(w, r, fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d&notice=%s", camp.ID, stationID, url.QueryEscape("成果已公开发布")), 303)
			return
		}
		if err := saveCollaborativeShowcaseDraft(r.Context(), a.db, sh, expectedVer, items, a.now()); err != nil {
			if errors.Is(err, errCollaborativeOptimisticLock) || errors.Is(err, errCollaborativeAssetMissing) {
				a.fail(w, r, 409, err.Error())
				return
			}
			a.internal(w, r, err)
			return
		}
		a.audit(r, "collaborative", camp.ID, "保存草稿", sh.ID)
		if action == "save_draft" {
			http.Redirect(w, r, fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d&notice=%s", camp.ID, stationID, url.QueryEscape("草稿已保存，线上公开版本不受影响")), 303)
			return
		}
		http.Redirect(w, r, fmt.Sprintf("/admin/collaborative/publish/preview?campaign=%d&station=%d", camp.ID, stationID), 303)
		return
	}

	page, err := a.collaborativeAdminBasePage(r.Context(), camp, "publish", "/admin/collaborative/publish", "草稿与发布 · "+camp.Title)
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
	for _, sv := range views {
		if sv.Station.ID == stationID {
			page.Current = sv
			break
		}
	}
	page.Showcase = sh
	entries, err := a.buildCollaborativeDraftEntries(r.Context(), camp.ID, sh)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	page.DraftEntries = entries
	candidates, err := listCollaborativeAssets(r.Context(), a.db, CollaborativeAssetFilter{CampaignID: camp.ID, StationID: stationID})
	if err != nil {
		a.internal(w, r, err)
		return
	}
	page.Assets = candidates
	a.collaborativeRender(w, r, "collaborative_admin_publish", page, 200)
}

func (a *App) collaborativeAdminPublishPreview(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.collaborativeAdminCampaignFromQuery(w, r)
	if !ok {
		return
	}
	stationID, err := a.resolveAdminStationID(r.Context(), camp.ID, r.URL.Query().Get("station"))
	if err != nil {
		a.internal(w, r, err)
		return
	}
	sh, err := getCollaborativeShowcaseByStation(r.Context(), a.db, camp.ID, stationID)
	if errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, 404, "成果草稿不存在")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	page, err := a.collaborativeAdminBasePage(r.Context(), camp, "publish", "/admin/collaborative/publish", "草稿内部预览 · "+sh.StationName)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	page.Showcase = sh
	entries, err := a.buildCollaborativeDraftEntries(r.Context(), camp.ID, sh)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	page.DraftEntries = entries
	if camp.Historical && sh.Scope == "camp" {
		pubItems := make([]CollaborativePublishItem, 0, len(entries))
		for _, e := range entries {
			pubItems = append(pubItems, CollaborativePublishItem{
				ID:           e.Asset.ID,
				Role:         e.Role,
				Kind:         e.Asset.Kind,
				Title:        e.Asset.Title,
				Body:         e.Asset.Body,
				Caption:      e.Caption,
				OriginalName: e.Asset.OriginalName,
			})
		}
		page.FinaleSections = buildFinaleSections(pubItems)
	}
	a.collaborativeRender(w, r, "collaborative_admin_preview", page, 200)
}
