package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"sweet-camp/internal/access"
	"sweet-camp/internal/session"
	"sweet-camp/internal/storage"
	"sweet-camp/web"
)

func (a *App) registerProjectMaterials() error {
	view, err := a.views["workbench"].Clone()
	if err != nil {
		return err
	}
	if _, err = view.ParseFS(web.Files, "templates/project_materials.html"); err != nil {
		return err
	}
	a.views["project_materials"] = view
	const path = "/admin/projects/{project}/materials"
	for _, pattern := range []string{"GET " + path, "POST " + path, "GET " + path + "/{material}", "POST " + path + "/{material}/remove"} {
		a.mux.HandleFunc(pattern, a.adminOnly(a.projectMaterials))
	}
	return nil
}

type sharedMaterial struct {
	ID                  int64
	Name, Size, Created string
}

type materialPage struct {
	Page
	Path, ProjectTitle string
	Shelves            [2]struct {
		Label string
		Files []sharedMaterial
	}
}

func (a *App) projectMaterials(w http.ResponseWriter, r *http.Request) {
	staff := access.From(r.Context())
	if r.Method == http.MethodPost && staff != nil {
		a.fail(w, r, 403, "只有总管理员可以上传或撤下共享资料")
		return
	}
	project, err := parseID(r.PathValue("project"))
	if err != nil {
		a.fail(w, r, 400, "项目编号无效")
		return
	}
	// Membership in any session allows reading the shared files, never its roster or other sessions.
	query := `SELECT title FROM projects WHERE id=?`
	args := []any{project}
	if staff != nil {
		query += ` AND EXISTS (SELECT 1 FROM project_sessions s JOIN teacher_roles r
 ON r.kind=s.kind AND r.activity_id=s.activity_id WHERE s.project_id=projects.id AND r.teacher_id=?)`
		args = append(args, staff.ID)
	}
	var title string
	err = a.db.QueryRowContext(r.Context(), query, args...).Scan(&title)
	if errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, 404, "找不到项目或你未参与该项目")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if a.materials != nil {
		allowConnection(w, a.materials.Origin())
	}
	path := fmt.Sprintf("/admin/projects/%d/materials", project)
	if raw := r.PathValue("material"); raw != "" {
		id, err := parseID(raw)
		if err != nil {
			a.fail(w, r, 400, "资料编号无效")
			return
		}
		a.projectMaterialFile(w, r, project, id, path)
		return
	}
	limit := min(a.cfg.MaxUploadBytes, 64<<20)
	if r.Method == http.MethodPost {
		a.uploadProjectMaterial(w, r, project, path, limit)
		return
	}
	page := materialPage{
		Page: Page{Title: title + " · 共享资料", ActiveNav: "materials", IsAdmin: true, Staff: staff,
			CSRF: a.csrfToken(w, r), MaxUploadMB: limit >> 20},
		Path: path, ProjectTitle: title,
	}
	page.Shelves[0].Label = "教学资料"
	page.Shelves[1].Label = "地图资源"
	switch r.URL.Query().Get("done") {
	case "upload":
		page.Notice = "资料已上传，本项目各期老师都可以下载。"
	case "remove":
		page.Notice = "资料已从本项目的所有期次撤下。"
	}
	rows, err := a.db.QueryContext(r.Context(), `SELECT id,category,original_name,size_bytes,created_at
 FROM project_materials WHERE project_id=? ORDER BY id DESC`, project)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var item sharedMaterial
		var category string
		var size, created int64
		if err := rows.Scan(&item.ID, &category, &item.Name, &size, &created); err != nil {
			a.internal(w, r, err)
			return
		}
		item.Created = time.Unix(created, 0).In(session.Shanghai).Format("2006-01-02 15:04")
		if size < 1<<20 {
			item.Size = fmt.Sprintf("%d KB", (size+1023)/1024)
		} else {
			item.Size = humanBytes(size)
		}
		shelf := &page.Shelves[0]
		if category == "map" {
			shelf = &page.Shelves[1]
		}
		shelf.Files = append(shelf.Files, item)
	}
	if err := rows.Err(); err != nil {
		a.internal(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := a.views["project_materials"].ExecuteTemplate(w, "base.html", page); err != nil {
		a.logger.Error("render project materials", "error", err)
	}
}

func sharedMaterialKey(project int64, name string) string {
	return fmt.Sprintf("projects/%06d/shared/%s", project, name)
}

var materialFilename = regexp.MustCompile(`^[0-9a-f]{48}\.(pdf|docx|pptx|png|jpe?g|webp|geojson)$`)

func (a *App) projectMaterialFile(w http.ResponseWriter, r *http.Request, project, id int64, path string) {
	query := `SELECT filename,original_name FROM project_materials WHERE project_id=? AND id=?`
	if r.Method == http.MethodPost {
		if !a.parseForm(w, r) {
			return
		}
		query = `DELETE FROM project_materials WHERE project_id=? AND id=? RETURNING filename,original_name`
	}
	var filename, original string
	err := a.db.QueryRowContext(r.Context(), query, project, id).Scan(&filename, &original)
	if errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, 404, "资料不存在或已撤下")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if !materialFilename.MatchString(filename) {
		a.fail(w, r, 500, "资料路径无效，请联系总管理员")
		return
	}
	key := sharedMaterialKey(project, filename)
	if r.Method == http.MethodPost {
		a.audit(r, "project", project, "撤下共享资料", id)
		a.discardObject(a.materials, key)
		if err := a.files.Remove(key); err != nil && !errors.Is(err, os.ErrNotExist) {
			a.logger.Warn("shared material cleanup failed", "id", id)
		}
		http.Redirect(w, r, path+"?done=remove", http.StatusSeeOther)
		return
	}
	const contentType = "application/octet-stream"
	if a.materials != nil {
		a.redirectSignedObject(a.materials, w, r, key, original, true, workMediaTTL)
		return
	}
	file, err := a.files.Open(key)
	if err != nil {
		a.fail(w, r, 404, "资料暂时无法下载，请联系总管理员")
		return
	}
	defer file.Close()
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": original}))
	http.ServeContent(pacedWriter{ResponseWriter: w, ctx: r.Context(), budget: a.downloadBudget}, r, original, time.Time{}, file)
}

