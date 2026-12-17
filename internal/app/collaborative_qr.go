package app

import (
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

func (a *App) collaborativeAdminRequireStudentQR(w http.ResponseWriter, r *http.Request, camp collaborative.Campaign) bool {
	if !a.collaborativeAdminRequireManage(w, r, camp.ID) {
		return false
	}
	if camp.Historical {
		a.fail(w, r, http.StatusForbidden, "本期不提供学生个人码，请使用全班公开分享码。")
		return false
	}
	return true
}

func (a *App) collaborativeAdminQRStudent(w http.ResponseWriter, r *http.Request) {
	student, camp, _, ok := a.collaborativeStudentContext(w, r)
	if !ok || !a.collaborativeAdminRequireStudentQR(w, r, camp) {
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
