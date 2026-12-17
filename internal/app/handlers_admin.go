package app

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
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
	ctx := r.Context()
	var selected individual.Activity
	if raw := r.URL.Query().Get("activity"); raw != "" {
		id, err := parseID(raw)
		if err != nil {
			a.fail(w, r, 400, err.Error())
			return Page{}, false
		}
		if access.Role(ctx, "individual", id) == "" {
			a.fail(w, r, 403, "无权访问该活动")
			return Page{}, false
		}
		selected, err = individual.GetActivity(ctx, a.db, id)
		if errors.Is(err, sql.ErrNoRows) {
			a.fail(w, r, 400, "所选活动不存在")
			return Page{}, false
		}
		if err != nil {
			a.internal(w, r, err)
			return Page{}, false
		}
	} else {
		// Old links without a period open the newest assigned, unarchived activity first.
		activities, err := individual.ListActivities(ctx, a.db)
		if err != nil {
			a.internal(w, r, err)
			return Page{}, false
		}
		for _, activity := range activities {
			if access.Role(ctx, "individual", activity.ID) != "" {
				selected = activity
				break
			}
		}
		if selected.ID == 0 {
			if access.From(ctx) != nil {
				a.fail(w, r, 403, "未分配个人创作活动")
			} else {
				a.fail(w, r, 400, "还没有活动")
			}
			return Page{}, false
		}
	}
	return Page{Title: "学生名单 · " + selected.Title, Activity: selected, ActiveNav: "students", CanManage: access.CanManage(ctx, "individual", selected.ID)}, true
}

func matchesRoster(terms []string, class, number, name string) bool {
	if len(terms) == 0 {
		return true
	}
	class, number, name = strings.ToLower(class), strings.ToLower(number), strings.ToLower(name)
	for _, term := range terms {
		if !strings.Contains(class, term) && !strings.Contains(number, term) && !strings.Contains(name, term) {
			return false
		}
	}
	return true
}

func (page *Page) rosterSearch(q url.Values) []string {
	page.ClassFilter = q.Get("class")
	page.Search = textutil.Truncate(q.Get("q"), 80)
	return strings.Fields(strings.ToLower(page.Search))
}

// Both queries order by class before student number. Compute period-wide live
// totals from the same snapshot as the rows, before applying the filters.
func (page *Page) matchStudent(terms []string, child *individual.Student, works int) bool {
	page.Activity.Students++
	if works > 0 {
		page.Activity.Submitted++
		page.Activity.Works += works
	}
	if len(page.Classes) == 0 || page.Classes[len(page.Classes)-1] != child.ClassName {
		page.Classes = append(page.Classes, child.ClassName)
	}
	return (page.ClassFilter == "" || child.ClassName == page.ClassFilter) && submission.Matches(page.Submission, works) &&
		matchesRoster(terms, child.ClassName, child.StudentNumber, child.Name)
}

// The list, CSV and QR downloads must select exactly the same students.
func (page *Page) filterRoster(q url.Values, students []individual.Student, singleID int64) {
	terms := page.rosterSearch(q)
	page.Submission = q.Get("submission")
	page.Students = students[:0]
	for i := range students {
		child := &students[i]
		if (singleID == 0 || child.ID == singleID) && page.matchStudent(terms, child, child.Count) {
			page.Students = append(page.Students, *child)
		}
	}
}

func (page *Page) filterWorks(q url.Values, submissions []studentWorks) {
	terms := page.rosterSearch(q)
	page.Submission = "submitted"
	page.Submissions = submissions[:0]
	for i := range submissions {
		entry := &submissions[i]
		if page.matchStudent(terms, &entry.Student, len(entry.Works)) {
			page.Submissions = append(page.Submissions, *entry)
		}
	}
}

