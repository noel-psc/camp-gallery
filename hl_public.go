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

type hlStationView struct {
	Station    HLStation
	PinX, PinY int
	Group      *HLGroup
	Badge      string
	Published  bool
	Version    HLPublishVersion
}

type hlFinaleSection struct {
	Role  string
	Label string
	Items []HLPublishItem
}

type hlPage struct {
	SessionTask                           string
	Title, ActiveNav, CSRF, Notice, Error string
	Campaign                              HLCampaign
	SharePath                             string
	IsStudentSpace                        bool
	StatsStudents, StatsGroups            int
	StatsStations                         int
	Stations                              []hlStationView
	PolylinePoints                        string
	ActiveStationNo                       int
	Current                               hlStationView
	PrevStation, NextStation              *HLStation
	FinaleSections                        []hlFinaleSection
	Groups                                []HLGroup
	GroupFilter, StationFilter            int

	Student         HLStudent
	Group           HLGroup
	Station         HLStation
	Editable        bool
	Assets          []HLAsset
	Now             time.Time
	RequestID       string
	UploadTimeoutMS int64
	MaxUploadMB     int64

	// Admin fields
	Campaigns        []HLCampaign
	CurrentAdminPath string
	FreeSpace        string
	PublicShareURL   string
	RosterText       string
	RosterSources    []Activity
	RosterSourceID   int64
	Preview          *HLRosterPreview
	Students         []HLStudent
	Search           string
	ClassFilter      string
	Classes          []string
	Submission       string
	Progress         map[int64]submissionProgress
	OnlyShare        bool
	Inbox            hlInboxPager
	StationIDFilter  int64
	GroupIDFilter    int64
	StudentIDFilter  int64
	KindFilter       string
	SourceFilter     string
	Showcase         HLShowcase
	DraftEntries     []hlDraftEntry
	Staff            *staffIdentity
	CanManage        bool
}

type hlDraftEntry struct {
	Missing bool
	Asset   HLAsset
	Role    string
	Caption string
}

