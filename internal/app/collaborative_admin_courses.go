package app

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/session"
	"sweet-camp/internal/textutil"
)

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
				title, textutil.Truncate(r.FormValue("subtitle"), 120), strings.TrimSpace(r.FormValue("intro")),
				textutil.Truncate(r.FormValue("activity_date"), 80), deadline.Format(time.RFC3339), session.Flag(!camp.GroupsOnly && r.FormValue("map_enabled") == "1"),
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
			course, err := readCourse(r.PostForm, collaborative.Course{Groups: 9, Stations: 10})
			if err != nil {
				a.fail(w, r, 400, err.Error())
				return
			}
			cfg := collaborative.NewCampaign(course)
			cfg.Title, cfg.Deadline = title, deadline.Format(time.RFC3339)
			cfg.ActivityDate, cfg.IsDefault = textutil.Truncate(r.FormValue("activity_date"), 80), r.FormValue("is_default") == "1"
			newID, err := collaborative.SeedCampaignTx(tx, cfg)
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
		if r.FormValue("from") == "desk" {
			http.Redirect(w, r, fmt.Sprintf("/admin/sessions/collaborative/%d?notice=%s", camp.ID, url.QueryEscape(notice)), 303)
			return
		}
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
		name := textutil.Truncate(r.FormValue("name"), 40)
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
			name, histOrder, textutil.Truncate(r.FormValue("hist_time"), 80), textutil.Truncate(r.FormValue("location"), 120),
			mapX, mapY, strings.TrimSpace(r.FormValue("story")), textutil.Truncate(r.FormValue("source_label"), 120),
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
		name := textutil.Truncate(r.FormValue("name"), 40)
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
