package main

import (
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
)

// Only shipped code can bind a site. Neither form fields nor URLs choose files.
// Multiple periods may use the same file; omitted routes keep the built-in UI.
type frontendKey struct {
	Project, Period int64
	View            string
}

var sessionFrontends = map[frontendKey]string{}

func (a *App) loadFrontends(files fs.FS, individual template.FuncMap, bindings map[frontendKey]string) error {
	if len(bindings) == 0 {
		return nil
	}
	a.frontends = make(map[frontendKey]*template.Template, len(bindings))
	for k, file := range bindings {
		if k.Project < 1 || k.Period < 1 {
			return fmt.Errorf("无效的项目或期号: %v", k)
		}
		var funcs template.FuncMap
		switch k.View {
		case "space":
			funcs = individual
		case "collaborative_route", "collaborative_space", "collaborative_station", "collaborative_works", "collaborative_about", "collaborative_present", "collaborative_book":
			funcs = a.collaborativeTemplateFuncs()
		default:
			return fmt.Errorf("无效的期次页面 %q", k.View)
		}
		source, err := fs.ReadFile(files, "templates/"+file)
		if err != nil {
			return err
		}
		t, err := template.New(file).Funcs(funcs).Parse(string(source))
		if err != nil {
			return err
		}
		a.frontends[k] = t
	}
	return nil
}

func (a *App) renderFrontend(w http.ResponseWriter, r *http.Request, kind string, activity int64, view string, data any) bool {
	if len(a.frontends) == 0 {
		return false
	}
	key := frontendKey{View: view}
	if err := a.db.QueryRowContext(r.Context(), `SELECT project_id,session_no FROM project_sessions WHERE kind=? AND activity_id=?`, kind, activity).Scan(&key.Project, &key.Period); err != nil {
		a.internal(w, r, err)
		return true
	}
	t := a.frontends[key]
	if t == nil {
		return false
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := t.Execute(w, data); err != nil {
		a.logger.Error("render frontend failed", "view", view, "error", err)
	}
	return true
}
