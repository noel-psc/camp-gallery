package app

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"time"

	"sweet-camp/internal/collaborative"
)

func (a *App) finishCollaborativeUpload(w http.ResponseWriter, r *http.Request, target collaborativeUploadTarget, saved []collaborative.Asset, autoDraft bool) {
	if target.IsTeacher {
		action := "教师代传素材"
		if target.Campaign.Historical {
			action = "提交站点作品"
			target.RedirectURL += "&station=" + strconv.FormatInt(target.StationID, 10)
		}
		for _, item := range saved {
			a.audit(r, "collaborative", target.Campaign.ID, action, item.ID)
		}
	}
	warning := ""
	if target.AllowAutoDraft && autoDraft {
		if err := a.appendAssetsToDraft(r.Context(), target.Campaign.ID, target.StationID, saved, a.now()); err != nil {
			a.logger.Warn("auto append draft failed", "station_id", target.StationID, "error", err)
			warning = "请到收件页核对并补选，无需重新上传。"
		}
	}
	if wantsJSON(r) {
		ids := make([]struct{ ID int64 }, len(saved))
		for i := range saved {
			ids[i].ID = saved[i].ID
		}
		writeJSON(w, 200, map[string]any{"ok": true, "count": len(saved), "assets": ids, "redirect": target.RedirectURL, "draft_warning": warning})
		return
	}
	if warning != "" {
		a.collaborativeFail(w, r, "", 409, "素材已保存，但未加入草稿。"+warning)
		return
	}
	http.Redirect(w, r, target.RedirectURL, 303)
}

func (a *App) appendAssetsToDraft(ctx context.Context, campaignID, stationID int64, assets []collaborative.Asset, now time.Time) error {
	sh, err := collaborative.GetShowcaseByStation(ctx, a.db, campaignID, stationID)
	if err != nil {
		return err
	}
	items := collaborative.DecodeDraftItems(sh.DraftItemsJSON)
	before := len(items)
	for _, ast := range assets {
		if slices.ContainsFunc(items, func(item collaborative.DraftItem) bool { return item.AssetID == ast.ID }) {
			continue
		}
		items = append(items, collaborative.DraftItem{AssetID: ast.ID, Role: "gallery"})
		if sh.DraftCoverAssetID == 0 && ast.Kind == "image" {
			sh.DraftCoverAssetID = ast.ID
		}
	}
	if len(items) == before {
		return nil
	}
	ensureCollaborativeDraftTitle(&sh)
	return collaborative.SaveShowcaseDraft(ctx, a.db, sh, sh.DraftVersion, items, now)
}

func ensureCollaborativeDraftTitle(sh *collaborative.Showcase) {
	if sh.DraftTitle == "" {
		if sh.GroupsOnly {
			sh.DraftTitle = sh.StationName
			if !sh.IsFinale {
				sh.DraftTitle += "成果"
			}
		} else if sh.GroupName != "" {
			sh.DraftTitle = sh.GroupName + " · " + sh.StationName + "成果"
		} else {
			sh.DraftTitle = sh.StationName + "全营成果"
		}
	}
}
