package app

import (
	"archive/zip"
	"bytes"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	qrcode "github.com/skip2/go-qrcode"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/export"
	"sweet-camp/internal/individual"
	"sweet-camp/internal/session"
)

func (a *App) individualQRZip(w http.ResponseWriter, r *http.Request) {
	page, ok := a.selectedPage(w, r)
	if !ok {
		return
	}
	if !page.CanManage {
		a.fail(w, r, 403, "仅负责人可下载学生二维码")
		return
	}
	q, id, ok := a.qrFilters(w, r, 0)
	if !ok {
		return
	}
	students, err := individual.ListStudents(r.Context(), a.db, page.Activity.ID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	page.filterRoster(q, students, id)
	a.studentQRZip(w, r, page.Activity.Title, "/s/", len(page.Students), func(i int) (string, string, string) {
		st := &page.Students[i]
		return st.StudentNumber, st.Name, st.Token
	})
}

func (a *App) collaborativeAdminQRZip(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.collaborativeAdminCampaignFromQuery(w, r)
	if !ok || !a.collaborativeAdminRequireManage(w, r, camp.ID) {
		return
	}
	q, id, ok := a.qrFilters(w, r, camp.GroupCount)
	if !ok {
		return
	}
	students, err := collaborative.ListStudents(r.Context(), a.db, camp.ID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	page := collaborativePage{StudentIDFilter: id}
	page.filterRoster(q, students)
	a.studentQRZip(w, r, camp.Title, "/m/", len(page.Students), func(i int) (string, string, string) {
		st := &page.Students[i]
		return st.StudentCode, st.Name, st.Token
	})
}

// Invalid filters must not silently expand a download to the whole roster.
func (a *App) qrFilters(w http.ResponseWriter, r *http.Request, groups int) (url.Values, int64, bool) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		a.fail(w, r, 400, "名单筛选条件无效")
		return nil, 0, false
	}
	for _, values := range q {
		if len(values) > 1 {
			a.fail(w, r, 400, "名单筛选条件重复")
			return nil, 0, false
		}
	}
	if raw := q.Get("group"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > groups {
			a.fail(w, r, 400, "小组编号无效")
			return nil, 0, false
		}
	}
	if state := q.Get("submission"); state != "" && state != "missing" && state != "submitted" {
		a.fail(w, r, 400, "提交状态无效")
		return nil, 0, false
	}
	var id int64
	if q.Has("student") {
		id, err = parseID(q.Get("student"))
		if err != nil {
			a.fail(w, r, 400, "无效学生编号")
			return nil, 0, false
		}
	}
	return q, id, true
}

// These basenames cannot be extracted as ordinary files on Windows.
var qrDeviceName = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[1-9¹²³]|lpt[1-9¹²³]) *\.`)

func validQRFilename(filename string) bool {
	return utf8.ValidString(filename) && len(filename) <= 255 &&
		!strings.HasPrefix(filename, ".") && !strings.ContainsAny(filename, `/\<>:"|?*`) &&
		strings.IndexFunc(filename, unicode.IsControl) < 0 && !qrDeviceName.MatchString(filename)
}

func qrFilenameKey(r rune) rune {
	next := unicode.SimpleFold(r)
	for next > r {
		next = unicode.SimpleFold(next)
	}
	return next
}

func (a *App) studentQRZip(w http.ResponseWriter, r *http.Request, title, prefix string, count int, student func(int) (number, name, token string)) {
	if count == 0 {
		if r.URL.Query().Has("student") {
			a.fail(w, r, 404, "本期筛选结果中没有这名学生")
		} else {
			a.fail(w, r, 400, "没有可下载二维码的学生，请先导入名单或调整筛选条件")
		}
		return
	}
	select {
	case a.qrExportSlots <- struct{}{}:
		defer func() { <-a.qrExportSlots }()
	default:
		a.fail(w, r, 429, "正在打包二维码，请稍候几秒再试")
		return
	}
	// Finish the archive before committing a download, even if the last row fails.
	var data bytes.Buffer
	archive := zip.NewWriter(&data)
	used := make(map[string]bool, count)
	base := strings.TrimRight(a.cfg.PublicBaseURL, "/") + prefix
	for i := range count {
		if r.Context().Err() != nil {
			return
		}
		number, name, token := student(i)
		if strings.TrimSpace(number) == "" {
			a.fail(w, r, 400, fmt.Sprintf("%s 缺少学号，请补全学号后再下载", name))
			return
		}
		if strings.TrimSpace(name) == "" {
			a.fail(w, r, 400, fmt.Sprintf("学号 %s 缺少姓名，请补全姓名后再下载", number))
			return
		}
		filename := number + name + ".png"
		if !validQRFilename(filename) {
			a.fail(w, r, 400, fmt.Sprintf("%s 的学号或姓名无法用作文件名，请检查长度和特殊字符", name))
			return
		}
		key := strings.Map(qrFilenameKey, filename)
		if used[key] {
			a.fail(w, r, 400, fmt.Sprintf("二维码文件名重复：%s。请按班级分别下载，或核对学号和姓名", filename))
			return
		}
		used[key] = true
		png, err := qrcode.Encode(base+url.PathEscape(token), qrcode.Medium, 360)
		if err != nil {
			a.internal(w, r, err)
			return
		}
		if err := writeZipBytes(archive, filename, png); err != nil {
			a.internal(w, r, err)
			return
		}
	}
	if err := archive.Close(); err != nil {
		a.internal(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{
		"filename": export.Component(title) + "_学生二维码_" + a.now().In(session.Shanghai).Format("20060102_150405") + ".zip",
	}))
	w.Header().Set("Content-Length", strconv.Itoa(data.Len()))
	if _, err := data.WriteTo(pacedWriter{ResponseWriter: w, ctx: r.Context(), budget: a.downloadBudget}); err != nil {
		a.logger.Warn("qr zip interrupted", "error", err)
	}
}
