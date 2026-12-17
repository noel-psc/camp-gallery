package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"sweet-camp/internal/collaborative"
)

func (a *App) loadCollaborativeRouteBundle(ctx context.Context, camp collaborative.Campaign, withItems bool) ([]collaborativeStationView, []collaborative.Group, string, int, error) {
	stations, err := collaborative.ListStationsByHistory(ctx, a.db, camp.ID)
	if err != nil {
		return nil, nil, "", 0, err
	}
	groups, err := collaborative.ListGroups(ctx, a.db, camp.ID)
	if err != nil {
		return nil, nil, "", 0, err
	}
	groupByStation := make(map[int64]*collaborative.Group, len(groups))
	for i := range groups {
		groupByStation[groups[i].StationID] = &groups[i]
	}
	showcases, err := collaborative.ListShowcases(ctx, a.db, camp.ID)
	if err != nil {
		return nil, nil, "", 0, err
	}
	showcaseByStation := make(map[int64]collaborative.Showcase, len(showcases))
	for _, sh := range showcases {
		showcaseByStation[sh.StationID] = sh
	}

	versionsByID, err := collaborative.LoadPublishedVersionsMap(ctx, a.db, camp.ID, withItems)
	if err != nil {
		return nil, nil, "", 0, err
	}

	var pts []string
	views := make([]collaborativeStationView, 0, len(stations))
	for _, st := range stations {
		grp := groupByStation[st.ID]
		sh := showcaseByStation[st.ID]
		sv := collaborativeStationView{Station: st, Group: grp}
		if camp.GroupsOnly {
			sv.Badge = st.Name
		} else {
			sv.Badge = st.DisplayBadge(grp)
		}
		if !withItems && camp.MapEnabled {
			sv.PinX, sv.PinY = st.MapX, st.MapY
			if camp.Historical && st.StationNo <= len(collaborative.DefaultStations) {
				// Editors move labels, not the historical landmarks.
				pin := collaborative.DefaultStations[st.StationNo-1]
				sv.PinX, sv.PinY = pin.MapX, pin.MapY
			}
			pts = append(pts, fmt.Sprintf("%d,%d", sv.PinX, sv.PinY))
		}
		if sh.PublishedVersionID > 0 {
			if ver, ok := versionsByID[sh.PublishedVersionID]; ok && ver.WithdrawnAt == "" {
				sv.Published = true
				sv.Version = ver
			}
		}
		views = append(views, sv)
	}
	var studentCount int
	if err := a.db.QueryRowContext(ctx, "SELECT count(*) FROM session_students WHERE campaign_id=?", camp.ID).Scan(&studentCount); err != nil {
		return nil, nil, "", 0, err
	}
	return views, groups, strings.Join(pts, " "), studentCount, nil
}

