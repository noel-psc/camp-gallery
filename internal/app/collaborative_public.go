package app

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"sweet-camp/internal/collaborative"
)

func (a *App) collaborativeWorks(w http.ResponseWriter, r *http.Request) {
	if camp, ok := a.collaborativeCampaignFromPath(w, r); ok {
		a.collaborativeWorksPage(w, r, camp)
	}
}

func (a *App) collaborativeWorksPage(w http.ResponseWriter, r *http.Request, camp collaborative.Campaign) {
	views, groups, _, students, err := a.loadCollaborativeRouteBundle(r.Context(), camp, true)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	query := r.URL.Query()
	groupFilter, _ := strconv.Atoi(query.Get("group"))
	var stationFilter int
	if !camp.GroupsOnly {
		stationFilter, _ = strconv.Atoi(query.Get("station"))
	}
	kind := query.Get("kind")
	if kind != "image" && kind != "video" && kind != "doc" && kind != "note" {
		kind = ""
	}
	a.collaborativeRender(w, r, "collaborative_works", collaborativePage{
		Title:         "小组作品 · " + camp.Title,
		ActiveNav:     "works",
		Campaign:      camp,
		SharePath:     "/c/" + url.PathEscape(camp.ShareToken),
		Stations:      views,
		Groups:        groups,
		StatsStudents: students,
		KindFilter:    kind,
		GroupFilter:   groupFilter,
		StationFilter: stationFilter,
	}, 200)
}

func (a *App) collaborativeAbout(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.collaborativeCampaignFromPath(w, r)
	if !ok {
		return
	}
	a.collaborativeRender(w, r, "collaborative_about", collaborativePage{
		Title:     "关于课程 · " + camp.Title,
		ActiveNav: "about",
		Campaign:  camp,
		SharePath: "/c/" + url.PathEscape(camp.ShareToken),
	}, 200)
}

func (a *App) collaborativePresent(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.collaborativeCampaignFromPath(w, r)
	if !ok {
		return
	}
	sharePath := "/c/" + url.PathEscape(camp.ShareToken)
	views, _, _, _, err := a.loadCollaborativeRouteBundle(r.Context(), camp, true)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if len(views) == 0 {
		a.collaborativeFail(w, r, sharePath, 404, "暂无可展示内容")
		return
	}
	no := collaborativeSelectedStation(r, &camp, views)
	current, prev, next, found := buildStationNeighbors(views, no)
	if !found {
		a.collaborativeFail(w, r, sharePath, 404, "没有找到这份成果")
		return
	}
	var firstGroupStationNo int
	for i := range views {
		if views[i].Group != nil {
			firstGroupStationNo = views[i].Station.StationNo
			break
		}
	}
	var sections []collaborativeFinaleSection
	if camp.Historical && current.Station.IsFinale && current.Published {
		sections = buildFinaleSections(current.Version.Items)
	}
	a.collaborativeRender(w, r, "collaborative_present", collaborativePage{
		Title:               "课堂投屏 · " + current.Station.Name,
		Campaign:            camp,
		SharePath:           sharePath,
		Stations:            views,
		Current:             current,
		PrevStation:         prev,
		NextStation:         next,
		FinaleSections:      sections,
		FirstGroupStationNo: firstGroupStationNo,
	}, 200)
}

func (a *App) collaborativeBook(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.collaborativeCampaignFromPath(w, r)
	if !ok {
		return
	}
	views, _, _, _, err := a.loadCollaborativeRouteBundle(r.Context(), camp, true)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	published := views[:0]
	for _, v := range views {
		if v.Published {
			published = append(published, v)
		}
	}
	path := "/c/" + url.PathEscape(camp.ShareToken)
	a.collaborativeRender(w, r, "collaborative_book", collaborativePage{
		Campaign: camp, Stations: published, SharePath: path,
		PublicShareURL: strings.TrimRight(a.cfg.PublicBaseURL, "/") + path,
	}, http.StatusOK)
}

func (a *App) collaborativePublicMedia(w http.ResponseWriter, r *http.Request) {
	item, err := collaborative.GetPublishedItemByShare(r.Context(), a.db, r.PathValue("share"), r.PathValue("publicID"))
	if errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, 404, "没有找到这件已发布的成果文件")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if item.Filename == "" {
		a.fail(w, r, 404, "该内容为文字记录")
		return
	}
	a.serveCollaborativeFile(w, r, item.CampaignID, item.Filename, item.PreviewFilename, item.OriginalName, item.MimeType, item.PublicID, false)
}
