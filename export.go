package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

func exportComponent(value string) string {
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`/\<>:"|?*`, r) {
			return '_'
		}
		return r
	}, value)
	value = strings.Trim(value, " .")
	value = truncate(value, 100)
	for len(value) > 200 {
		_, size := utf8.DecodeLastRuneInString(value)
		value = value[:len(value)-size]
	}
	if value == "" {
		return "未命名"
	}
	return value
}
func csvCell(value string) string {
	trimmed := strings.TrimLeftFunc(value, unicode.IsSpace)
	if trimmed != "" && strings.ContainsRune("=+-@", rune(trimmed[0])) {
		return "'" + value
	}
	return value
}
func (a *App) exportWorks(w http.ResponseWriter, r *http.Request) {
	page, ok := a.selectedPage(w, r)
	if !ok {
		return
	}
	if !page.CanManage {
		a.fail(w, r, 403, "仅负责人可导出作品")
		return
	}
	a.streamExport(w, r, "heart", page.Activity.Title, func(dst io.Writer) error {
		return a.writeHeartExport(r.Context(), dst, page.Activity)
	})
}

func exportFilename(scope, title string, created time.Time) string {
	suffix := "_作品_"
	if scope == "hl" {
		suffix = "_全部成果_"
	}
	return exportComponent(title) + suffix + created.In(shanghai).Format("20060102_150405") + ".zip"
}

func exportHeaders(w http.ResponseWriter, scope, title string, created time.Time) {
	name := exportFilename(scope, title, created)
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
}

type exportStream struct {
	pacedWriter
	started bool
}

func (s *exportStream) Write(p []byte) (int, error) {
	n, err := s.pacedWriter.Write(p)
	if n > 0 {
		s.started = true
	}
	return n, err
}

func (a *App) streamExport(w http.ResponseWriter, r *http.Request, scope, title string, write func(io.Writer) error) {
	select {
	case a.exportSlots <- struct{}{}:
		defer func() { <-a.exportSlots }()
	default:
		a.fail(w, r, 429, "已有作品正在导出，请稍后再试")
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(a.now().Add(a.cfg.UploadTimeout))
	exportHeaders(w, scope, title, a.now())
	dst := &exportStream{pacedWriter: pacedWriter{ResponseWriter: w, ctx: r.Context(), budget: a.downloadBudget}}
	if err := write(dst); err != nil {
		if !dst.started && r.Context().Err() == nil {
			w.Header().Del("Content-Disposition")
			w.Header().Del("Content-Type")
			a.internal(w, r, err)
			return
		}
		// Don't append an error page or central directory to a partial ZIP.
		a.logger.Warn("export interrupted", "scope", scope, "error", err)
	}
}

func (a *App) openExportFile(ctx context.Context, prefix workPrefix, scope, filename string) (io.ReadCloser, os.FileInfo, error) {
	if filename == "" || filepath.Base(filename) != filename || strings.HasPrefix(filename, ".") {
		return nil, nil, os.ErrNotExist
	}
	if a.objects != nil {
		body, err := a.objects.get(ctx, prefix.key(workFile{name: filename}))
		return body, nil, err
	}
	root := a.files
	if scope == "hl" {
		root = a.hlFiles
	}
	file, err := root.Open(filename)
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		if err == nil {
			err = os.ErrNotExist
		}
		return nil, nil, err
	}
	return file, info, nil
}

// Missing originals are recorded in the manifest. Once an entry has been
// started, any read or write error must instead abort the entire archive.
func (a *App) writeExportFile(ctx context.Context, archive *zip.Writer, prefix workPrefix, scope, path, filename string, buf []byte) (string, error) {
	file, info, err := a.openExportFile(ctx, prefix, scope, filename)
	if errors.Is(err, os.ErrNotExist) {
		return "文件缺失", nil
	}
	if err != nil {
		return "", err
	}
	defer file.Close()
	header := &zip.FileHeader{Name: path, Method: zip.Store}
	if info != nil {
		header.SetModTime(info.ModTime())
	}
	dst, err := archive.CreateHeader(header)
	if err != nil {
		return "", err
	}
	n, err := io.CopyBuffer(dst, struct{ io.Reader }{file}, buf)
	if err != nil {
		return "", err
	}
	if info != nil && n != info.Size() {
		return "", io.ErrUnexpectedEOF
	}
	return "已导出", nil
}

