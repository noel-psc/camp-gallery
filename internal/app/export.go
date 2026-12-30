package app

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"

	"sweet-camp/internal/export"
	"sweet-camp/internal/individual"
)

func (a *App) exportWorks(w http.ResponseWriter, r *http.Request) {
	page, ok := a.selectedPage(w, r)
	if !ok {
		return
	}
	if !page.CanManage {
		a.fail(w, r, 403, "仅负责人可导出作品")
		return
	}
	a.streamExport(w, r, "individual", page.Activity.Title, func(dst io.Writer) error {
		return a.writeIndividualExport(r.Context(), dst, page.Activity)
	})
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
	export.SetHeaders(w, scope, title, a.now())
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

func (a *App) openExportFile(ctx context.Context, prefix workPrefix, filename string) (io.ReadCloser, os.FileInfo, error) {
	if !validPreviewName(filename) {
		return nil, nil, os.ErrNotExist
	}
	key := prefix.key(workFile{name: filename})
	if a.objects != nil {
		body, err := a.objects.Get(ctx, key)
		return body, nil, err
	}
	file, err := a.files.Open(key)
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
func (a *App) writeExportFile(ctx context.Context, archive *zip.Writer, prefix workPrefix, path, filename string, buf []byte) (string, error) {
	file, info, err := a.openExportFile(ctx, prefix, filename)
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
	Student individual.Student
	Works   []individual.Work
}

// Read a consistent roster (including students with no submissions) and
// release the sole database connection before opening any originals.
func (a *App) individualExportData(ctx context.Context, activityID int64) ([]studentWorks, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT s.id,s.class_name,s.student_number,s.name,s.token,
 COALESCE(w.id,0),COALESCE(w.filename,''),COALESCE(w.preview_filename,''),COALESCE(w.original_name,''),COALESCE(w.title,''),COALESCE(w.created_at,'')
 FROM students s LEFT JOIN works w ON w.student_id=s.id WHERE s.activity_id=?
 ORDER BY s.class_name,s.student_number,s.id,w.id DESC`, activityID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var data []studentWorks
	for rows.Next() {
		var s individual.Student
		var w individual.Work
		if err := rows.Scan(&s.ID, &s.ClassName, &s.StudentNumber, &s.Name, &s.Token, &w.ID, &w.Filename, &w.PreviewFilename, &w.OriginalName, &w.Title, &w.CreatedAt); err != nil {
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

func (a *App) writeIndividualExport(ctx context.Context, dst io.Writer, activity individual.Activity) error {
	prefix, err := a.workPrefix(ctx, "individual", activity.ID)
	if err != nil {
		return err
	}
	data, err := a.individualExportData(ctx, activity.ID)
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
		base := export.Component(child.ClassName) + "/" + export.Component(number+"_"+child.Name)
		folder := base
		for n := 0; used[folder]; n++ {
			folder = fmt.Sprintf("%s_空间%d_%d", base, child.ID, n)
		}
		used[folder] = true
		if _, err := archive.Create(folder + "/"); err != nil {
			return err
		}
		if len(entry.Works) == 0 {
			_ = writer.Write([]string{export.Cell(child.ClassName), export.Cell(child.StudentNumber), export.Cell(child.Name), "", "", "", "", "尚未上传", export.Cell(activity.Title)})
		}
		for _, work := range entry.Works {
			path := fmt.Sprintf("%s/%d_%s", folder, work.ID, export.Component(work.OriginalName))
			status, err := a.writeExportFile(ctx, archive, prefix, path, work.Filename, buf)
			if err != nil {
				return err
			}
			_ = writer.Write([]string{export.Cell(child.ClassName), export.Cell(child.StudentNumber), export.Cell(child.Name), export.Cell(work.Title), export.Cell(work.OriginalName), work.CreatedAt, export.Cell(path), status, export.Cell(activity.Title)})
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
