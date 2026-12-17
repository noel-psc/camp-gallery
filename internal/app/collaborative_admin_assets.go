package app

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/identity"
)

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
	students, err := collaborative.ListStudents(r.Context(), a.db, camp.ID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	page.Students = students
	page.StudentIDFilter, _ = parseID(r.URL.Query().Get("student"))
	page.GroupIDFilter, _ = parseID(r.URL.Query().Get("group"))
	page.RequestID = identity.Token()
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
	students, err := collaborative.ListStudents(r.Context(), a.db, camp.ID)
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
	filter := collaborative.AssetFilter{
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
	page.Assets, err = collaborative.ListAssets(r.Context(), a.db, filter)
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
	if camp.NoFinale && collaborative.ValidShowcaseRole(r.PostForm.Get("role")) != "gallery" {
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
			st, err := collaborative.GetStationByNo(r.Context(), a.db, camp.ID, no)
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
		if collaborative.ValidShowcaseRole(role) != "gallery" && (!camp.Historical || targetStationID != camp.FinaleID) {
			a.fail(w, r, 400, "该展示板块仅用于长征路线的全营成果")
			return
		}
	}
	stationID, changed, err := a.addCollaborativeInboxDrafts(r.Context(), camp.ID, ids, targetStationID, role)
	if errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, 404, "素材或成果草稿不存在")
		return
	}
	if errors.Is(err, collaborative.ErrOptimisticLock) || errors.Is(err, collaborative.ErrAssetMissing) {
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
	ast, err := collaborative.GetAsset(r.Context(), a.db, camp.ID, assetID)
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
	ast, err := collaborative.GetAsset(r.Context(), a.db, camp.ID, assetID)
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
