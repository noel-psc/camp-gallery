package app

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strings"

	qrcode "github.com/skip2/go-qrcode"

	"sweet-camp/internal/collaborative"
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