func (a *App) collaborativeEntry(w http.ResponseWriter, r *http.Request) {
	camp, err := collaborative.GetDefaultCampaign(r.Context(), a.db)
	if errors.Is(err, sql.ErrNoRows) {
		a.collaborativeFail(w, r, "", 200, "协作项目正在准备中，敬请期待。")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	http.Redirect(w, r, "/c/"+url.PathEscape(camp.ShareToken), http.StatusSeeOther)
}

func (a *App) collaborativeCampaignFromPath(w http.ResponseWriter, r *http.Request) (collaborative.Campaign, bool) {
	var camp collaborative.Campaign
	var err error
	if raw := r.PathValue("courseID"); raw != "" {
		id, parseErr := parseID(raw)
		if parseErr != nil {
			a.fail(w, r, 404, "没有找到本期活动")
			return camp, false
		}
		if !a.collaborativeAdminRequireMember(w, r, id) {
			return camp, false
		}
		camp, err = collaborative.GetCampaignByID(r.Context(), a.db, id)
	} else {
		camp, err = collaborative.GetCampaignByShare(r.Context(), a.db, r.PathValue("share"))
	}
	if errors.Is(err, sql.ErrNoRows) {
		a.collaborativeFail(w, r, "", 404, "没有找到这个活动成果页面，请核对分享链接或二维码")
		return collaborative.Campaign{}, false
	}
	if err != nil {
		a.internal(w, r, err)
		return collaborative.Campaign{}, false
	}
	return camp, true
}

func (a *App) collaborativeRoute(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.collaborativeCampaignFromPath(w, r)
	if !ok {
		return
	}
	if camp.GroupsOnly {
		a.collaborativeWorksPage(w, r, camp)
		return
	}
	views, groups, poly, studentCount, err := a.loadCollaborativeRouteBundle(r.Context(), camp, false)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	activeNo := collaborativeSelectedStation(r, &camp, views)
	sharePath := "/c/" + url.PathEscape(camp.ShareToken)
	title := camp.Title + " · 课程站点"
	if camp.Historical {
		title = camp.Title + " · 长征路线"
	}
	if camp.Historical && camp.MapEnabled && a.tileSigner != nil {
		allowConnection(w, a.tileSigner.origin)
	}
	a.collaborativeRender(w, r, "collaborative_route", collaborativePage{
		Title:           title,
		ActiveNav:       "route",
		Campaign:        camp,
		SharePath:       sharePath,
		StatsStudents:   studentCount,
		StatsGroups:     len(groups),
		StatsStations:   len(views),
		Stations:        views,
		PolylinePoints:  poly,
		ActiveStationNo: activeNo,
	}, 200)
}

func collaborativeGroupSlot(camp *collaborative.Campaign, raw string) int {
	no, err := strconv.Atoi(raw)
	if err != nil || !camp.GroupsOnly || no < 1 || no > camp.GroupCount {
		return 0
	}
	return no
}

func collaborativeSelectedStation(r *http.Request, camp *collaborative.Campaign, views []collaborativeStationView) int {
	query := r.URL.Query()
	if camp.GroupsOnly {
		if query.Get("finale") == "1" {
			return camp.FinaleNo
		}
		if group := query.Get("group"); group != "" {
			return collaborativeGroupSlot(camp, group)
		}
	}
	if n, err := strconv.Atoi(query.Get("station")); err == nil {
		for i := range views {
			if views[i].Station.StationNo == n {
				return n
			}
		}
	}
	if len(views) == 0 {
		return 0
	}
	return views[0].Station.StationNo
}

func buildStationNeighbors(views []collaborativeStationView, stationNo int) (current collaborativeStationView, prev, next *collaborative.Station, found bool) {
	for idx, v := range views {
		if v.Station.StationNo == stationNo {
			current = v
			found = true
			if idx > 0 {
				p := views[idx-1].Station
				prev = &p
			}
			if idx+1 < len(views) {
				n := views[idx+1].Station
				next = &n
			}
			return current, prev, next, true
		}
	}
	return collaborativeStationView{}, nil, nil, false
}

func buildFinaleSections(items []collaborative.PublishItem) []collaborativeFinaleSection {
	byRole := map[string][]collaborative.PublishItem{}
	for _, it := range items {
		role := collaborative.ValidShowcaseRole(it.Role)
		byRole[role] = append(byRole[role], it)
	}
	order := []struct{ Role, Label string }{
		{"big_map", "全营成果大地图"},
		{"group_photo", "集体合影"},
		{"greeting_card", "选定的新年贺卡记录"},
		{"gallery", "共同终点精彩瞬间"},
	}
	sections := make([]collaborativeFinaleSection, 0, len(order))
	for _, def := range order {
		if def.Role == "gallery" && len(byRole["gallery"]) == 0 {
			continue
		}
		sections = append(sections, collaborativeFinaleSection{Role: def.Role, Label: def.Label, Items: byRole[def.Role]})
	}
	return sections
}

func (a *App) collaborativeStationDetail(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.collaborativeCampaignFromPath(w, r)
	if !ok {
		return
	}
	sharePath := "/c/" + url.PathEscape(camp.ShareToken)
	missing := "没有找到这个路线站点"
	if camp.GroupsOnly {
		missing = "没有找到这份成果"
	}
	var no int
	if station := r.PathValue("no"); station != "" {
		no, _ = strconv.Atoi(station)
	} else if group := r.PathValue("group"); group != "" {
		no = collaborativeGroupSlot(&camp, group)
	} else if camp.GroupsOnly {
		no = camp.FinaleNo
	}
	if no < 1 || no > camp.StationCount {
		a.collaborativeFail(w, r, sharePath, 404, missing)
		return
	}
	views, _, _, _, err := a.loadCollaborativeRouteBundle(r.Context(), camp, true)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	current, prev, next, found := buildStationNeighbors(views, no)
	if !found {
		a.collaborativeFail(w, r, sharePath, 404, missing)
		return
	}
	var finaleSections []collaborativeFinaleSection
	if camp.Historical && current.Station.IsFinale && current.Published {
		finaleSections = buildFinaleSections(current.Version.Items)
	}
	title, active := current.Station.Name+" · "+camp.Title, "works"
	if !camp.GroupsOnly {
		title, active = fmt.Sprintf("第%d站 %s", current.Station.HistoryOrder, title), "route"
	}
	a.collaborativeRender(w, r, "collaborative_station", collaborativePage{
		Title:          title,
		ActiveNav:      active,
		Campaign:       camp,
		SharePath:      sharePath,
		Current:        current,
		PrevStation:    prev,
		NextStation:    next,
		FinaleSections: finaleSections,
	}, 200)
}