// Bind a printout to the selected students and labels, including the private
// links, without sending another copy of the roster for a print check.
func individualPrintVersion(students []individual.Student) string {
	h := sha256.New()
	for i := range students {
		s := &students[i]
		fmt.Fprintf(h, "%d:%q:%q:%q:%q\n", s.ID, s.ClassName, s.StudentNumber, s.Name, s.Token)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func checkPrintVersion(w http.ResponseWriter, r *http.Request, version string) {
	if version == "" || r.Header.Get("X-Roster-Version") != version {
		w.WriteHeader(http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) admin(w http.ResponseWriter, r *http.Request) {
	page, ok := a.selectedPage(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	csv := r.Method == http.MethodGet && q.Get("format") == "csv"
	printCheck := r.Method == http.MethodHead && q.Get("view") == "roster"
	if (r.Method == http.MethodPost || csv || printCheck) && !page.CanManage {
		a.fail(w, r, 403, "仅负责人可管理或导出名单")
		return
	}
	if r.Method == http.MethodGet && !csv && q.Get("view") == "works" {
		submissions, err := a.individualExportData(r.Context(), page.Activity.ID)
		if err != nil {
			a.internal(w, r, err)
			return
		}
		page.ActiveNav = "works"
		page.Title = "学生作品 · " + page.Activity.Title
		page.filterWorks(q, submissions)
		a.render(w, r, "admin", page, 200)
		return
	}
	if r.Method == http.MethodPost {
		if !a.parseForm(w, r) {
			return
		}
		page.FormClass = strings.TrimSpace(r.FormValue("class_name"))
		page.FormNames = r.FormValue("names")
		action := r.FormValue("action")
		entries, err := roster.ParseIndividual(page.FormNames)
		switch {
		case page.Activity.Archived:
			page.Error = "本期已归档，请先恢复活动再导入名单"
		case err != nil:
			page.Error = err.Error()
		case page.FormClass == "" || len([]rune(page.FormClass)) > 80:
			page.Error = "请填写 1–80 个字的班级名称"
		case action == "preview":
			preview, err := individual.PreviewRoster(r.Context(), a.db, page.Activity.ID, page.FormClass, entries)
			if err != nil {
				a.internal(w, r, err)
				return
			}
			if wantsJSON(r) {
				writeJSON(w, http.StatusOK, preview)
				return
			}
			page.Preview = &preview
			a.render(w, r, "admin", page, 200)
			return
		case action == "" || action == "commit": // Older forms have no action.
			if err := individual.ImportRoster(r.Context(), a.db, page.Activity.ID, page.FormClass, entries); err != nil {
				page.Error = err.Error()
				break
			}
			a.live.rosterChanged(page.Activity.ID)
			a.audit(r, "individual", page.Activity.ID, "导入名单", 0)
			http.Redirect(w, r, fmt.Sprintf("/admin?activity=%d&notice=%s", page.Activity.ID, url.QueryEscape("名单已导入，已有学生的二维码保持不变")), 303)
			return
		case action != "edit":
			page.Error = "无效操作"
		}
		if page.Error != "" && wantsJSON(r) {
			a.fail(w, r, http.StatusBadRequest, page.Error)
			return
		}
	}
	if !csv && !printCheck {
		// Capture before reading rows so an edit during rendering will invalidate them.
		page.RosterRevision = a.live.rosterRevision(page.Activity.ID)
	}
	students, err := individual.ListStudents(r.Context(), a.db, page.Activity.ID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	page.filterRoster(q, students, 0)
	if csv {
		if err := writeSubmissions(w, page.Activity.Title, page.Students, nil); err != nil {
			a.logger.Error("export submissions", "error", err)
		}
		return
	}
	if page.CanManage && len(page.Students) != 0 {
		page.PrintVersion = individualPrintVersion(page.Students)
	}
	if printCheck {
		checkPrintVersion(w, r, page.PrintVersion)
		return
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
	page.Title = "本期设置 · " + page.Activity.Title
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
	http.Redirect(w, r, fmt.Sprintf("/admin/activities?activity=%d&notice=%s", id, url.QueryEscape("本期设置已保存，原二维码仍可使用")), 303)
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
	png, err := qrcode.Encode(strings.TrimRight(a.cfg.PublicBaseURL, "/")+"/s/"+url.PathEscape(child.Token), qrcode.Medium, 360)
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
