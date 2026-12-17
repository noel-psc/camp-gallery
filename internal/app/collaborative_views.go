package app

import (
	"fmt"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"

	"sweet-camp/internal/access"
	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/individual"
	"sweet-camp/internal/roster"
	"sweet-camp/internal/session"
	"sweet-camp/internal/textutil"
	"sweet-camp/web"
)

type collaborativeStationView struct {
	Station    collaborative.Station
	PinX, PinY int
	Group      *collaborative.Group
	Badge      string
	Published  bool
	Version    collaborative.PublishVersion
}

func (v *collaborativeStationView) SubmissionURL() string {
	url := fmt.Sprintf("/admin/collaborative/upload?campaign=%d", v.Station.CampaignID)
	if v.Station.IsFinale {
		return url + "#teacher-camp"
	}
	if v.Group == nil {
		return ""
	}
	return fmt.Sprintf("%s&group=%d#teacher-group", url, v.Group.ID)
}

// Explicit group labels disambiguate old station links and reordered stops.
func (v *collaborativeStationView) MapGroupNo() int {
	if g := v.Group; g != nil && (g.GroupNo != v.Station.HistoryOrder || g.GroupNo != v.Station.StationNo) {
		return g.GroupNo
	}
	return 0
}

type collaborativeFinaleSection struct {
	Role  string
	Label string
	Items []collaborative.PublishItem
}

type collaborativePage struct {
	SessionTask string

	Title, ActiveNav, CSRF, Notice, Error string
	Campaign                              collaborative.Campaign
	SharePath, CoursePath                 string
	IsStudentSpace                        bool
	StatsStudents, StatsGroups            int
	StatsStations                         int
	Stations                              []collaborativeStationView
	PolylinePoints                        string
	ActiveStationNo                       int
	Current                               collaborativeStationView
	PrevStation, NextStation              *collaborative.Station
	FinaleSections                        []collaborativeFinaleSection
	Groups                                []collaborative.Group
	GroupFilter, StationFilter            int

	Student         collaborative.Student
	Group           collaborative.Group
	Station         collaborative.Station
	Editable        bool
	Assets          []collaborative.Asset
	Now             time.Time
	RequestID       string
	UploadTimeoutMS int64
	MaxUploadMB     int64

	// Admin fields
	Period          *periodNav
	PublicShareURL  string
	Roster          *collaborativeRoster
	AddStudent      *collaborative.Student
	RosterText      string
	RosterSources   []individual.Activity
	RosterSourceID  int64
	Preview         *roster.Preview
	Students        []collaborative.Student
	Live            livePeriod
	Progress        map[int64]liveStation
	Inbox           collaborativeInboxPager
	StationIDFilter int64
	GroupIDFilter   int64
	StudentIDFilter int64
	KindFilter      string
	SourceFilter    string
	Showcase        collaborative.Showcase
	DraftEntries    []collaborativeDraftEntry
	Staff           *access.Identity
	CanManage       bool
}

// In a groups-only course each group owns the slot with its group number.
// Keep that storage detail out of links; route courses retain their original URLs.
func (p *collaborativePage) DetailURL(no int) string {
	if !p.Campaign.GroupsOnly {
		return p.CoursePath + "/station/" + strconv.Itoa(no)
	}
	if no == p.Campaign.FinaleNo {
		return p.CoursePath + "/finale"
	}
	return p.CoursePath + "/group/" + strconv.Itoa(no)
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
	Asset   collaborative.Asset
	Role    string
	Caption string
}

func (a *App) collaborativeTemplateFuncs() template.FuncMap {
	return template.FuncMap{
		"administrator": a.adminAccount,
		"rosterURL":     rosterURL,
		"courseURL":     courseURL,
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
					return t.In(session.Shanghai).Format("01月02日 15:04")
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
		"mapLabelX": func(st collaborative.Station) int {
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
		"mapLabelY": func(st collaborative.Station) int {
			switch st.StationNo {
			case 5:
				return st.MapY - 26
			case 6, 7, 9, 10:
				return st.MapY + 7
			default:
				return st.MapY + 42
			}
		},
		"mapLabelAnchor": func(st collaborative.Station) string {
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
		t, err := template.New("collaborative_base.html").Funcs(funcs).ParseFS(web.Files, "templates/teacher_header.html", "templates/collaborative/collaborative_base.html", "templates/collaborative/"+name+".html")
		if err != nil {
			return err
		}
		a.collaborativeViews[name] = t
	}
	for _, name := range []string{"collaborative_present", "collaborative_book"} {
		t, err := template.New(name+".html").Funcs(funcs).ParseFS(web.Files, "templates/collaborative/"+name+".html")
		if err != nil {
			return err
		}
		a.collaborativeViews[name] = t
	}

	if err := a.registerCollaborativeAdmin(funcs); err != nil {
		return err
	}

	a.mux.HandleFunc("GET /collaborative", a.collaborativeEntry)
	coursePage := func(path string, handler http.HandlerFunc) {
		a.mux.HandleFunc("GET /c/{share}"+path, handler)
		a.mux.HandleFunc("GET /admin/sessions/collaborative/{courseID}"+path, a.adminOnly(handler))
	}
	coursePage("", a.collaborativeRoute)
	coursePage("/station/{no}", a.collaborativeStationDetail)
	coursePage("/group/{group}", a.collaborativeStationDetail)
	coursePage("/finale", a.collaborativeStationDetail)
	coursePage("/works", a.collaborativeWorks)
	coursePage("/about", a.collaborativeAbout)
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
		page.Notice = textutil.Truncate(r.URL.Query().Get("notice"), 200)
	}
	// Navigation stays in class. Media, publication previews, projection and
	// the printed book always use the public share address.
	page.CoursePath = page.SharePath
	if code == http.StatusOK && r.PathValue("courseID") != "" {
		period, err := a.periodNav(r.Context(), "collaborative", page.Campaign.ID)
		if err != nil {
			a.internal(w, r, err)
			return
		}
		page.Period = period
		page.CoursePath = courseURL(period.Kind, period.ID)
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
