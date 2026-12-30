package app

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"sweet-camp/internal/identity"
	"sweet-camp/internal/media"
)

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
	ext := media.Extension(original)
	filename := identity.Token() + ext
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
	var file *os.File
	var validatePath string
	committed := false
	if a.materials != nil {
		stageRoot := filepath.Join(a.cfg.DataDir, "uploads", ".staging")
		if err := os.MkdirAll(stageRoot, 0700); err != nil {
			a.internal(w, r, err)
			return
		}
		stageDir, err := os.MkdirTemp(stageRoot, "material-*")
		if err != nil {
			a.internal(w, r, err)
			return
		}
		defer os.RemoveAll(stageDir)
		validatePath = filepath.Join(stageDir, filename)
		file, err = os.OpenFile(validatePath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			a.internal(w, r, err)
			return
		}
		defer file.Close()
	} else {
		if err := a.files.MkdirAll(filepath.Dir(key), 0700); err != nil {
			a.internal(w, r, err)
			return
		}
		file, err = a.files.OpenFile(key, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			a.internal(w, r, err)
			return
		}
		validatePath = filepath.Join(a.cfg.DataDir, "uploads", key)
		// Only a committed row makes the random name reachable through a download.
		defer func() {
			file.Close()
			if !committed {
				a.files.Remove(key)
			}
		}()
	}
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
	if !validMaterialContent(file, validatePath, size) {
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
		if err := a.materials.Put(ctx, key, file, size); err != nil {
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
	ext := media.Extension(path)
	switch ext {
	case ".pdf":
		return http.DetectContentType(header[:n]) == "application/pdf"
	case ".docx":
		return media.ValidateDOCX(path) == nil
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