func migrateSharedMaterials(ctx context.Context, db *sql.DB, dir, mode string, o *storage.Bucket) error {
	rows, err := db.QueryContext(ctx, `SELECT coalesce(p.id,0),m.filename,m.size_bytes
 FROM project_materials m LEFT JOIN projects p ON p.id=m.project_id ORDER BY m.id`)
	if err != nil {
		return fmt.Errorf("读取共享资料失败（旧库请先停服执行 works-oss upgrade）：%w", err)
	}
	defer rows.Close()
	type materialFile struct {
		key  string
		size int64
	}
	var files []materialFile
	for rows.Next() {
		var project, size int64
		var name string
		if err := rows.Scan(&project, &name, &size); err != nil {
			return err
		}
		if project < 1 || !materialFilename.MatchString(name) || size <= 0 {
			return errors.New("共享资料记录无效")
		}
		files = append(files, materialFile{sharedMaterialKey(project, name), size})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	root, err := os.OpenRoot(filepath.Join(dir, "uploads"))
	if err != nil {
		return err
	}
	defer root.Close()
	var total int64
	var copied int
	for i, ref := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		file, err := root.Open(ref.key)
		if err != nil {
			return fmt.Errorf("第 %d 份共享资料无法打开", i+1)
		}
		size, added, err := o.SyncFile(ctx, mode, ref.key, file, ref.size)
		file.Close()
		if err != nil {
			return fmt.Errorf("第 %d 份共享资料：%w", i+1, err)
		}
		total += size
		if added {
			copied++
		}
	}
	fmt.Printf("%s: shared=%d bytes=%d copied=%d\n", mode, len(files), total, copied)
	return nil
}
