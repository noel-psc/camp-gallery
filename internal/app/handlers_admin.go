package app

import (
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"sweet-camp/internal/access"
	"sweet-camp/internal/individual"
	"sweet-camp/internal/roster"
	"sweet-camp/internal/session"
	"sweet-camp/internal/submission"
	"sweet-camp/internal/textutil"
)

func (a *App) selectedPage(w http.ResponseWriter, r *http.Request) (Page, bool) {
	activities, err := individual.ListActivities(r.Context(), a.db)
	if err != nil {
		a.internal(w, r, err)
		return Page{}, false
	}
	if access.From(r.Context()) != nil {
		visible := activities[:0]
		for _, activity := range activities {
			if access.Role(r.Context(), "individual", activity.ID) != "" {
				visible = append(visible, activity)
			}
		}
		activities = visible
		if len(activities) == 0 {
			a.fail(w, r, 403, "未分配个人创作活动")
			return Page{}, false
		}
	}
	if len(activities) == 0 {
		a.fail(w, r, 400, "还没有活动")
		return Page{}, false
	}
	selected := activities[0]
	for _, activity := range activities {
		if !activity.Archived {
			selected = activity
			break
		}
	}
	if raw := r.URL.Query().Get("activity"); raw != "" {
		id, err := parseID(raw)
		if err != nil {
			a.fail(w, r, 400, err.Error())
			return Page{}, false
		}
		if access.Role(r.Context(), "individual", id) == "" {
			a.fail(w, r, 403, "无权访问该活动")
			return Page{}, false
		}
		found := false
		for _, activity := range activities {
			if activity.ID == id {
				selected = activity
				found = true
				break
			}
		}
		if !found {
			a.fail(w, r, 400, "所选活动不存在")
			return Page{}, false
		}
	}
	return Page{Title: "学生与作品 · SWEET少年", Activity: selected, Activities: activities, ActiveNav: "students", CanManage: access.CanManage(r.Context(), "individual", selected.ID)}, true
}
func (a *App) admin(w http.ResponseWriter, r *http.Request) {
	page, ok := a.selectedPage(w, r)
	if !ok {
		return
	}
	csv := r.Method == http.MethodGet && r.URL.Query().Get("format") == "csv"
	if (r.Method == http.MethodPost || csv) && !page.CanManage {
		a.fail(w, r, 403, "仅负责人可管理或导出名单")
		return
	}
	if r.Method == http.MethodPost {
		if !a.parseForm(w, r) {
			return
		}
		page.FormClass = strings.TrimSpace(r.FormValue("class_name"))
		page.FormNames = r.FormValue("names")
		entries, err := roster.ParseIndividual(page.FormNames)
		if err == nil && (page.FormClass == "" || len([]rune(page.FormClass)) > 80) {
			err = fmt.Errorf("请填写 1–80 个字的班级名称")
		}
		if err == nil {
			err = individual.ImportRoster(r.Context(), a.db, page.Activity.ID, page.FormClass, entries)
		}
		if err != nil {
			page.Error = err.Error()
		} else {
			a.audit(r, "individual", page.Activity.ID, "导入名单", 0)
			http.Redirect(w, r, fmt.Sprintf("/admin?activity=%d&notice=%s", page.Activity.ID, url.QueryEscape("名单已导入，已有学生的二维码保持不变")), 303)
			return
		}
	}
	students, err := individual.ListStudents(r.Context(), a.db, page.Activity.ID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	page.ClassFilter = r.URL.Query().Get("class")
	page.Search = textutil.Truncate(r.URL.Query().Get("q"), 80)
	page.Submission = r.URL.Query().Get("submission")
	classes := map[string]bool{}
	for _, child := range students {
		classes[child.ClassName] = true
		if !submission.Matches(page.Submission, child.Count) {
			continue
		}
		if page.ClassFilter != "" && child.ClassName != page.ClassFilter {
			continue
		}
		if page.Search != "" && !strings.Contains(strings.ToLower(child.Name+" "+child.StudentNumber), strings.ToLower(page.Search)) {
			continue
		}
		page.Students = append(page.Students, child)
	}
	for name := range classes {
		page.Classes = append(page.Classes, name)
	}
	if csv {
		if err := writeSubmissions(w, page.Activity.Title, page.Students, nil); err != nil {
			a.logger.Error("export submissions", "error", err)
		}
		return
	}
	sort.Strings(page.Classes)
	if access.From(r.Context()) == nil {
		free, err := diskFree(a.cfg.DataDir)
		if err == nil {
			page.FreeSpace = humanBytes(free)
		} else {
			page.FreeSpace = "暂不可用"
		}
	}
	code := 200
	if page.Error != "" {
		code = 400
	}
	a.render(w, r, "admin", page, code)
}
func (a *App) activities(w http.ResponseWriter, r *http.Request) {
	if access.From(r.Context()) != nil {
		a.fail(w, r, 403, "仅总管理员可设置活动")
		return
	}
	page, ok := a.selectedPage(w, r)
	if !ok {
		return
	}
	page.Title = "活动管理 · SWEET少年"
	page.ActiveNav = "activities"
	if r.Method == http.MethodPost {
		if !a.parseForm(w, r) {
			return
		}
		title := strings.TrimSpace(r.FormValue("title"))
		deadline, parseErr := parseDeadlineInput(r.FormValue("deadline"))
		if title == "" || len([]rune(title)) > 80 || parseErr != nil {
			page.Error = "请填写活动名称和有效的北京时间截止日期"
		} else {
			result, err := a.db.ExecContext(r.Context(), "INSERT INTO activities (title,deadline,created_at) VALUES (?,?,?)", title, deadline.Format(time.RFC3339), a.now().In(session.Shanghai).Format(time.RFC3339))
			if err != nil {
				a.internal(w, r, err)
				return
			}
			id, _ := result.LastInsertId()
			a.audit(r, "individual", id, "新建活动", 0)
			http.Redirect(w, r, fmt.Sprintf("/admin?activity=%d&notice=%s", id, url.QueryEscape("新活动已创建，现在可以导入学生名单")), 303)
			return
		}
	}
	code := 200
	if page.Error != "" {
		code = 400
	}
	a.render(w, r, "activities", page, code)
}
func (a *App) updateActivity(w http.ResponseWriter, r *http.Request) {
	if access.From(r.Context()) != nil {
		a.fail(w, r, 403, "仅总管理员可设置活动")
		return
	}
	if !a.parseForm(w, r) {
		return
	}
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		a.fail(w, r, 404, "活动不存在")
		return
	}
	if _, err := individual.GetActivity(r.Context(), a.db, id); err != nil {
		a.fail(w, r, 404, "活动不存在")
		return
	}
	switch r.FormValue("action") {
	case "archive":
		_, err = a.db.ExecContext(r.Context(), "UPDATE activities SET archived=1 WHERE id=?", id)
	case "restore":
		_, err = a.db.ExecContext(r.Context(), "UPDATE activities SET archived=0 WHERE id=?", id)
	case "save":
		title := strings.TrimSpace(r.FormValue("title"))
		deadline, parseErr := parseDeadlineInput(r.FormValue("deadline"))
		if title == "" || len([]rune(title)) > 80 || parseErr != nil {
			a.fail(w, r, 400, "请填写活动名称和有效的北京时间截止日期")
			return
		}
		_, err = a.db.ExecContext(r.Context(), "UPDATE activities SET title=?,deadline=? WHERE id=?", title, deadline.Format(time.RFC3339), id)
	default:
		a.fail(w, r, 400, "无法识别此操作")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	a.audit(r, "individual", id, "更新活动设置", 0)
	http.Redirect(w, r, "/admin/activities?notice="+url.QueryEscape("活动设置已保存，旧二维码可继续访问"), 303)
}
func (a *App) cards(w http.ResponseWriter, r *http.Request) {
	page, ok := a.selectedPage(w, r)
	if !ok {
		return
	}
	if !page.CanManage {
		a.fail(w, r, 403, "仅负责人可打印二维码")
		return
	}
	students, err := individual.ListStudents(r.Context(), a.db, page.Activity.ID)
	page.Students = students
	if err != nil {
		a.internal(w, r, err)
		return
	}
	page.Labels = r.URL.Query().Get("layout") == "labels"
	page.Title = "专属二维码贺卡"
	a.render(w, r, "cards", page, 200)
}
func (a *App) qr(w http.ResponseWriter, r *http.Request) {
	child, err := individual.GetStudent(r.Context(), a.db, r.PathValue("token"))
	if err != nil {
		a.fail(w, r, 404, "学生空间不存在")
		return
	}
	if !access.CanManage(r.Context(), "individual", child.ActivityID) {
		a.fail(w, r, 403, "无权获取该二维码")
		return
	}
	png, err := qrcode.Encode(a.cfg.PublicBaseURL+"/s/"+url.PathEscape(child.Token), qrcode.Medium, 360)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(png)
}

// Older minute-only forms mean the end of the selected minute.
func parseDeadlineInput(value string) (time.Time, error) {
	if len(value) == 16 {
		t, err := time.ParseInLocation("2006-01-02T15:04", value, session.Shanghai)
		return t.Add(59 * time.Second), err
	}
	return time.ParseInLocation("2006-01-02T15:04:05", value, session.Shanghai)
}
