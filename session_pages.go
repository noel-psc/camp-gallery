package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

func migrateSessionPages(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS session_pages(
 kind TEXT NOT NULL, activity_id INTEGER NOT NULL,
 layout TEXT NOT NULL DEFAULT 'standard' CHECK(layout IN ('standard','journal','poster')),
 palette TEXT NOT NULL DEFAULT 'forest' CHECK(palette IN ('forest','lake','clay')),
 title TEXT NOT NULL DEFAULT '', intro TEXT NOT NULL DEFAULT '', modules TEXT NOT NULL DEFAULT '[]',
 PRIMARY KEY(kind,activity_id),
 FOREIGN KEY(kind,activity_id) REFERENCES project_sessions(kind,activity_id) ON DELETE CASCADE);
 INSERT OR IGNORE INTO session_pages(kind,activity_id) SELECT kind,activity_id FROM project_sessions;
 CREATE TRIGGER IF NOT EXISTS new_session_page AFTER INSERT ON project_sessions BEGIN
 INSERT INTO session_pages(kind,activity_id) VALUES(NEW.kind,NEW.activity_id); END;`)
	return err
}

// Only these plain-text fields are shared between the editor and student/public views.
// The issue number belongs to the destination, never to the copied design.
type sessionPage struct {
	Number                        int64
	Layout, Palette, Title, Intro string
	Modules                       [3]sessionPageModule
}

type sessionPageModule struct {
	Heading, Body string
}

func (p sessionPage) Visible() bool {
	return p.Number > 0 && (p.Layout != "standard" || p.Palette != "forest" || p.Title != "" || p.Intro != "" || p.Modules != [3]sessionPageModule{})
}

func validPageLayout(layout string) bool {
	return layout == "standard" || layout == "journal" || layout == "poster"
}

// Both initialization and publication check the target membership and archive flag
// in the write itself, including when an administrator submits an old open form.
const writableSessionPage = ` WHERE (kind,activity_id) IN (
 SELECT s.kind,s.activity_id FROM project_sessions s
 LEFT JOIN activities i ON s.kind='individual' AND i.id=s.activity_id
 LEFT JOIN collaborative_sessions c ON s.kind='collaborative' AND c.id=s.activity_id
 WHERE s.project_id=? AND s.kind=? AND s.activity_id=? AND coalesce(i.archived,c.archived)=0)`

func copySessionPage(ctx context.Context, tx *sql.Tx, projectID int64, kind string, activityID int64, source string) error {
	if source == "" {
		source = "standard"
	}
	var result sql.Result
	var err error
	switch {
	case validPageLayout(source):
		result, err = tx.ExecContext(ctx, `UPDATE session_pages SET layout=?`+writableSessionPage, source, projectID, kind, activityID)
	case strings.HasPrefix(source, "copy:"):
		id, parseErr := parseID(strings.TrimPrefix(source, "copy:"))
		if parseErr != nil {
			return &uploadError{400, "请选择要复制的往期网页"}
		}
		var layout, palette, title, intro, modules string
		err = tx.QueryRowContext(ctx, `SELECT w.layout,w.palette,w.title,w.intro,w.modules
 FROM project_sessions src JOIN session_pages w USING(kind,activity_id)
 JOIN project_sessions dst ON dst.project_id=src.project_id AND dst.kind=src.kind AND dst.session_no>src.session_no
 WHERE src.project_id=? AND src.kind=? AND src.activity_id=? AND dst.activity_id=?`,
			projectID, kind, id, activityID).Scan(&layout, &palette, &title, &intro, &modules)
		if err != nil {
			return err
		}
		result, err = tx.ExecContext(ctx, `UPDATE session_pages SET layout=?,palette=?,title=?,intro=?,modules=?`+writableSessionPage,
			layout, palette, title, intro, modules, projectID, kind, activityID)
	default:
		return &uploadError{400, "请选择网页布局或往期网页"}
	}
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (a *App) sessionPage(ctx context.Context, kind string, activityID int64) (sessionPage, error) {
	var p sessionPage
	var modules []byte
	err := a.db.QueryRowContext(ctx, `SELECT s.session_no,w.layout,w.palette,w.title,w.intro,w.modules
 FROM session_pages w JOIN project_sessions s USING(kind,activity_id) WHERE w.kind=? AND w.activity_id=?`, kind, activityID).
		Scan(&p.Number, &p.Layout, &p.Palette, &p.Title, &p.Intro, &modules)
	if err == nil {
		err = json.Unmarshal(modules, &p.Modules)
	}
	return p, err
}

func (a *App) registerSessionPages() error {
	editor, err := a.views["projects"].Clone()
	if err != nil {
		return err
	}
	if _, err = editor.ParseFS(assets, "templates/session_editor.html"); err != nil {
		return err
	}
	a.views["session_editor"] = editor
	// Import just the presentation fragment, not the editor's content definition.
	fragment := editor.Lookup("session-page")
	for _, view := range []*template.Template{a.views["space"], a.collaborativeViews["collaborative_space"], a.collaborativeViews["collaborative_route"]} {
		if _, err := view.AddParseTree(fragment.Name(), fragment.Tree.Copy()); err != nil {
			return err
		}
	}
	const path = "/admin/projects/{project}/sessions/{session}/page"
	a.mux.HandleFunc("GET "+path, a.adminOnly(a.sessionPageEditor))
	a.mux.HandleFunc("POST "+path, a.adminOnly(a.sessionPageEditor))
	return nil
}

type sessionEditor struct {
	Page
	ProjectID          int64
	ProjectTitle, Kind string
	SessionTitle, Path string
	Archived, Preview  bool
}

func (p *sessionPage) fillForm(form url.Values) error {
	// A pasted student link would disclose private access even as plain text.
	for _, key := range []string{"title", "intro", "heading", "body"} {
		for _, value := range form[key] {
			if strings.Contains(value, "/s/") || strings.Contains(value, "/m/") {
				return errors.New("请移除个人空间链接后再试")
			}
		}
	}
	p.Layout, p.Palette = form.Get("layout"), form.Get("palette")
	if !validPageLayout(p.Layout) || (p.Palette != "forest" && p.Palette != "lake" && p.Palette != "clay") {
		return errors.New("请选择页面布局和配色")
	}
	p.Title, p.Intro = strings.TrimSpace(form.Get("title")), strings.TrimSpace(form.Get("intro"))
	if utf8.RuneCountInString(p.Title) > 80 || utf8.RuneCountInString(p.Intro) > 1000 {
		return errors.New("网页标题最多 80 字，导言最多 1000 字")
	}
	headings, bodies := form["heading"], form["body"]
	if len(headings) != len(bodies) || len(headings) > len(p.Modules) {
		return errors.New("最多可填写三个内容模块，每个模块包含小标题和正文")
	}
	for i, heading := range headings {
		m := sessionPageModule{strings.TrimSpace(heading), strings.TrimSpace(bodies[i])}
		if utf8.RuneCountInString(m.Heading) > 40 || utf8.RuneCountInString(m.Body) > 2000 {
			return errors.New("模块小标题最多 40 字，正文最多 2000 字")
		}
		p.Modules[i] = m
	}
	return nil
}

func (a *App) sessionPageEditor(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if staffFrom(ctx) != nil {
		a.fail(w, r, 403, "只有总管理员可以编辑本期网页")
		return
	}
	project, projectErr := parseID(r.PathValue("project"))
	activity, activityErr := parseID(r.PathValue("session"))
	if projectErr != nil || activityErr != nil {
		a.fail(w, r, 404, "找不到该项目下的期次")
		return
	}
	page := sessionEditor{ProjectID: project, Path: fmt.Sprintf("/admin/projects/%d/sessions/%d/page", project, activity)}
	err := a.db.QueryRowContext(ctx, `SELECT s.kind,s.session_no,p.title,coalesce(i.title,c.title),coalesce(i.archived,c.archived)
 FROM project_sessions s JOIN projects p ON p.id=s.project_id
 LEFT JOIN activities i ON s.kind='individual' AND i.id=s.activity_id
 LEFT JOIN collaborative_sessions c ON s.kind='collaborative' AND c.id=s.activity_id
 WHERE s.project_id=? AND s.activity_id=?`, project, activity).
		Scan(&page.Kind, &page.WebPage.Number, &page.ProjectTitle, &page.SessionTitle, &page.Archived)
	if errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, 404, "找不到该项目下的期次")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if r.Method == http.MethodPost {
		if !a.parseForm(w, r) {
			return
		}
		if page.Archived {
			a.fail(w, r, 403, "本期已归档，网页只能查看")
			return
		}
		if err := page.WebPage.fillForm(r.PostForm); err != nil {
			a.fail(w, r, 400, err.Error())
			return
		}
		switch r.PostForm.Get("action") {
		case "preview":
			page.Preview = true
		case "publish":
			p := &page.WebPage
			modules, err := json.Marshal(p.Modules)
			if err != nil {
				a.internal(w, r, err)
				return
			}
			res, err := a.db.ExecContext(ctx, `UPDATE session_pages SET layout=?,palette=?,title=?,intro=?,modules=?`+writableSessionPage,
				p.Layout, p.Palette, p.Title, p.Intro, string(modules), project, page.Kind, activity)
			if err != nil {
				a.internal(w, r, err)
				return
			}
			n, err := res.RowsAffected()
			if err != nil {
				a.internal(w, r, err)
				return
			}
			if n == 0 {
				a.fail(w, r, 409, "本期状态已变更，请刷新后查看")
				return
			}
			a.audit(r, page.Kind, activity, "发布本期网页", project)
			http.Redirect(w, r, page.Path+"?done=publish", http.StatusSeeOther)
			return
		default:
			a.fail(w, r, 400, "请选择预览或保存并发布")
			return
		}
	} else {
		page.WebPage, err = a.sessionPage(ctx, page.Kind, activity)
		if err != nil {
			a.internal(w, r, err)
			return
		}
		if r.URL.Query().Get("done") == "publish" {
			page.Notice = "本期网页已发布。"
		}
	}
	page.Title, page.ActiveNav, page.IsAdmin = page.SessionTitle+" · 本期网页", "projects", true
	page.CSRF = a.csrfToken(w, r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := a.views["session_editor"].ExecuteTemplate(w, "base.html", page); err != nil {
		a.logger.Error("render session editor", "error", err)
	}
}
