package main

import (
	"database/sql"
	"errors"
	"mime"
	"net/http"
	"net/url"
)

func (a *App) studentActivity(w http.ResponseWriter, r *http.Request) (Student, Activity, bool) {
	child, err := getStudent(r.Context(), a.db, r.PathValue("token"))
	if errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, 404, "没有找到这个作品空间，请核对二维码")
		return Student{}, Activity{}, false
	}
	if err != nil {
		a.internal(w, r, err)
		return Student{}, Activity{}, false
	}
	activity, err := getActivity(r.Context(), a.db, child.ActivityID)
	if err != nil {
		a.internal(w, r, err)
		return child, activity, false
	}
	return child, activity, true
}
func (a *App) space(w http.ResponseWriter, r *http.Request) {
	child, activity, ok := a.studentActivity(w, r)
	if !ok {
		return
	}
	works, err := listWorks(r.Context(), a.db, child.ID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	canEdit := activity.Editable(a.now())
	var prefix workPrefix
	for i := range works {
		if works[i].IsArticle() {
			if prefix == "" {
				prefix, err = a.workPrefix(r.Context(), "individual", activity.ID)
				if err != nil {
					a.internal(w, r, err)
					return
				}
			}
			works[i].ArticleText = a.articleText(prefix, works[i])
		}
	}
	editing := canEdit && (len(works) == 0 || r.URL.Query().Get("edit") == "1")
	task, err := a.sessionTask(r.Context(), "individual", activity.ID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	web, err := a.sessionPage(r.Context(), "individual", activity.ID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	a.render(w, r, "space", Page{WebPage: web, Title: web.Title, SessionTask: task, Student: child, Activity: activity, Works: works, Editable: canEdit, Editing: editing, RequestID: randomID()}, 200)
}
func (a *App) media(w http.ResponseWriter, r *http.Request) {
	child, _, ok := a.studentActivity(w, r)
	if !ok {
		return
	}
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		a.fail(w, r, 404, "没有找到这件作品")
		return
	}
	var work Work
	err = a.db.QueryRowContext(r.Context(), "SELECT filename,preview_filename,original_name FROM works WHERE id=? AND student_id=?", id, child.ID).Scan(&work.Filename, &work.PreviewFilename, &work.OriginalName)
	if errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, 404, "没有找到这件作品")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	query := r.URL.Query()
	if version := query.Get("v"); version != "" && version != work.Filename {
		a.fail(w, r, 404, "这件作品已删除或替换")
		return
	}
	if !validPreviewName(work.Filename) {
		a.fail(w, r, 404, "作品文件不存在")
		return
	}
	prefix, ok := a.mediaPrefix(w, r, "individual", child.ActivityID)
	if !ok {
		return
	}
	size := query.Get("size")
	download := work.IsDocument() || query.Get("download") == "1"
	target, suffix := a.selectWorkFile(prefix, work.Filename, work.PreviewFilename, size, download)
	etag := work.Filename + suffix
	contentType := mime.TypeByExtension(extension(target.name))
	if work.IsDocument() {
		contentType = collaborativeMimeByExt[".docx"]
	} else if contentType == "" {
		contentType = "application/octet-stream"
	}
	if a.objects != nil {
		a.redirectSignedObject(w, r, prefix.key(target), work.OriginalName, contentType, download, workMediaTTL)
		return
	}
	file, err := a.files.Open(prefix.key(target))
	if err != nil {
		a.fail(w, r, 404, "作品文件暂时不可用，请联系老师")
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		a.fail(w, r, 404, "作品文件不存在")
		return
	}
	w.Header().Set("Content-Type", contentType)
	disposition := "inline"
	if download {
		disposition = "attachment"
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": work.OriginalName}))
	// SQLite can reuse a deleted work ID. Cache only URLs bound to this file.
	w.Header().Set("ETag", `"`+etag+`"`)
	if query.Get("v") == work.Filename && (size == "" || target.preview) {
		w.Header().Set("Cache-Control", "private, max-age=3600")
	} else {
		w.Header().Set("Cache-Control", "private, no-cache")
	}
	http.ServeContent(pacedWriter{ResponseWriter: w, ctx: r.Context(), budget: a.downloadBudget}, r, work.OriginalName, info.ModTime(), file)
}
func (a *App) editWork(w http.ResponseWriter, r *http.Request) {
	child, activity, ok := a.studentActivity(w, r)
	if !ok {
		return
	}
	if !activity.Editable(a.now()) {
		a.fail(w, r, 403, "上传时间已结束，作品可以继续查看")
		return
	}
	if !a.parseForm(w, r) {
		return
	}
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		a.fail(w, r, 404, "作品不存在")
		return
	}
	var exists int
	if err := a.db.QueryRowContext(r.Context(), "SELECT count(*) FROM works WHERE id=? AND student_id=?", id, child.ID).Scan(&exists); err != nil {
		a.internal(w, r, err)
		return
	}
	if exists == 0 {
		a.fail(w, r, 404, "作品不存在")
		return
	}
	filename := r.FormValue("work_version")
	if filename == "" {
		a.fail(w, r, 409, "作品页面已更新，请刷新后重试")
		return
	}
	action := r.FormValue("action")
	var previewFilename string
	// Match both immutable file identity and current space token in the mutation.
	predicate := " WHERE id=? AND student_id=? AND filename=? AND EXISTS (SELECT 1 FROM students WHERE id=? AND token=?)"
	if action == "delete" {
		err = a.db.QueryRowContext(r.Context(), "DELETE FROM works"+predicate+" RETURNING preview_filename", id, child.ID, filename, child.ID, child.Token).Scan(&previewFilename)
	} else if action == "save" {
		title := truncate(r.FormValue("title"), 100)
		if title == "" {
			a.fail(w, r, 400, "作品名称不能为空")
			return
		}
		err = a.db.QueryRowContext(r.Context(), "UPDATE works SET title=?"+predicate+" RETURNING preview_filename", title, id, child.ID, filename, child.ID, child.Token).Scan(&previewFilename)
	} else {
		a.fail(w, r, 400, "无效操作")
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, 409, "作品已删除或替换，请刷新页面")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if action == "delete" {
		a.removeWorkFilesIfUnreferenced("individual", child.ActivityID, [2]string{filename, previewFilename})
	}
	a.auditIndividualHelp(r, child, map[string]string{"delete": "教师删除作品", "save": "教师编辑作品"}[action])
	http.Redirect(w, r, "/s/"+url.PathEscape(child.Token)+"?edit=1&notice="+url.QueryEscape("作品已更新"), 303)
}
