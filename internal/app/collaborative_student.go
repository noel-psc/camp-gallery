package app

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/identity"
	"sweet-camp/internal/textutil"
)

func setCollaborativePrivateHeaders(w http.ResponseWriter) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
}

func (a *App) collaborativeStudentContext(w http.ResponseWriter, r *http.Request) (collaborative.Student, collaborative.Campaign, collaborative.Group, bool) {
	setCollaborativePrivateHeaders(w)
	student, err := collaborative.GetStudentByToken(r.Context(), a.db, r.PathValue("token"))
	if errors.Is(err, sql.ErrNoRows) {
		a.collaborativeFail(w, r, "", 404, "没有找到这个个人作品空间，请核对最新二维码或联系老师")
		return collaborative.Student{}, collaborative.Campaign{}, collaborative.Group{}, false
	}
	if err != nil {
		a.internal(w, r, err)
		return collaborative.Student{}, collaborative.Campaign{}, collaborative.Group{}, false
	}
	camp, err := collaborative.GetCampaignByID(r.Context(), a.db, student.CampaignID)
	if err != nil {
		a.internal(w, r, err)
		return collaborative.Student{}, collaborative.Campaign{}, collaborative.Group{}, false
	}
	// Legacy links can still read their own work. All writes, including
	// every chunk operation, enter through this same context.
	if camp.Historical {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			return student, camp, collaborative.Group{}, true
		}
		a.fail(w, r, http.StatusForbidden, "本期由老师按站提交小组作品，个人作品仅供查看和下载。")
		return collaborative.Student{}, collaborative.Campaign{}, collaborative.Group{}, false
	}
	grp, err := collaborative.GetGroupByNo(r.Context(), a.db, camp.ID, student.GroupNo)
	if err != nil {
		a.internal(w, r, err)
		return collaborative.Student{}, collaborative.Campaign{}, collaborative.Group{}, false
	}
	return student, camp, grp, true
}

func (a *App) collaborativeStudentSpace(w http.ResponseWriter, r *http.Request) {
	student, camp, grp, ok := a.collaborativeStudentContext(w, r)
	if !ok {
		return
	}
	assetsList, err := collaborative.ListAssets(r.Context(), a.db, collaborative.AssetFilter{
		CampaignID: camp.ID,
		StudentID:  student.ID,
	})
	if err != nil {
		a.internal(w, r, err)
		return
	}
	sharePath := "/c/" + url.PathEscape(camp.ShareToken)
	if camp.Historical && len(assetsList) == 0 {
		http.Redirect(w, r, sharePath, http.StatusSeeOther)
		return
	}
	page := collaborativePage{
		Title:          "我的作品",
		Campaign:       camp,
		SharePath:      sharePath,
		IsStudentSpace: true,
		Student:        student,
		Group:          grp,
		Assets:         assetsList,
	}
	if !camp.Historical {
		if !camp.GroupsOnly {
			page.Station, err = collaborative.GetStationByNo(r.Context(), a.db, camp.ID, grp.StationNo)
			if err != nil {
				a.internal(w, r, err)
				return
			}
		}
		err = a.db.QueryRowContext(r.Context(), `SELECT task FROM project_sessions WHERE kind='collaborative' AND activity_id=?`, camp.ID).Scan(&page.SessionTask)
		if err != nil {
			a.internal(w, r, err)
			return
		}
		// Native form POSTs need a non-null Origin. Never send the personal URL path.
		w.Header().Set("Referrer-Policy", "strict-origin")
		page.Title = student.Name + " · 个人作品空间"
		page.Editable = camp.Editable(a.now())
		page.RequestID = identity.Token()
	}
	a.collaborativeRender(w, r, "collaborative_space", page, 200)
}

func (a *App) collaborativeStudentUpload(w http.ResponseWriter, r *http.Request) {
	student, camp, grp, ok := a.collaborativeStudentContext(w, r)
	if !ok {
		return
	}
	if !camp.Editable(a.now()) {
		a.fail(w, r, 403, "上传时间已结束，作品可继续查看，如需补录请联系老师")
		return
	}
	a.handleCollaborativeUpload(w, r, collaborativeUploadTarget{
		Campaign:     camp,
		Scope:        "student",
		StudentID:    student.ID,
		StudentToken: student.Token,
		GroupID:      grp.ID,
		StationID:    grp.StationID,
		Source:       "student",
		IsTeacher:    false,
		RedirectURL:  "/m/" + url.PathEscape(student.Token) + "?notice=" + url.QueryEscape("老师已收到你的作品。"),
	})
}

