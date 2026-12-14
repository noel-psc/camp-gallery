package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type collaborativeStationView struct {
	Station    CollaborativeStation
	PinX, PinY int
	Group      *CollaborativeGroup
	Badge      string
	Published  bool
	Version    CollaborativePublishVersion
}

type collaborativeFinaleSection struct {
	Role  string
	Label string
	Items []CollaborativePublishItem
}

type collaborativePage struct {
	SessionTask string

	Title, ActiveNav, CSRF, Notice, Error string
	Campaign                              CollaborativeCampaign
	SharePath                             string
	IsStudentSpace                        bool
	StatsStudents, StatsGroups            int
	StatsStations                         int
	Stations                              []collaborativeStationView
	PolylinePoints                        string
	ActiveStationNo                       int
	FirstGroupStationNo                   int
	Current                               collaborativeStationView
	PrevStation, NextStation              *CollaborativeStation
	FinaleSections                        []collaborativeFinaleSection
	Groups                                []CollaborativeGroup
	GroupFilter, StationFilter            int

	Student         CollaborativeStudent
	Group           CollaborativeGroup
	Station         CollaborativeStation
	Editable        bool
	Assets          []CollaborativeAsset
	Now             time.Time
	RequestID       string
	UploadTimeoutMS int64
	MaxUploadMB     int64

	// Admin fields
	Campaigns        []CollaborativeCampaign
	CurrentAdminPath string
	FreeSpace        string
	PublicShareURL   string
	RosterText       string
	RosterSources    []Activity
	RosterSourceID   int64
	Preview          *CollaborativeRosterPreview
	Students         []CollaborativeStudent
	Search           string
	ClassFilter      string
	Classes          []string
	Submission       string
	Progress         map[int64]submissionProgress
	OnlyShare        bool
	Inbox            collaborativeInboxPager
	StationIDFilter  int64
	GroupIDFilter    int64
	StudentIDFilter  int64
	KindFilter       string
	SourceFilter     string
	Showcase         CollaborativeShowcase
	DraftEntries     []collaborativeDraftEntry
	Staff            *staffIdentity
	CanManage        bool
}

// In a groups-only course each group owns the slot with its group number.
// Keep that storage detail out of links; route courses retain their original URLs.
func (p *collaborativePage) DetailURL(no int) string {
	if !p.Campaign.GroupsOnly {
		return p.SharePath + "/station/" + strconv.Itoa(no)
	}
	if no == p.Campaign.FinaleNo {
		return p.SharePath + "/finale"
	}
	return p.SharePath + "/group/" + strconv.Itoa(no)
}

func (p *collaborativePage) PresentURL(no int) string {
	path := p.SharePath + "/present"
	switch {
	case no == 0:
		return path
	case !p.Campaign.GroupsOnly:
		return path + "?station=" + strconv.Itoa(no)
	case no == p.Campaign.FinaleNo:
		return path + "?finale=1"
	default:
		return path + "?group=" + strconv.Itoa(no)
	}
}

type collaborativeDraftEntry struct {
	Missing bool
	Asset   CollaborativeAsset
	Role    string
	Caption string
}

func (a *App) collaborativeTemplateFuncs() template.FuncMap {
	return template.FuncMap{
		"useWorkOSS":    func() bool { return a.objects != nil },
		"useOSSTiles":   func() bool { return a.tileSigner != nil },
		"useRouteTiles": func() bool { return a.tileSigner != nil && len(a.tileSigner.route) > 0 },
		"asset": func(name string) string {
			if hash, ok := a.assetHashes[name]; ok {
				return fmt.Sprintf("/static/%s?v=%s", name, hash)
			}
			return "/static/" + name
		},
		"dateLabel": func(value string) string {
			for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
				if t, err := time.Parse(layout, value); err == nil {
					return t.In(shanghai).Format("01月02日 15:04")
				}
			}
			return value
		},
		"addInt": func(x, y int) int { return x + y },
		"dict": func(pairs ...any) map[string]any {
			out := make(map[string]any, len(pairs)/2)
			for i := 0; i+1 < len(pairs); i += 2 {
				if k, ok := pairs[i].(string); ok {
					out[k] = pairs[i+1]
				}
			}
			return out
		},
		"selectedID": func(v, target int64) bool { return v == target },
		"mapLabelX": func(st CollaborativeStation) int {
			switch st.StationNo {
			case 6, 9:
				return st.MapX - 22
			case 7:
				return st.MapX + 22
			case 10:
				return st.MapX + 24
			default:
				return st.MapX
			}
		},
		"mapLabelY": func(st CollaborativeStation) int {
			switch st.StationNo {
			case 5:
				return st.MapY - 26
			case 6, 7, 9, 10:
				return st.MapY + 7
			default:
				return st.MapY + 42
			}
		},
		"mapLabelAnchor": func(st CollaborativeStation) string {
			switch st.StationNo {
			case 6, 9:
				return "end"
			case 7, 10:
				return "start"
			default:
				return "middle"
			}
		},
	}
}

