package main

import (
	"archive/zip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

func migrateProjectMaterials(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS project_materials (
 id INTEGER PRIMARY KEY AUTOINCREMENT, project_id INTEGER NOT NULL REFERENCES projects(id),
 category TEXT NOT NULL CHECK(category IN ('teaching','map')),
 filename TEXT NOT NULL UNIQUE, original_name TEXT NOT NULL, size_bytes INTEGER NOT NULL CHECK(size_bytes>0),
 created_at INTEGER NOT NULL DEFAULT (unixepoch()));
 CREATE INDEX IF NOT EXISTS materials_by_project ON project_materials(project_id,id);`)
	return err
}

func (a *App) registerProjectMaterials() error {
	view, err := a.views["workbench"].Clone()
	if err != nil {
		return err
	}
	if _, err = view.ParseFS(assets, "templates/project_materials.html"); err != nil {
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
	staff := staffFrom(r.Context())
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
		allowConnection(w, a.materials.origin)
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
		item.Created = time.Unix(created, 0).In(shanghai).Format("2006-01-02 15:04")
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
		a.redirectSignedObject(a.materials, w, r, key, original, contentType, true, workMediaTTL)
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

func (a *App) uploadProjectMaterial(w http.ResponseWriter, r *http.Request, project int64, path string, limit int64) {
	const formOverhead = 16 << 10
	tooLarge := fmt.Sprintf("单份资料不能超过 %d MB，请压缩后重试", limit>>20)
	if r.ContentLength > limit+formOverhead {
		a.fail(w, r, 413, tooLarge)
		return
	}
	select {
	case a.uploadSlots <- struct{}{}:
		defer func() { <-a.uploadSlots }()
	default:
		a.fail(w, r, 429, "当前上传人数较多，请稍后重试")
		return
	}
	a.activeUploads.Add(1)
	defer a.activeUploads.Add(-1)
	ctx, cancel := context.WithTimeout(r.Context(), a.cfg.UploadTimeout)
	defer cancel()
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(a.cfg.UploadTimeout))
	r.Body = http.MaxBytesReader(w, r.Body, limit+formOverhead)
	r.Body = struct {
		io.Reader
		io.Closer
	}{pacedReader{ctx: ctx, reader: r.Body, budget: a.uploadBudget}, r.Body}
	reader, err := r.MultipartReader()
	if err != nil {
		a.fail(w, r, 400, "请选择要上传的资料")
		return
	}
	var part *multipart.Part
	fields := make(map[string]string, 2)
	for {
		part, err = reader.NextPart()
		if err != nil {
			a.fail(w, r, 400, "请选择一份资料上传")
			return
		}
		if part.FileName() != "" {
			break
		}
		name := part.FormName()
		value, err := io.ReadAll(io.LimitReader(part, 129))
		if _, seen := fields[name]; seen || (name != "csrf" && name != "category") || err != nil || len(value) > 128 {
			a.fail(w, r, 400, "上传表单无效，请刷新后重试")
			return
		}
		fields[name] = string(value)
	}
	if !a.validCSRF(r, fields["csrf"]) {
		a.fail(w, r, 403, "页面已过期，请刷新后重新选择资料")
		return
	}
	category := fields["category"]
	if category != "teaching" && category != "map" {
		a.fail(w, r, 400, "请选择教学资料或地图资源")
		return
	}
	original := strings.TrimSpace(filepath.Base(strings.ReplaceAll(part.FileName(), "\\", "/")))
	ext := extension(original)
	filename := randomID() + ext
	if part.FormName() != "file" || len(original) > 255 || !utf8.ValidString(original) || strings.ContainsAny(original, "\r\n\x00") || !materialFilename.MatchString(filename) {
		a.fail(w, r, 400, "请检查文件名，选择 PDF、DOCX、PPTX、PNG、JPG、WebP 或 GeoJSON 文件")
		return
	}
	reserve := r.ContentLength
	if reserve <= 0 {
		reserve = limit
	}
	release, err := a.reserveDisk(reserve)
	if err != nil {
		a.fail(w, r, 507, "存储空间不足，请清理后重试")
		return
	}
	defer release()
	key := sharedMaterialKey(project, filename)
	if err := a.files.MkdirAll(filepath.Dir(key), 0700); err != nil {
		a.internal(w, r, err)
		return
	}
	file, err := a.files.OpenFile(key, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	// Only a committed row makes the random name reachable through a download.
	committed := false
	defer func() {
		file.Close()
		if !committed {
			a.files.Remove(key)
		}
	}()
	size, err := io.Copy(file, io.LimitReader(part, limit+1))
	var maxErr *http.MaxBytesError
	if size > limit || errors.As(err, &maxErr) {
		a.fail(w, r, 413, tooLarge)
		return
	}
	if err != nil {
		a.fail(w, r, 400, "文件传输未完成，请重新上传")
		return
	}
	if _, err := reader.NextPart(); !errors.Is(err, io.EOF) {
		a.fail(w, r, 400, "每次只能上传一份资料")
		return
	}
	if ext == ".geojson" && size > 8<<20 {
		a.fail(w, r, 413, "GeoJSON 文件不能超过 8 MB，请精简地图数据后重试")
		return
	}
	if !validMaterialContent(file, filepath.Join(a.cfg.DataDir, "uploads", key), size) {
		a.fail(w, r, 400, "资料内容与格式不符，请检查文件后重新上传")
		return
	}
	if err := file.Sync(); err != nil {
		a.internal(w, r, err)
		return
	}
	if a.materials != nil {
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			a.internal(w, r, err)
			return
		}
		if err := a.materials.put(ctx, key, file, size); err != nil {
			a.discardObject(a.materials, key)
			a.fail(w, r, 503, "资料未能保存，请稍后重新上传")
			return
		}
	}
	var id int64
	err = a.db.QueryRowContext(ctx, `INSERT INTO project_materials(project_id,category,filename,original_name,size_bytes)
 VALUES(?,?,?,?,?) RETURNING id`, project, category, filename, original, size).Scan(&id)
	if err != nil {
		a.discardObject(a.materials, key)
		a.internal(w, r, err)
		return
	}
	committed = true
	a.audit(r, "project", project, "上传共享资料", id)
	http.Redirect(w, r, fmt.Sprintf("%s?done=upload#material-%d", path, id), http.StatusSeeOther)
}

func validMaterialContent(file *os.File, path string, size int64) bool {
	if size == 0 {
		return false
	}
	var header [512]byte
	n, err := file.ReadAt(header[:], 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return false
	}
	ext := extension(path)
	switch ext {
	case ".pdf":
		return http.DetectContentType(header[:n]) == "application/pdf"
	case ".docx":
		return validateDOCX(path) == nil
	case ".pptx":
		z, err := zip.NewReader(file, size)
		if err != nil || len(z.File) > 4096 {
			return false
		}
		var types, rels, presentation bool
		for _, entry := range z.File {
			if entry.Flags&1 != 0 || strings.HasSuffix(strings.ToLower(entry.Name), "vbaproject.bin") {
				return false
			}
			switch entry.Name {
			case "[Content_Types].xml":
				types = true
			case "_rels/.rels":
				rels = true
			case "ppt/presentation.xml":
				presentation = entry.UncompressedSize64 > 0
			}
		}
		return types && rels && presentation
	case ".geojson":
		data := make([]byte, size)
		var geo struct{ Type string }
		if _, err := file.ReadAt(data, 0); err != nil || json.Unmarshal(data, &geo) != nil {
			return false
		}
		switch geo.Type {
		case "FeatureCollection", "Feature", "Point", "MultiPoint", "LineString", "MultiLineString", "Polygon", "MultiPolygon", "GeometryCollection":
			return true
		}
		return false
	default:
		return acceptedHeader(ext, header[:n])
	}
}

func migrateSharedMaterials(ctx context.Context, db *sql.DB, dir, mode string, o *workObjects) error {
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
		size, added, err := syncWork(ctx, o, mode, ref.key, file, ref.size)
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
