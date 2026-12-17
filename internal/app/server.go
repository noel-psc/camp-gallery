package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"sweet-camp/internal/access"
	"sweet-camp/internal/config"
	"sweet-camp/internal/individual"
	"sweet-camp/internal/jobs"
	"sweet-camp/internal/session"
	"sweet-camp/internal/storage"
	"sweet-camp/internal/textutil"
	"sweet-camp/web"
)

const Version = "2.1.0-go"

func init() {
	_ = mime.AddExtensionType(".mjs", "text/javascript; charset=utf-8")
	_ = mime.AddExtensionType(".json", "application/json; charset=utf-8")
	_ = mime.AddExtensionType(".bin", "application/octet-stream")
	_ = mime.AddExtensionType(".jpg", "image/jpeg")
	_ = mime.AddExtensionType(".webp", "image/webp")
}

var requestPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{8,100}$`)

type loginAttempt struct {
	Failures int
	Until    time.Time
}
type App struct {
	worker                                jobs.Worker
	chunks                                chunkStore
	live                                  liveHub
	cfg                                   config.Config
	administrator                         adminAccount
	db                                    *sql.DB
	files                                 *os.Root
	mux                                   *http.ServeMux
	views, collaborativeViews             map[string]*template.Template
	frontends                             map[frontendKey]*template.Template
	assetHashes                           map[string]string
	tileSigner                            *tileSigner
	objects, materials                    *storage.Bucket
	logger                                *slog.Logger
	now                                   func() time.Time
	uploadSlots, uploadQueue, exportSlots chan struct{}
	largeUploadSlots, qrExportSlots       chan struct{}
	activeUploads                         atomic.Int64
	uploadBudget, downloadBudget          *byteBudget
	diskMu                                sync.Mutex
	reserved                              int64
	loginMu                               sync.Mutex
	attempts                              map[string]loginAttempt
}

func precomputeAssetHashes() map[string]string {
	hashes := map[string]string{}
	_ = fs.WalkDir(web.Files, "static", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if data, err := web.Files.ReadFile(p); err == nil {
			key := strings.TrimPrefix(p, "static/")
			hashes[key] = fmt.Sprintf("%x", sha256.Sum256(data))
		}
		return nil
	})
	return hashes
}

func NewApp(c config.Config, logger *slog.Logger) (*App, error) {
	objects, materials, err := configuredObjects()
	if err != nil {
		return nil, err
	}
	if err := objects.CheckPrivate(); err != nil {
		return nil, err
	}
	if err := materials.CheckPrivate(); err != nil {
		return nil, err
	}
	db, backup, err := openStore(c)
	if err != nil {
		return nil, err
	}
	admin, err := configuredAdmin(db)
	if err != nil {
		db.Close()
		return nil, err
	}
	root, err := os.OpenRoot(filepath.Join(c.DataDir, "uploads"))
	if err != nil {
		db.Close()
		return nil, err
	}
	if logger == nil {
		logger = slog.Default()
	}
	a := &App{
		cfg:           c,
		administrator: admin,
		objects:       objects, materials: materials,
		db:                 db,
		files:              root,
		logger:             logger,
		now:                time.Now,
		views:              map[string]*template.Template{},
		collaborativeViews: map[string]*template.Template{},
		assetHashes:        precomputeAssetHashes(),
		mux:                http.NewServeMux(),
		uploadSlots:        make(chan struct{}, c.MaxConcurrentUploads),
		uploadQueue:        make(chan struct{}, c.MaxConcurrentUploads+c.MaxQueuedUploads),
		exportSlots:        make(chan struct{}, 1),
		largeUploadSlots:   make(chan struct{}, 4),
		qrExportSlots:      make(chan struct{}, 1),
		attempts:           map[string]loginAttempt{},
	}
	if config.Env("COLLABORATIVE_OSS_TILES", os.Getenv("HL_OSS_TILES")) == "1" {
		if host := os.Getenv("MAP_OSS_DOMAIN"); host != "" && !storage.ValidMediaHost(host) {
			a.Close()
			return nil, errors.New("MAP_OSS_DOMAIN 必须是独立的 HTTPS 域名")
		}
		a.tileSigner = newTileSigner()
		a.mux.HandleFunc("GET /collaborative-tiles/{file}", a.tileSigner.serve)
		if config.Env("COLLABORATIVE_ROUTE_TILES", os.Getenv("HL_ROUTE_TILES")) == "1" {
			if err := a.tileSigner.enableRoute(); err != nil {
				a.Close()
				return nil, fmt.Errorf("route tile index: %w", err)
			}
			a.mux.HandleFunc("GET /collaborative-tiles/route-v1/{tile...}", a.tileSigner.serve)
		}
	}
	a.uploadBudget = newByteBudget(c.UploadBytesPerSecond)
	a.downloadBudget = newByteBudget(c.DownloadBytesPerSecond)
	funcs := template.FuncMap{
		"administrator": a.adminAccount,
		"useWorkOSS":    func() bool { return a.objects != nil },
		"asset": func(name string) string {
			if hash, ok := a.assetHashes[name]; ok {
				return fmt.Sprintf("/static/%s?v=%s", name, hash)
			}
			data, _ := web.Files.ReadFile("static/" + name)
			return fmt.Sprintf("/static/%s?v=%x", name, sha256.Sum256(data))
		},
		"fileLimit":    func() int { return maxPersonalFiles },
		"articleLimit": func() int { return maxArticleChars },
		"fileFormats":  func() string { return strings.Join(personalFormats, ",") },
		"spaceURL":     func(s individual.Student) string { return "/s/" + url.PathEscape(s.Token) },
		"mediaURL": func(token string, work individual.Work) string {
			return fmt.Sprintf("/s/%s/file/%d?v=%s", url.PathEscape(token), work.ID, url.QueryEscape(work.Filename))
		},

		"rosterURL":   rosterURL,
		"courseURL":   courseURL,
		"activityURL": func(path string, id int64) string { return fmt.Sprintf("%s?activity=%d", path, id) },
		"dateLabel": func(value string) string {
			t, err := time.Parse(time.RFC3339Nano, value)
			if err != nil {
				return value
			}
			return t.In(session.Shanghai).Format("01月02日 15:04")
		},
	}
	// Each page owns its content definition while sharing the same shell.
	funcs["isOpen"] = func(activity individual.Activity) bool { return activity.Editable(a.now()) }
	for _, name := range []string{"home", "space", "course", "admin", "activities", "projects", "project_materials", "student", "login", "error", "team", "exports", "operations"} {
		t, err := template.New("base.html").Funcs(funcs).ParseFS(web.Files, "templates/base.html", "templates/teacher_header.html", "templates/"+name+".html")
		if err != nil {
			a.Close()
			return nil, err
		}
		a.views[name] = t
	}
	static, err := fs.Sub(web.Files, "static")
	if err != nil {
		a.Close()
		return nil, err
	}
	a.mux.Handle("GET /static/", http.StripPrefix("/static/", staticHandler(static, a.assetHashes)))
	a.mux.HandleFunc("GET /{$}", a.home)
	a.mux.HandleFunc("GET /healthz", a.health)
	a.mux.HandleFunc("GET /s/{token}", a.space)
	a.mux.HandleFunc("POST /s/{token}", a.upload)
	a.mux.HandleFunc("GET /s/{token}/file/{id}", a.media)
	a.mux.HandleFunc("POST /s/{token}/work/{id}", a.editWork)
	a.mux.HandleFunc("GET /admin/login", a.login)
	a.mux.HandleFunc("POST /admin/login", a.login)
	a.mux.HandleFunc("GET /admin/workbench", a.adminOnly(http.RedirectHandler("/admin/projects", http.StatusSeeOther).ServeHTTP))
	a.mux.HandleFunc("GET /admin/sessions/individual/{courseID}", a.adminOnly(a.individualCourse))
	for _, path := range []string{"/admin/projects", "/admin/projects/{project}"} {
		a.mux.HandleFunc("GET "+path, a.adminOnly(a.projects))
		a.mux.HandleFunc("POST "+path, a.adminOnly(a.projects))
	}
	a.registerProjectMaterials()
	a.mux.HandleFunc("GET /admin/team", a.adminOnly(a.staffTeam))
	a.mux.HandleFunc("POST /admin/team", a.adminOnly(a.staffTeam))
	a.mux.HandleFunc("GET /admin", a.adminOnly(a.admin))
	a.mux.HandleFunc("POST /admin", a.adminOnly(a.admin))
	a.mux.HandleFunc("POST /admin/logout", a.adminOnly(a.logout))
	a.mux.HandleFunc("GET /admin/activities", a.adminOnly(a.activities))
	a.mux.HandleFunc("POST /admin/activities", a.adminOnly(a.activities))
	a.mux.HandleFunc("POST /admin/activities/{id}", a.adminOnly(a.updateActivity))
	a.mux.HandleFunc("GET /admin/students/{token}", a.adminOnly(a.manageStudent))
	a.mux.HandleFunc("POST /admin/students/{token}", a.adminOnly(a.manageStudent))
	a.mux.HandleFunc("GET /admin/qr-zip", a.adminOnly(a.individualQRZip))
	a.mux.HandleFunc("GET /admin/qr/{token}", a.adminOnly(a.qr))
	a.mux.HandleFunc("GET /admin/export", a.adminOnly(a.exportWorks))
	if err := a.registerCollaborative(); err != nil {
		a.Close()
		return nil, err
	}
	if err := a.loadFrontends(web.Files, funcs, sessionFrontends); err != nil {
		a.Close()
		return nil, err
	}
	if backup != "" {
		a.logger.Info("legacy database migrated", "backup", backup)
	}
	a.cleanStaging()
	a.cleanCollaborativeStaging()
	a.registerChunks()
	a.registerLive()
	a.registerExports()
	a.mux.HandleFunc("GET /admin/operations", a.adminOnly(a.operations))
	a.mux.HandleFunc("POST /admin/operations/{id}/retry", a.adminOnly(a.retryJob))
	if err := a.startJobs(); err != nil {
		a.Close()
		return nil, err
	}
	return a, nil
}

func (a *App) Close() error {
	a.live.stop()
	a.worker.Stop()
	if a.files != nil {
		a.files.Close()
	}
	return a.db.Close()
}

// connect-src is the last directive. Route-specific origins are not media or upload targets elsewhere.
func allowConnection(w http.ResponseWriter, origin string) {
	const header = "Content-Security-Policy"
	w.Header().Set(header, w.Header().Get(header)+" "+origin)
}

func (a *App) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("X-Frame-Options", "DENY")
	policy := "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' blob: data:; media-src 'self' blob:; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'; connect-src 'self'"
	if a.objects != nil {
		policy = strings.ReplaceAll(policy, " blob:", " blob: "+a.objects.Origin()) + " " + a.objects.Origin()
	}
	w.Header().Set("Content-Security-Policy", policy)
	if strings.HasPrefix(r.URL.Path, "/static/") {
		if r.URL.Query().Get("v") != "" {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=86400")
		}
	} else {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	}
	defer func() {
		if problem := recover(); problem != nil {
			a.logger.Error("request panic", "method", r.Method, "panic", problem)
			a.fail(w, r, 500, "服务暂时不可用，请稍后重试")
		}
	}()
	if a.cfg.RequireHTTPS {
		if a.secureRequest(r) {
			if a.cfg.HSTSMaxAge > 0 {
				w.Header().Set("Strict-Transport-Security", fmt.Sprintf("max-age=%d", a.cfg.HSTSMaxAge))
			}
		} else if r.URL.Path != "/healthz" {
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				http.Redirect(w, r, a.cfg.PublicBaseURL+r.URL.RequestURI(), http.StatusPermanentRedirect)
			} else {
				a.fail(w, r, http.StatusBadRequest, "请通过 HTTPS 访问")
			}
			return
		}
	}
	if redirectLegacy(w, r) {
		return
	}
	if r.Method == http.MethodPost && !strings.HasSuffix(r.URL.Path, "/chunks/status") && !strings.HasSuffix(r.URL.Path, "/chunks/part") {
		defer a.live.notify()
	}
	a.mux.ServeHTTP(w, r)
}
func (a *App) render(w http.ResponseWriter, r *http.Request, name string, page Page, code int) {
	page.CSRF = a.csrfToken(w, r)
	page.MaxUploadMB = a.cfg.MaxUploadBytes >> 20
	page.UploadTimeoutMS = (a.cfg.UploadTimeout + time.Minute).Milliseconds()
	page.Staff = access.From(r.Context())
	page.IsAdmin = page.Staff != nil || a.isAdmin(r)
	if page.Staff == nil && page.IsAdmin {
		page.CanManage = true
	}
	if page.IsAdmin {
		var err error
		switch {
		case page.Team != nil && page.Team.Focus != nil:
			focus := page.Team.Focus
			page.Period, err = a.periodNav(r.Context(), focus.Kind, focus.ID)
		case page.Exports != nil:
			page.Period, err = a.periodNav(r.Context(), page.Exports.Scope, page.Exports.ActivityID)
		case name == "admin" || name == "activities" || name == "student" || name == "course":
			page.Period, err = a.periodNav(r.Context(), "individual", page.Activity.ID)
		}
		if err != nil {
			a.internal(w, r, err)
			return
		}
	}
	if name == "login" {
		page.Title = "教师登录"
		page.ActiveNav = "login"
	}
	if page.Title == "" {
		page.Title = "SWEET少年的创想空间"
	}
	if page.Notice == "" {
		page.Notice = textutil.Truncate(r.URL.Query().Get("notice"), 200)
	}
	if name == "space" && code == http.StatusOK && a.renderFrontend(w, r, "individual", page.Activity.ID, name, page) {
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	if err := a.views[name].ExecuteTemplate(w, "base.html", page); err != nil {
		a.logger.Error("render failed", "page", name, "error", err)
	}
}
func (a *App) fail(w http.ResponseWriter, r *http.Request, code int, message string) {
	if wantsJSON(r) {
		writeAPIError(w, code, message, "")
		return
	}
	a.render(w, r, "error", Page{Title: "请稍后再试", Error: message}, code)
}
func (a *App) internal(w http.ResponseWriter, r *http.Request, err error) {
	a.logger.Error("operation failed", "method", r.Method, "error", err)
	a.fail(w, r, 500, "服务暂时未能完成操作，请稍后重试")
}
func wantsJSON(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "application/json")
}
func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func parseID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 1 {
		return 0, errors.New("无效编号")
	}
	return id, nil
}
func (a *App) home(w http.ResponseWriter, r *http.Request) { a.render(w, r, "home", Page{}, 200) }
func (a *App) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	if err := a.db.PingContext(ctx); err != nil {
		writeJSON(w, 503, map[string]string{"status": "unavailable"})
		return
	}
	writeJSON(w, 200, map[string]string{"status": "ok", "version": Version})
}
