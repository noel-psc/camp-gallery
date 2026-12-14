package app

import (
	"mime"
	"net/http"
	"path/filepath"
	"strings"

	"sweet-camp/internal/media"
	"sweet-camp/internal/storage"
)

func collaborativeAllowedExtension(ext string) bool {
	return storage.MediaType(ext) != ""
}

func validPreviewName(name string) bool {
	return name != "" && filepath.Base(name) == name && !strings.HasPrefix(name, ".") && !strings.ContainsAny(name, "\\\x00")
}

func (a *App) previewFileExists(prefix workPrefix, name string) bool {
	if name == "" {
		return false
	}
	info, err := a.files.Stat(prefix.key(workFile{name, true}))
	return err == nil && info.Mode().IsRegular()
}

func (a *App) selectWorkFile(prefix workPrefix, original, stored, size string, download bool) (workFile, string) {
	if !download && validPreviewName(stored) && (size == "preview" || size == "medium") {
		// OSS variants are persisted before the preview name is published.
		if size == "medium" {
			if large := collaborativePreviewLargeName(stored); large != "" && (a.objects != nil || a.previewFileExists(prefix, large)) {
				return workFile{large, true}, "-m"
			}
		}
		if a.objects != nil || a.previewFileExists(prefix, stored) {
			return workFile{stored, true}, "-p"
		}
	}
	return workFile{name: original}, ""
}

// Originals and previews occupy separate namespaces. Check a whole batch in
// one query, then release the SQLite connection before touching any objects.

func (a *App) serveCollaborativeFile(w http.ResponseWriter, r *http.Request, id int64, original, preview, originalName, mimeType, etag string, versioned bool) {
	if !validPreviewName(original) {
		a.fail(w, r, 404, "文件不存在")
		return
	}
	prefix, ok := a.mediaPrefix(w, r, "collaborative", id)
	if !ok {
		return
	}
	query := r.URL.Query()
	download := query.Get("download") == "1"
	target, suffix := a.selectWorkFile(prefix, original, preview, query.Get("size"), download)
	cacheHeader := "private, no-cache"
	if versioned && query.Get("v") == original && (query.Get("size") == "" || target.preview) {
		cacheHeader = "private, max-age=3600"
	}
	ext := media.Extension(target.name)
	contentType := storage.MediaType(ext)
	if contentType == "" {
		contentType = mimeType
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	download = download || ext == ".docx"
	if a.objects != nil {
		a.redirectSignedObject(a.objects, w, r, prefix.key(target), originalName, download, workMediaTTL)
		return
	}
	file, err := a.files.Open(prefix.key(target))
	if err != nil {
		a.fail(w, r, 404, "文件暂时不可用，请联系老师")
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		a.fail(w, r, 404, "文件不存在")
		return
	}
	w.Header().Set("Content-Type", contentType)
	disposition := "inline"
	if download {
		disposition = "attachment"
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": originalName}))
	w.Header().Set("ETag", `"`+etag+suffix+`"`)
	w.Header().Set("Cache-Control", cacheHeader)
	http.ServeContent(pacedWriter{ResponseWriter: w, ctx: r.Context(), budget: a.downloadBudget}, r, originalName, info.ModTime(), file)
}