func (a *App) registerCollaborative() error {
	funcs := a.collaborativeTemplateFuncs()
	for _, name := range []string{"collaborative_route", "collaborative_station", "collaborative_works", "collaborative_about", "collaborative_space", "collaborative_error"} {
		t, err := template.New("collaborative_base.html").Funcs(funcs).ParseFS(assets, "templates/collaborative_base.html", "templates/"+name+".html")
		if err != nil {
			return err
		}
		a.collaborativeViews[name] = t
	}
	for _, name := range []string{"collaborative_present", "collaborative_book"} {
		t, err := template.New(name+".html").Funcs(funcs).ParseFS(assets, "templates/"+name+".html")
		if err != nil {
			return err
		}
		a.collaborativeViews[name] = t
	}

	if err := a.registerCollaborativeAdmin(funcs); err != nil {
		return err
	}

	a.mux.HandleFunc("GET /collaborative", a.collaborativeEntry)
	a.mux.HandleFunc("GET /c/{share}", a.collaborativeRoute)
	a.mux.HandleFunc("GET /c/{share}/station/{no}", a.collaborativeStationDetail)
	a.mux.HandleFunc("GET /c/{share}/group/{group}", a.collaborativeStationDetail)
	a.mux.HandleFunc("GET /c/{share}/finale", a.collaborativeStationDetail)
	a.mux.HandleFunc("GET /c/{share}/works", a.collaborativeWorks)
	a.mux.HandleFunc("GET /c/{share}/about", a.collaborativeAbout)
	a.mux.HandleFunc("GET /c/{share}/present", a.collaborativePresent)
	a.mux.HandleFunc("GET /c/{share}/book", a.collaborativeBook)
	a.mux.HandleFunc("GET /c/{share}/book/share.png", a.collaborativeBookQR)
	a.mux.HandleFunc("GET /c/{share}/media/{publicID}", a.collaborativePublicMedia)

	a.mux.HandleFunc("GET /m/{token}", a.collaborativeStudentSpace)
	a.mux.HandleFunc("POST /m/{token}/upload", a.collaborativeStudentUpload)
	a.mux.HandleFunc("POST /m/{token}/assets/{id}", a.collaborativeStudentEditAsset)
	a.mux.HandleFunc("GET /m/{token}/media/{id}", a.collaborativeStudentMedia)
	return nil
}