func (a *App) hlTemplateFuncs() template.FuncMap {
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
		"mapLabelX": func(st HLStation) int {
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
		"mapLabelY": func(st HLStation) int {
			switch st.StationNo {
			case 5:
				return st.MapY - 26
			case 6, 7, 9, 10:
				return st.MapY + 7
			default:
				return st.MapY + 42
			}
		},
		"mapLabelAnchor": func(st HLStation) string {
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

func (a *App) registerHL() error {
	funcs := a.hlTemplateFuncs()
	for _, name := range []string{"hl_route", "hl_station", "hl_works", "hl_about", "hl_space", "hl_error"} {
		t, err := template.New("hl_base.html").Funcs(funcs).ParseFS(assets, "templates/hl_base.html", "templates/"+name+".html")
		if err != nil {
			return err
		}
		a.hlViews[name] = t
	}
	for _, name := range []string{"hl_present", "hl_book"} {
		t, err := template.New(name+".html").Funcs(funcs).ParseFS(assets, "templates/"+name+".html")
		if err != nil {
			return err
		}
		a.hlViews[name] = t
	}

	if err := a.registerHLAdmin(funcs); err != nil {
		return err
	}

	a.mux.HandleFunc("GET /honglian", a.hlEntry)
	a.mux.HandleFunc("GET /c/{share}", a.hlRoute)
	a.mux.HandleFunc("GET /c/{share}/station/{no}", a.hlStationDetail)
	a.mux.HandleFunc("GET /c/{share}/works", a.hlWorks)
	a.mux.HandleFunc("GET /c/{share}/about", a.hlAbout)
	a.mux.HandleFunc("GET /c/{share}/present", a.hlPresent)
	a.mux.HandleFunc("GET /c/{share}/book", a.hlBook)
	a.mux.HandleFunc("GET /c/{share}/book/share.png", a.hlBookQR)
	a.mux.HandleFunc("GET /c/{share}/media/{publicID}", a.hlPublicMedia)

	a.mux.HandleFunc("GET /m/{token}", a.hlStudentSpace)
	a.mux.HandleFunc("POST /m/{token}/upload", a.hlStudentUpload)
	a.mux.HandleFunc("POST /m/{token}/assets/{id}", a.hlStudentEditAsset)
	a.mux.HandleFunc("GET /m/{token}/media/{id}", a.hlStudentMedia)
	return nil
}

func (a *App) hlRender(w http.ResponseWriter, r *http.Request, name string, page hlPage, code int) {
	standalone := name == "hl_present" || name == "hl_book"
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
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	entry := "hl_base.html"
	if standalone {
		entry = name + ".html"
	} else if strings.HasPrefix(name, "hl_admin") {
		entry = "hl_admin_base.html"
	}
	if err := a.hlViews[name].ExecuteTemplate(w, entry, page); err != nil {
		a.logger.Error("hl render failed", "page", name, "error", err)
	}
}

func (a *App) hlFail(w http.ResponseWriter, r *http.Request, sharePath string, code int, msg string) {
	if wantsJSON(r) {
		writeAPIError(w, code, msg, "")
		return
	}
	a.hlRender(w, r, "hl_error", hlPage{Title: "请稍等 · 沪皖红联", Error: msg, SharePath: sharePath}, code)
}

func (a *App) loadHLRouteBundle(ctx context.Context, camp HLCampaign, withItems bool) ([]hlStationView, []HLGroup, string, int, error) {
	stations, err := listHLStationsByHistory(ctx, a.db, camp.ID)
	if err != nil {
		return nil, nil, "", 0, err
	}
	groups, err := listHLGroups(ctx, a.db, camp.ID)
	if err != nil {
		return nil, nil, "", 0, err
	}
	groupByStation := make(map[int64]*HLGroup, len(groups))
	for i := range groups {
		groupByStation[groups[i].StationID] = &groups[i]
	}
	showcases, err := listHLShowcases(ctx, a.db, camp.ID)
	if err != nil {
		return nil, nil, "", 0, err
	}
	showcaseByStation := make(map[int64]HLShowcase, len(showcases))
	for _, sh := range showcases {
		showcaseByStation[sh.StationID] = sh
	}

	versionsByID, err := loadHLPublishedVersionsMap(ctx, a.db, camp.ID, withItems)
	if err != nil {
		return nil, nil, "", 0, err
	}

	var pts []string
	views := make([]hlStationView, 0, len(stations))
	for _, st := range stations {
		// Editors move labels, not the course landmarks.
		pin := defaultHLStations[st.StationNo-1]
		pts = append(pts, fmt.Sprintf("%d,%d", pin.MapX, pin.MapY))
		grp := groupByStation[st.ID]
		sh := showcaseByStation[st.ID]
		sv := hlStationView{
			PinX: pin.MapX, PinY: pin.MapY,
			Station: st,
			Group:   grp,
			Badge:   st.DisplayBadge(grp),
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
	if err := a.db.QueryRowContext(ctx, "SELECT count(*) FROM hl_students WHERE campaign_id=?", camp.ID).Scan(&studentCount); err != nil {
		return nil, nil, "", 0, err
	}
	return views, groups, strings.Join(pts, " "), studentCount, nil
}

func (a *App) hlEntry(w http.ResponseWriter, r *http.Request) {
	camp, err := getDefaultHLCampaign(r.Context(), a.db)
	if errors.Is(err, sql.ErrNoRows) {
		a.hlFail(w, r, "", 200, "红联研学营活动正在准备中，敬请期待。")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	http.Redirect(w, r, "/c/"+url.PathEscape(camp.ShareToken), http.StatusSeeOther)
}

func (a *App) hlCampaignFromPath(w http.ResponseWriter, r *http.Request) (HLCampaign, bool) {
	camp, err := getHLCampaignByShare(r.Context(), a.db, r.PathValue("share"))
	if errors.Is(err, sql.ErrNoRows) {
		a.hlFail(w, r, "", 404, "没有找到这个活动成果页面，请核对分享链接或二维码")
		return HLCampaign{}, false
	}
	if err != nil {
		a.internal(w, r, err)
		return HLCampaign{}, false
	}
	return camp, true
}

func (a *App) hlRoute(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.hlCampaignFromPath(w, r)
	if !ok {
		return
	}
	views, groups, poly, studentCount, err := a.loadHLRouteBundle(r.Context(), camp, false)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	activeNo := 1
	if raw := r.URL.Query().Get("station"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 1 && n <= hlMaxStations {
			activeNo = n
		}
	} else if len(views) > 0 {
		activeNo = views[0].Station.StationNo
	}
	sharePath := "/c/" + url.PathEscape(camp.ShareToken)
	if a.tileSigner != nil {
		const header = "Content-Security-Policy"
		policy := w.Header().Get(header)
		if a.objects == nil {
			policy += "; connect-src 'self'"
		}
		w.Header().Set(header, policy+" https://maps.noel-psc.cn")
	}
	a.hlRender(w, r, "hl_route", hlPage{
		Title:           camp.Title + " · 长征路线",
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

func buildStationNeighbors(views []hlStationView, stationNo int) (current hlStationView, prev, next *HLStation, found bool) {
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
	return hlStationView{}, nil, nil, false
}

func buildFinaleSections(items []HLPublishItem) []hlFinaleSection {
	byRole := map[string][]HLPublishItem{}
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
	sections := make([]hlFinaleSection, 0, len(order))
	for _, def := range order {
		if def.Role == "gallery" && len(byRole["gallery"]) == 0 {
			continue
		}
		sections = append(sections, hlFinaleSection{Role: def.Role, Label: def.Label, Items: byRole[def.Role]})
	}
	return sections
}

func (a *App) hlStationDetail(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.hlCampaignFromPath(w, r)
	if !ok {
		return
	}
	sharePath := "/c/" + url.PathEscape(camp.ShareToken)
	no, err := strconv.Atoi(r.PathValue("no"))
	if err != nil || no < 1 || no > hlMaxStations {
		a.hlFail(w, r, sharePath, 404, "没有找到这个路线站点")
		return
	}
	views, _, _, _, err := a.loadHLRouteBundle(r.Context(), camp, true)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	current, prev, next, found := buildStationNeighbors(views, no)
	if !found {
		a.hlFail(w, r, sharePath, 404, "没有找到这个路线站点")
		return
	}
	var finaleSections []hlFinaleSection
	if current.Station.IsFinale && current.Published {
		finaleSections = buildFinaleSections(current.Version.Items)
	}
	a.hlRender(w, r, "hl_station", hlPage{
		Title:          fmt.Sprintf("第%d站 %s · %s", current.Station.StationNo, current.Station.Name, camp.Title),
		ActiveNav:      "route",
		Campaign:       camp,
		SharePath:      sharePath,
		Current:        current,
		PrevStation:    prev,
		NextStation:    next,
		FinaleSections: finaleSections,
	}, 200)
}

func (a *App) hlWorks(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.hlCampaignFromPath(w, r)
	if !ok {
		return
	}
	views, groups, _, _, err := a.loadHLRouteBundle(r.Context(), camp, true)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	groupFilter, _ := strconv.Atoi(r.URL.Query().Get("group"))
	stationFilter, _ := strconv.Atoi(r.URL.Query().Get("station"))
	kind := r.URL.Query().Get("kind")
	if kind != "image" && kind != "video" && kind != "doc" && kind != "note" {
		kind = ""
	}
	a.hlRender(w, r, "hl_works", hlPage{
		Title:         "小组作品 · " + camp.Title,
		ActiveNav:     "works",
		Campaign:      camp,
		SharePath:     "/c/" + url.PathEscape(camp.ShareToken),
		Stations:      views,
		Groups:        groups,
		KindFilter:    kind,
		GroupFilter:   groupFilter,
		StationFilter: stationFilter,
	}, 200)
}

func (a *App) hlAbout(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.hlCampaignFromPath(w, r)
	if !ok {
		return
	}
	a.hlRender(w, r, "hl_about", hlPage{
		Title:     "关于课程 · " + camp.Title,
		ActiveNav: "about",
		Campaign:  camp,
		SharePath: "/c/" + url.PathEscape(camp.ShareToken),
	}, 200)
}

func (a *App) hlPresent(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.hlCampaignFromPath(w, r)
	if !ok {
		return
	}
	sharePath := "/c/" + url.PathEscape(camp.ShareToken)
	views, _, _, _, err := a.loadHLRouteBundle(r.Context(), camp, true)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if len(views) == 0 {
		a.hlFail(w, r, sharePath, 404, "暂无可展示站点")
		return
	}
	stationNo := views[0].Station.StationNo
	if raw := r.URL.Query().Get("station"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 1 && n <= hlMaxStations {
			stationNo = n
		}
	}
	current, prev, next, found := buildStationNeighbors(views, stationNo)
	if !found {
		current, prev, next, _ = buildStationNeighbors(views, views[0].Station.StationNo)
	}
	var sections []hlFinaleSection
	if current.Station.IsFinale && current.Published {
		sections = buildFinaleSections(current.Version.Items)
	}
	a.hlRender(w, r, "hl_present", hlPage{
		Title:          "课堂投屏 · " + current.Station.Name,
		Campaign:       camp,
		SharePath:      sharePath,
		Stations:       views,
		Current:        current,
		PrevStation:    prev,
		NextStation:    next,
		FinaleSections: sections,
	}, 200)
}

func (a *App) hlBook(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.hlCampaignFromPath(w, r)
	if !ok {
		return
	}
	views, _, _, _, err := a.loadHLRouteBundle(r.Context(), camp, true)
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
	a.hlRender(w, r, "hl_book", hlPage{
		Campaign: camp, Stations: published, SharePath: path,
		PublicShareURL: strings.TrimRight(a.cfg.PublicBaseURL, "/") + path,
	}, http.StatusOK)
}

func (a *App) hlPublicMedia(w http.ResponseWriter, r *http.Request) {
	item, err := getHLPublishedItemByShare(r.Context(), a.db, r.PathValue("share"), r.PathValue("publicID"))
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
	targetFile := item.Filename
	etag := item.PublicID
	query := r.URL.Query()
	download := query.Get("download") == "1"
	if preview, suffix, ok := a.selectHLPreview(a.hlFiles, item.PreviewFilename, query.Get("size"), download); ok {
		targetFile = preview
		etag += suffix
	}
	a.serveHLFile(w, r, item.CampaignID, workFile{targetFile, targetFile != item.Filename}, item.OriginalName, item.MimeType, download, "private, no-cache", etag)
}