func (a *App) collaborativeStudentEditAsset(w http.ResponseWriter, r *http.Request) {
	student, camp, _, ok := a.collaborativeStudentContext(w, r)
	if !ok {
		return
	}
	if !camp.Editable(a.now()) {
		a.fail(w, r, 403, "上传时间已结束，个人草稿已转为只读")
		return
	}
	if !a.parseForm(w, r) {
		return
	}
	assetID, err := parseID(r.PathValue("id"))
	if err != nil {
		a.fail(w, r, 404, "作品不存在")
		return
	}
	version := r.FormValue("asset_version")
	if version == "" {
		a.fail(w, r, 409, "页面已更新，请刷新后重试")
		return
	}
	action := r.FormValue("action")
	var notice string
	switch action {
	case "delete":
		soft, removed, err := collaborative.DeleteStudentAsset(r.Context(), a.db, student, assetID, version)
		if errors.Is(err, sql.ErrNoRows) {
			a.fail(w, r, 404, "作品不存在")
			return
		}
		if err != nil {
			if err.Error() == "stale_version" {
				a.fail(w, r, 409, "作品已更新或删除，请刷新页面后重试")
				return
			}
			a.internal(w, r, err)
			return
		}
		if len(removed) > 0 {
			var files [2]string
			copy(files[:], removed)
			a.removeWorkFilesIfUnreferenced("collaborative", student.CampaignID, files)
		}
		if soft {
			notice = "已从个人空间移除；该素材已用于公开展示，公开页面保留不变，撤回请联系老师"
		} else {
			notice = "作品已从个人空间删除"
		}
	case "save":
		ast, err := collaborative.GetAsset(r.Context(), a.db, camp.ID, assetID)
		if errors.Is(err, sql.ErrNoRows) || ast.StudentID != student.ID {
			a.fail(w, r, 404, "作品不存在")
			return
		}
		if err != nil {
			a.internal(w, r, err)
			return
		}
		title := textutil.Truncate(r.FormValue("title"), 100)
		if title == "" {
			a.fail(w, r, 400, "作品名称不能为空")
			return
		}
		expected := ast.Filename
		if ast.Kind == "note" {
			expected = "note"
		}
		if version != expected {
			a.fail(w, r, 409, "作品已更新，请刷新后重试")
			return
		}
		body := ast.Body
		if ast.Kind == "note" {
			body = strings.TrimSpace(strings.ReplaceAll(r.FormValue("body"), "\r\n", "\n"))
			if body == "" || !utf8.ValidString(body) || utf8.RuneCountInString(body) > camp.MaxTextChars {
				a.fail(w, r, 400, "感想文字不能为空且不能超过限制字数")
				return
			}
		}
		err = collaborative.UpdateStudentAsset(r.Context(), a.db, student, ast, title, body, a.now())
		if errors.Is(err, sql.ErrNoRows) {
			a.fail(w, r, 409, "作品已更新或删除，请刷新页面")
			return
		}
		if err != nil {
			a.internal(w, r, err)
			return
		}
		notice = "个人作品信息已保存"
	default:
		a.fail(w, r, 400, "无效操作")
		return
	}
	http.Redirect(w, r, "/m/"+url.PathEscape(student.Token)+"?notice="+url.QueryEscape(notice), http.StatusSeeOther)
}

func (a *App) collaborativeStudentMedia(w http.ResponseWriter, r *http.Request) {
	student, camp, _, ok := a.collaborativeStudentContext(w, r)
	if !ok {
		return
	}
	assetID, err := parseID(r.PathValue("id"))
	if err != nil {
		a.fail(w, r, 404, "没有找到这件作品")
		return
	}
	ast, err := collaborative.GetAsset(r.Context(), a.db, camp.ID, assetID)
	if errors.Is(err, sql.ErrNoRows) || ast.StudentID != student.ID || ast.Filename == "" {
		a.fail(w, r, 404, "没有找到这件作品")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	query := r.URL.Query()
	if v := query.Get("v"); v != "" && v != ast.Filename {
		a.fail(w, r, 404, "这件作品已删除或替换")
		return
	}
	a.serveCollaborativeFile(w, r, ast.CampaignID, ast.Filename, ast.PreviewFilename, ast.OriginalName, ast.MimeType, ast.Filename, true)
}