func (a *App) collaborativeRender(w http.ResponseWriter, r *http.Request, name string, page collaborativePage, code int) {
	standalone := name == "collaborative_present" || name == "collaborative_book"
	if !standalone {
		page.CSRF = a.csrfToken(w, r)
	}
	page.UploadTimeoutMS = (a.cfg.UploadTimeout + time.Minute).Milliseconds()
	page.MaxUploadMB = a.cfg.MaxUploadBytes >> 20
	page.Now = a.now()
	if page.Title == "" {
		page.Title = page.Campaign.Title
	}
	if page.Notice == "" {
		page.Notice = truncate(r.URL.Query().Get("notice"), 200)
	}
	if code == http.StatusOK && a.renderFrontend(w, r, "collaborative", page.Campaign.ID, name, &page) {
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	entry := "collaborative_base.html"
	if standalone {
		entry = name + ".html"
	} else if strings.HasPrefix(name, "collaborative_admin") {
		entry = "collaborative_admin_base.html"
	}
	if err := a.collaborativeViews[name].ExecuteTemplate(w, entry, &page); err != nil {
		a.logger.Error("collaborative render failed", "page", name, "error", err)
	}
}

func (a *App) collaborativeFail(w http.ResponseWriter, r *http.Request, sharePath string, code int, msg string) {
	if wantsJSON(r) {
		writeAPIError(w, code, msg, "")
		return
	}
	a.collaborativeRender(w, r, "collaborative_error", collaborativePage{Title: "请稍等 · 协作项目", Error: msg, SharePath: sharePath}, code)
}

func (a *App) loadCollaborativeRouteBundle(ctx context.Context, camp CollaborativeCampaign, withItems bool) ([]collaborativeStationView, []CollaborativeGroup, string, int, error) {
	stations, err := listCollaborativeStationsByHistory(ctx, a.db, camp.ID)
	if err != nil {
		return nil, nil, "", 0, err
	}
	groups, err := listCollaborativeGroups(ctx, a.db, camp.ID)
	if err != nil {
		return nil, nil, "", 0, err
	}
	groupByStation := make(map[int64]*CollaborativeGroup, len(groups))
	for i := range groups {
		groupByStation[groups[i].StationID] = &groups[i]
	}
	showcases, err := listCollaborativeShowcases(ctx, a.db, camp.ID)
	if err != nil {
		return nil, nil, "", 0, err
	}
	showcaseByStation := make(map[int64]CollaborativeShowcase, len(showcases))
	for _, sh := range showcases {
		showcaseByStation[sh.StationID] = sh
	}

	versionsByID, err := loadCollaborativePublishedVersionsMap(ctx, a.db, camp.ID, withItems)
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
			if camp.Historical && st.StationNo <= len(defaultCollaborativeStations) {
				// Editors move labels, not the historical landmarks.
				pin := defaultCollaborativeStations[st.StationNo-1]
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
	camp, err := getDefaultCollaborativeCampaign(r.Context(), a.db)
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

func (a *App) collaborativeCampaignFromPath(w http.ResponseWriter, r *http.Request) (CollaborativeCampaign, bool) {
	camp, err := getCollaborativeCampaignByShare(r.Context(), a.db, r.PathValue("share"))
	if errors.Is(err, sql.ErrNoRows) {
		a.collaborativeFail(w, r, "", 404, "没有找到这个活动成果页面，请核对分享链接或二维码")
		return CollaborativeCampaign{}, false
	}
	if err != nil {
		a.internal(w, r, err)
		return CollaborativeCampaign{}, false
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

func collaborativeGroupSlot(camp *CollaborativeCampaign, raw string) int {
	no, err := strconv.Atoi(raw)
	if err != nil || !camp.GroupsOnly || no < 1 || no > camp.GroupCount {
		return 0
	}
	return no
}

func collaborativeSelectedStation(r *http.Request, camp *CollaborativeCampaign, views []collaborativeStationView) int {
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

func buildStationNeighbors(views []collaborativeStationView, stationNo int) (current collaborativeStationView, prev, next *CollaborativeStation, found bool) {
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

func buildFinaleSections(items []CollaborativePublishItem) []collaborativeFinaleSection {
	byRole := map[string][]CollaborativePublishItem{}
	for _, it := range items {
		role := validShowcaseRole(it.Role)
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
		title, active = fmt.Sprintf("第%d站 %s", no, title), "route"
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

func (a *App) collaborativeWorks(w http.ResponseWriter, r *http.Request) {
	if camp, ok := a.collaborativeCampaignFromPath(w, r); ok {
		a.collaborativeWorksPage(w, r, camp)
	}
}

func (a *App) collaborativeWorksPage(w http.ResponseWriter, r *http.Request, camp CollaborativeCampaign) {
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
	item, err := getCollaborativePublishedItemByShare(r.Context(), a.db, r.PathValue("share"), r.PathValue("publicID"))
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
