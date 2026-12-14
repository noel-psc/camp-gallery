package app

import (
	"archive/zip"
	"database/sql"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"strings"

	qrcode "github.com/skip2/go-qrcode"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/export"
	"sweet-camp/internal/session"
)

func (a *App) collaborativeAdminQRShare(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.collaborativeAdminCampaignFromQuery(w, r)
	if !ok {
		return
	}
	a.serveCollaborativeShareQR(w, r, camp)
}

func (a *App) collaborativeBookQR(w http.ResponseWriter, r *http.Request) {
	if camp, ok := a.collaborativeCampaignFromPath(w, r); ok {
		a.serveCollaborativeShareQR(w, r, camp)
	}
}

func (a *App) serveCollaborativeShareQR(w http.ResponseWriter, r *http.Request, camp collaborative.Campaign) {
	target := strings.TrimRight(a.cfg.PublicBaseURL, "/") + "/c/" + url.PathEscape(camp.ShareToken)
	png, err := qrcode.Encode(target, qrcode.Medium, 360)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(png)
}

func (a *App) collaborativeAdminQRStudent(w http.ResponseWriter, r *http.Request) {
	student, err := collaborative.GetStudentByToken(r.Context(), a.db, r.PathValue("token"))
	if errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, 404, "学生空间不存在")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if !a.collaborativeAdminRequireManage(w, r, student.CampaignID) {
		return
	}
	target := strings.TrimRight(a.cfg.PublicBaseURL, "/") + "/m/" + url.PathEscape(student.Token)
	png, err := qrcode.Encode(target, qrcode.Medium, 360)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(png)
}

func (a *App) collaborativeAdminQRZip(w http.ResponseWriter, r *http.Request) {
	select {
	case a.qrExportSlots <- struct{}{}:
		defer func() { <-a.qrExportSlots }()
	default:
		a.fail(w, r, 429, "正在打包二维码，请稍候几秒再试")
		return
	}
	camp, ok := a.collaborativeAdminCampaignFromQuery(w, r)
	if !ok {
		return
	}
	if !a.collaborativeAdminRequireManage(w, r, camp.ID) {
		return
	}
	students, err := collaborative.ListStudents(r.Context(), a.db, camp.ID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(a.now().Add(a.cfg.UploadTimeout))
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{
		"filename": export.Component(camp.Title) + "_二维码_" + a.now().In(session.Shanghai).Format("20060102_150405") + ".zip",
	}))
	archive := zip.NewWriter(pacedWriter{ResponseWriter: w, ctx: r.Context(), budget: a.downloadBudget})
	sharePNG, err := qrcode.Encode(strings.TrimRight(a.cfg.PublicBaseURL, "/")+"/c/"+url.PathEscape(camp.ShareToken), qrcode.Medium, 360)
	if err == nil {
		if err := writeZipBytes(archive, "全班公开只读分享码.png", sharePNG); err != nil {
			a.logger.Warn("qr zip interrupted", "error", err)
			return
		}
	}
	used := map[string]bool{}
	for _, st := range students {
		if r.Context().Err() != nil {
			return
		}
		png, err := qrcode.Encode(strings.TrimRight(a.cfg.PublicBaseURL, "/")+"/m/"+url.PathEscape(st.Token), qrcode.Medium, 360)
		if err != nil {
			continue
		}
		dir := collaborativeGroupFolder(camp.GroupsOnly, st.GroupNo, st.GroupName, st.StationName)
		base := fmt.Sprintf("%s/%s-%s-%s", dir, export.Component(st.ClassName), export.Component(st.StudentCode), export.Component(st.Name))
		entry := base + ".png"
		for n := 1; used[entry]; n++ {
			entry = fmt.Sprintf("%s_%d.png", base, n)
		}
		used[entry] = true
		if err := writeZipBytes(archive, entry, png); err != nil {
			a.logger.Warn("qr zip interrupted", "error", err)
			return
		}
	}
	if err := archive.Close(); err != nil {
		a.logger.Warn("qr zip close failed", "error", err)
	}
}