type studentWorks struct {
	Student Student
	Works   []Work
}

// Read a consistent roster (including students with no submissions) and
// release the sole database connection before opening any originals.
func (a *App) heartExportData(ctx context.Context, activityID int64) ([]studentWorks, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT s.id,s.class_name,s.student_number,s.name,
 COALESCE(w.id,0),COALESCE(w.filename,''),COALESCE(w.original_name,''),COALESCE(w.title,''),COALESCE(w.created_at,'')
 FROM students s LEFT JOIN works w ON w.student_id=s.id WHERE s.activity_id=?
 ORDER BY s.class_name,s.student_number,s.id,w.id DESC`, activityID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var data []studentWorks
	for rows.Next() {
		var s Student
		var w Work
		if err := rows.Scan(&s.ID, &s.ClassName, &s.StudentNumber, &s.Name, &w.ID, &w.Filename, &w.OriginalName, &w.Title, &w.CreatedAt); err != nil {
			return nil, err
		}
		if len(data) == 0 || data[len(data)-1].Student.ID != s.ID {
			data = append(data, studentWorks{Student: s})
		}
		if w.ID != 0 {
			entry := &data[len(data)-1]
			entry.Works = append(entry.Works, w)
		}
	}
	return data, rows.Err()
}

func (a *App) writeHeartExport(ctx context.Context, dst io.Writer, activity Activity) error {
	prefix, err := a.workPrefix(ctx, "heart", activity.ID)
	if err != nil {
		return err
	}
	data, err := a.heartExportData(ctx, activity.ID)
	if err != nil {
		return err
	}
	archive := zip.NewWriter(dst)
	buf := make([]byte, 64<<10)
	var manifest bytes.Buffer
	manifest.WriteString("\xef\xbb\xbf")
	writer := csv.NewWriter(&manifest)
	_ = writer.Write([]string{"班级", "学号", "姓名", "作品名称", "原文件名", "上传时间", "导出路径", "状态", "活动"})
	used := map[string]bool{}
	for _, entry := range data {
		if err := ctx.Err(); err != nil {
			return err
		}
		child := entry.Student
		number := child.StudentNumber
		if number == "" {
			number = "待补学号"
		}
		base := exportComponent(child.ClassName) + "/" + exportComponent(number+"_"+child.Name)
		folder := base
		for n := 0; used[folder]; n++ {
			folder = fmt.Sprintf("%s_空间%d_%d", base, child.ID, n)
		}
		used[folder] = true
		if _, err := archive.Create(folder + "/"); err != nil {
			return err
		}
		if len(entry.Works) == 0 {
			_ = writer.Write([]string{csvCell(child.ClassName), csvCell(child.StudentNumber), csvCell(child.Name), "", "", "", "", "尚未上传", csvCell(activity.Title)})
		}
		for _, work := range entry.Works {
			path := fmt.Sprintf("%s/%d_%s", folder, work.ID, exportComponent(work.OriginalName))
			status, err := a.writeExportFile(ctx, archive, prefix, "heart", path, work.Filename, buf)
			if err != nil {
				return err
			}
			_ = writer.Write([]string{csvCell(child.ClassName), csvCell(child.StudentNumber), csvCell(child.Name), csvCell(work.Title), csvCell(work.OriginalName), work.CreatedAt, csvCell(path), status, csvCell(activity.Title)})
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return err
	}
	entry, err := archive.Create("作品清单.csv")
	if err != nil {
		return err
	}
	if _, err := io.Copy(entry, &manifest); err != nil {
		return err
	}
	return archive.Close()
}
