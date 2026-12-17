package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"sweet-camp/internal/collaborative"
)

func (a *App) buildCollaborativeDraftEntries(ctx context.Context, camp *collaborative.Campaign, sh collaborative.Showcase) ([]collaborativeDraftEntry, error) {
	draftItems := collaborative.DecodeDraftItems(sh.DraftItemsJSON)
	out := make([]collaborativeDraftEntry, 0, len(draftItems))
	for _, it := range draftItems {
		ast, err := collaborative.GetAsset(ctx, a.db, camp.ID, it.AssetID)
		if errors.Is(err, sql.ErrNoRows) {
			out = append(out, collaborativeDraftEntry{Missing: true, Asset: collaborative.Asset{ID: it.AssetID, Title: "原素材已移除，请返回草稿核对"}, Role: collaborative.ValidShowcaseRole(it.Role)})
			continue
		}
		if err != nil {
			return nil, err
		}
		// Older group files can have a station but no separate group ID.
		stationOnly := ast.Scope == "group" && ast.GroupID == 0 && ast.StudentID == 0
		if sh.Scope == "group" && (camp.Historical || ast.StudentID != 0) && (ast.StationID != sh.StationID || (!stationOnly && ast.GroupID != sh.GroupID)) {
			out = append(out, collaborativeDraftEntry{Missing: true, Asset: collaborative.Asset{ID: it.AssetID, Title: "素材不属于本组，请重新选取"}})
			continue
		}
		out = append(out, collaborativeDraftEntry{Asset: ast, Role: collaborative.ValidShowcaseRole(it.Role), Caption: it.Caption})
	}
	return out, nil
}

func (a *App) resolveAdminStationID(ctx context.Context, campID int64, raw string) (int64, error) {
	if raw != "" {
		if id, err := parseID(raw); err == nil {
			return id, nil
		}
	}
	// The first lesson need not have a draft. Start with the first group.
	group, err := collaborative.GetGroupByNo(ctx, a.db, campID, 1)
	return group.StationID, err
}

func publicationSaved(w http.ResponseWriter, r *http.Request, target string) {
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "redirect": target})
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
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
	sh, err := collaborative.GetShowcaseByStation(r.Context(), a.db, camp.ID, stationID)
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
			if err := collaborative.WithdrawShowcase(r.Context(), a.db, camp.ID, sh.ID, publishedID, a.now()); err != nil {
				if errors.Is(err, collaborative.ErrOptimisticLock) {
					a.fail(w, r, 409, "公开版本已变更，请刷新页面后重新确认")
					return
				}
				a.internal(w, r, err)
				return
			}
			a.audit(r, "collaborative", camp.ID, "撤回展示", sh.ID)
			publicationSaved(w, r, fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d&notice=%s", camp.ID, stationID, url.QueryEscape("已撤回公开发布，草稿和素材已保留")))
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
		var items []collaborative.DraftItem
		for _, rawID := range r.Form["item_asset_id"] {
			aid, err := parseID(rawID)
			if err != nil {
				a.fail(w, r, 400, "素材编号无效")
				return
			}
			role := collaborative.ValidShowcaseRole(r.FormValue("item_role_" + rawID))
			if role != "gallery" && (!camp.Historical || !sh.IsFinale) {
				a.fail(w, r, 400, "该展示板块仅用于长征路线的全营成果")
				return
			}
			items = append(items, collaborative.DraftItem{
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
			ast, err := collaborative.GetAsset(r.Context(), a.db, camp.ID, id)
			if errors.Is(err, sql.ErrNoRows) || (err == nil && ast.StationID != stationID) {
				a.fail(w, r, 409, "候选素材已变更，请刷新页面后重新确认")
				return
			}
			if err != nil {
				a.internal(w, r, err)
				return
			}
			items = append(items, collaborative.DraftItem{AssetID: id, Role: "gallery"})
			if sh.DraftCoverAssetID == 0 && ast.Kind == "image" {
				sh.DraftCoverAssetID = id
			}
			ensureCollaborativeDraftTitle(&sh)
		}
		if action == "publish" {
			if _, err := collaborative.SaveAndPublishShowcase(r.Context(), a.db, camp, sh, expectedVer, items, a.now()); err != nil {
				if errors.Is(err, collaborative.ErrOptimisticLock) || errors.Is(err, collaborative.ErrAssetMissing) || errors.Is(err, collaborative.ErrAssetNotReviewed) {
					a.fail(w, r, 409, err.Error())
					return
				}
				a.fail(w, r, 400, err.Error())
				return
			}
			a.audit(r, "collaborative", camp.ID, "发布成果", sh.ID)
			publicationSaved(w, r, fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d&notice=%s", camp.ID, stationID, url.QueryEscape("成果已公开发布")))
			return
		}
		if err := collaborative.SaveShowcaseDraft(r.Context(), a.db, sh, expectedVer, items, a.now()); err != nil {
			if errors.Is(err, collaborative.ErrOptimisticLock) || errors.Is(err, collaborative.ErrAssetMissing) {
				a.fail(w, r, 409, err.Error())
				return
			}
			a.internal(w, r, err)
			return
		}
		a.audit(r, "collaborative", camp.ID, "保存草稿", sh.ID)
		if action == "save_draft" {
			publicationSaved(w, r, fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d&notice=%s", camp.ID, stationID, url.QueryEscape("草稿已保存，公开页不变。")))
			return
		}
		publicationSaved(w, r, fmt.Sprintf("/admin/collaborative/publish/preview?campaign=%d&station=%d", camp.ID, stationID))
		return
	}

	page, err := a.collaborativeAdminBasePage(r.Context(), camp, "publish", "展示 · "+camp.Title)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	page.Showcase = sh
	if err := a.loadCollaborativeEditorStations(r.Context(), &page); err != nil {
		a.internal(w, r, err)
		return
	}
	entries, err := a.buildCollaborativeDraftEntries(r.Context(), &camp, sh)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	page.DraftEntries = entries
	if !camp.Archived {
		page.Assets, err = collaborative.ListAssets(r.Context(), a.db, collaborative.AssetFilter{CampaignID: camp.ID, StationID: stationID})
		if err != nil {
			a.internal(w, r, err)
			return
		}
	}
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
	sh, err := collaborative.GetShowcaseByStation(r.Context(), a.db, camp.ID, stationID)
	if errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, 404, "成果草稿不存在")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	page, err := a.collaborativeAdminBasePage(r.Context(), camp, "publish", "草稿预览 · "+sh.StationName)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	page.Showcase = sh
	entries, err := a.buildCollaborativeDraftEntries(r.Context(), &camp, sh)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	page.DraftEntries = entries
	if camp.Historical && sh.Scope == "camp" {
		pubItems := make([]collaborative.PublishItem, 0, len(entries))
		for _, e := range entries {
			pubItems = append(pubItems, collaborative.PublishItem{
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
