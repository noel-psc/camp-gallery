package app

import (
	"crypto/sha256"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"sweet-camp/internal/access"
	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/export"
	"sweet-camp/internal/identity"
	"sweet-camp/internal/individual"
	"sweet-camp/internal/roster"
	"sweet-camp/internal/session"
	"sweet-camp/internal/submission"
	"sweet-camp/internal/textutil"
)

// Only the fields needed by the roster, shared by the initial page and refreshes.
type collaborativeRoster struct {
	Campaign     int64           `json:"campaign"`
	School       string          `json:"school"`
	Period       int             `json:"period"`
	Archived     bool            `json:"archived"`
	CanManage    bool            `json:"canManage"`
	Historical   bool            `json:"historical"`
	GroupsOnly   bool            `json:"groupsOnly"`
	Classes      []string        `json:"classes"`
	Groups       []rosterGroup   `json:"groups"`
	Students     []rosterStudent `json:"students"`
	Total        int             `json:"total"`
	Submitted    int             `json:"submitted,omitempty"`
	Filters      rosterFilters   `json:"filters"`
	QRURL        string          `json:"qrURL,omitempty"`
	PrintVersion string          `json:"printVersion,omitempty"`
}

type rosterGroup struct {
	No        int    `json:"no"`
	Name      string `json:"name"`
	Station   string `json:"station"`
	Order     int    `json:"order"`
	Total     int    `json:"total"`
	Submitted int    `json:"submitted,omitempty"`
}

type rosterStudent struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Code      string `json:"code"`
	ClassName string `json:"className"`
	Group     int    `json:"group"`
	Works     int    `json:"works,omitempty"`
	Href      string `json:"href,omitempty"`
}

type rosterFilters struct {
	Q          string `json:"q"`
	Class      string `json:"class"`
	Group      string `json:"group"`
	Submission string `json:"submission,omitempty"`
}

func (a *App) collaborativeAdminStudentTemplate(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.collaborativeAdminCampaignFromQuery(w, r)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="collaborative_roster_template.csv"`)
	fmt.Fprintf(w, "\xef\xbb\xbf班级,学号或编号,姓名,小组号(1-%d)\n四年级1班,001,张小明,1\n四年级1班,002,李小红,%d\n", camp.GroupCount, min(2, camp.GroupCount))
}

func (a *App) collaborativeAdminStudents(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.collaborativeAdminCampaignFromQuery(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	exportCSV := r.Method == http.MethodGet && q.Get("format") == "csv"
	printCheck := r.Method == http.MethodHead && q.Get("view") == "roster"
	refresh := printCheck || r.Method == http.MethodGet && q.Get("view") == "roster"
	if camp.Historical {
		// Old links may still carry a personal submission filter.
		q.Del("submission")
		if printCheck || r.Method == http.MethodPost && r.FormValue("action") == "reset_token" {
			a.fail(w, r, http.StatusForbidden, "本期不支持此操作")
			return
		}
	}
	var page collaborativePage
	var err error
	switch {
	case exportCSV:
		if !a.collaborativeAdminRequireManage(w, r, camp.ID) {
			return
		}
	case refresh:
		if printCheck && !a.collaborativeAdminRequireManage(w, r, camp.ID) {
			return
		}
		page.CanManage = access.CanManage(r.Context(), "collaborative", camp.ID)
		page.Groups, err = collaborative.ListGroups(r.Context(), a.db, camp.ID)
	default:
		title := "学生名单"
		if camp.Historical {
			title = "小组成员"
		}
		page, err = a.collaborativeAdminBasePage(r.Context(), camp, "students", title+" · "+camp.Title)
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if !refresh && !exportCSV && !camp.Archived && page.CanManage {
		if raw := q.Get("from_period"); raw != "" && r.Method == http.MethodGet {
			period, parseErr := parseID(raw)
			if parseErr != nil {
				a.fail(w, r, 400, "请选择有效的来源期次")
				return
			}
			page.RosterText, err = a.draftRoster(r.Context(), camp.ID, period)
			if errors.Is(err, sql.ErrNoRows) {
				a.fail(w, r, 404, "未找到可复用的来源期次")
				return
			}
			if err != nil {
				a.internal(w, r, err)
				return
			}
			page.Notice = fmt.Sprintf("已带入第%d期名单草稿，尚未导入。请补齐编号和本期组号，再预览确认。", period)
		}
		page.RosterSources, err = individual.ListActivities(r.Context(), a.db)
		if err != nil {
			a.internal(w, r, err)
			return
		}
		page.RosterSources = slices.DeleteFunc(page.RosterSources, func(source individual.Activity) bool {
			return !access.CanManage(r.Context(), "individual", source.ID)
		})
	}
	if r.Method == http.MethodPost && !a.collaborativeAdminRequireManage(w, r, camp.ID) {
		return
	}
	if r.Method == http.MethodPost {
		formVal := r.FormValue
		rosterText := formVal("roster_text")
		applyConflicts := formVal("apply_conflicts") == "1"
		if r.MultipartForm != nil {
			if file, _, err := r.FormFile("roster_file"); err == nil {
				data, readErr := io.ReadAll(io.LimitReader(file, 1<<20+1))
				file.Close()
				if readErr != nil || len(data) > 1<<20 {
					a.fail(w, r, 400, "请上传不超过 1 MB 的名单文件")
					return
				}
				rosterText = string(data)
			}
		}

		switch formVal("action") {
		case "prefill":
			id, err := parseID(formVal("source_activity"))
			i := slices.IndexFunc(page.RosterSources, func(s individual.Activity) bool { return s.ID == id })
			if err != nil || i < 0 {
				page.Error = "请选择有效的来源活动"
				break
			}
			page.RosterSourceID = id
			students, err := individual.ListStudents(r.Context(), a.db, id)
			if err != nil {
				a.internal(w, r, err)
				return
			}
			if len(students) == 0 {
				page.Error = "来源活动暂无学生，请选择其他期次"
				break
			}
			var draft strings.Builder
			for _, student := range students {
				if draft.Len() != 0 {
					draft.WriteByte('\n')
				}
				fmt.Fprintf(&draft, "%s\t%s\t%s\t", strings.Join(strings.Fields(student.ClassName), " "), student.StudentNumber, strings.Join(strings.Fields(student.Name), " "))
			}
			page.RosterText = draft.String()
			source := page.RosterSources[i]
			page.Notice = fmt.Sprintf("已从「%s」第%d期（#%d）带入 %d 人，尚未导入。请补齐编号和组号，再预览核对。", source.Title, source.SessionNo, id, len(students))
		case "edit":
			page.RosterText = rosterText
		case "preview":
			page.RosterText = rosterText
			prev, err := collaborative.PreviewRoster(r.Context(), a.db, camp.ID, rosterText)
			if err != nil {
				page.Error = err.Error()
			} else {
				page.Preview = &prev
			}
		case "commit":
			page.RosterText = rosterText
			added, updated, kept, err := collaborative.CommitRoster(r.Context(), a.db, camp.ID, rosterText, applyConflicts)
			if err != nil {
				page.Error = err.Error()
				if prev, pErr := collaborative.PreviewRoster(r.Context(), a.db, camp.ID, rosterText); pErr == nil {
					page.Preview = &prev
				}
			} else {
				unchanged := "保留原码"
				if camp.Historical {
					unchanged = "信息不变"
				}
				msg := fmt.Sprintf("导入完成：新增 %d 人，更新 %d 人，%s %d 人", added, updated, unchanged, kept)
				a.audit(r, "collaborative", camp.ID, "导入名单", 0)
				http.Redirect(w, r, fmt.Sprintf("/admin/collaborative/students?campaign=%d&notice=%s", camp.ID, url.QueryEscape(msg)), 303)
				return
			}
		case "add_one":
			cls := textutil.Truncate(formVal("class_name"), 80)
			code := strings.TrimSpace(formVal("student_code"))
			name := strings.Join(strings.Fields(formVal("name")), " ")
			gno, ok := roster.GroupNumber(formVal("group_no"))
			if cls == "" || !roster.ValidNumber(code) || name == "" || len([]rune(name)) > 80 || !ok || gno > camp.GroupCount {
				page.Error = fmt.Sprintf("请完整填写班级、1–32位学号或编号、姓名和小组号（1–%d）", camp.GroupCount)
			} else {
				grp, err := collaborative.GetGroupByNo(r.Context(), a.db, camp.ID, gno)
				if err != nil {
					a.internal(w, r, err)
					return
				}
				_, err = a.db.ExecContext(r.Context(), `INSERT INTO session_students (campaign_id,class_name,student_code,name,group_id,token,created_at) VALUES (?,?,?,?,?,?,?)`,
					camp.ID, cls, code, name, grp.ID, identity.Token(), a.now().In(session.Shanghai).Format("2006-01-02T15:04:05-07:00"))
				if err != nil {
					if strings.Contains(err.Error(), "UNIQUE") {
						page.Error = "该班已有相同学号或编号的学生，请勿重复新增"
					} else {
						a.internal(w, r, err)
						return
					}
				} else {
					a.audit(r, "collaborative", camp.ID, "新增学生", 0)
					msg := "已新增学生并生成个人二维码"
					if camp.Historical {
						msg = "已新增小组成员"
					}
					http.Redirect(w, r, fmt.Sprintf("/admin/collaborative/students?campaign=%d&notice=%s", camp.ID, url.QueryEscape(msg)), 303)
					return
				}
			}
			page.AddStudent = &collaborative.Student{ClassName: cls, StudentCode: code, Name: name, GroupNo: gno}
		case "update_student":
			sid, err := parseID(formVal("student_id"))
			name := strings.Join(strings.Fields(formVal("name")), " ")
			gno, ok := roster.GroupNumber(formVal("group_no"))
			if err != nil || name == "" || len([]rune(name)) > 80 || !ok || gno > camp.GroupCount {
				page.Error = fmt.Sprintf("姓名或小组号无效（本期小组号为 1–%d）", camp.GroupCount)
			} else {
				grp, err := collaborative.GetGroupByNo(r.Context(), a.db, camp.ID, gno)
				if err != nil {
					a.internal(w, r, err)
					return
				}
				// The row may have left the teacher's filter, or changed after the
				// last live event. Compare the original fields in the write itself.
				result, err := a.db.ExecContext(r.Context(), `UPDATE session_students SET name=?,group_id=?
					WHERE id=? AND campaign_id=? AND name=? AND group_id=(
						SELECT id FROM session_groups WHERE campaign_id=? AND group_no=?)`,
					name, grp.ID, sid, camp.ID, r.PostFormValue("original_name"), camp.ID, r.PostFormValue("original_group_no"))
				if err != nil {
					a.internal(w, r, err)
					return
				}
				if n, err := result.RowsAffected(); err != nil {
					a.internal(w, r, err)
					return
				} else if n == 0 {
					a.fail(w, r, http.StatusConflict, "这名学生的信息已变，本次修改未保存。请更新名单后再修改。")
					return
				}
				a.audit(r, "collaborative", camp.ID, "修改学生", sid)
				msg := "学生信息已更新，原二维码与已提交作品保留不变"
				if camp.Historical {
					msg = "小组成员信息已更新"
				}
				http.Redirect(w, r, fmt.Sprintf("/admin/collaborative/students?campaign=%d&notice=%s", camp.ID, url.QueryEscape(msg)), 303)
				return
			}
		case "reset_token":
			sid, err := parseID(formVal("student_id"))
			if err != nil {
				page.Error = "无效学生编号"
			} else if _, err := collaborative.ResetStudentToken(r.Context(), a.db, camp.ID, sid, a.now()); err != nil {
				a.internal(w, r, err)
				return
			} else {
				a.audit(r, "collaborative", camp.ID, "重置学生访问码", sid)
				http.Redirect(w, r, fmt.Sprintf("/admin/collaborative/students?campaign=%d&notice=%s", camp.ID, url.QueryEscape("旧二维码已失效，原作品已保留。请重新下载并发送这名学生的二维码。")), 303)
				return
			}
		default:
			page.Error = "无效操作"
		}
	}

	if r.Method == http.MethodPost && wantsJSON(r) {
		if page.Error != "" {
			a.fail(w, r, http.StatusBadRequest, page.Error)
			return
		}
		if page.Preview != nil {
			writeJSON(w, http.StatusOK, page.Preview)
			return
		}
	}
	if page.Preview == nil {
		list := collaborative.ListStudents
		if camp.Historical {
			list = collaborative.ListMembers
		}
		students, err := list(r.Context(), a.db, camp.ID)
		if err != nil {
			a.internal(w, r, err)
			return
		}
		if exportCSV {
			page.filterRoster(q, students)
			if camp.Historical {
				err = writeMemberRoster(w, page.Students)
			} else {
				err = writeSubmissions(w, camp.Title, nil, page.Students)
			}
			if err != nil {
				a.logger.Error("export roster", "error", err)
			}
			return
		}
		page.StatsStudents = len(students)
		view := &collaborativeRoster{
			Campaign: camp.ID, Archived: camp.Archived, CanManage: page.CanManage, Historical: camp.Historical, GroupsOnly: camp.GroupsOnly,
			Groups: make([]rosterGroup, len(page.Groups)), Classes: []string{}, Students: make([]rosterStudent, 0, len(students)),
		}
		view.School, view.Period = page.Campaign.School, page.Campaign.SessionNo
		if refresh && !printCheck {
			if err := a.db.QueryRowContext(r.Context(), `SELECT school,session_no FROM project_sessions WHERE kind='collaborative' AND activity_id=?`, camp.ID).Scan(&view.School, &view.Period); err != nil {
				a.internal(w, r, err)
				return
			}
		}
		for i, g := range page.Groups {
			view.Groups[i] = rosterGroup{No: g.GroupNo, Name: g.Name, Station: g.StationName, Order: g.HistoryOrder}
		}
		if !camp.Historical && page.CanManage && len(students) > 0 {
			view.QRURL = "/admin/collaborative/qr-zip"
		}
		page.Roster = view
		page.filterRoster(q, students)
		if view.QRURL != "" && len(view.Students) != 0 {
			h := sha256.New()
			for i := range view.Students {
				s := &view.Students[i]
				fmt.Fprintf(h, "%d:%q:%q:%q:%q\n", s.ID, s.ClassName, s.Code, s.Name, s.Href)
			}
			view.PrintVersion = fmt.Sprintf("%x", h.Sum(nil))
		}
		if printCheck {
			checkPrintVersion(w, r, view.PrintVersion)
			return
		}
		if refresh {
			writeJSON(w, http.StatusOK, view)
			return
		}
	}
	code := 200
	if page.Error != "" {
		code = 400
	}
	a.collaborativeRender(w, r, "collaborative_admin_students", page, code)
}

// The page and refresh use the same selection as CSV and QR downloads. Only
// the roster view needs class options and counts before the status filter.
func (page *collaborativePage) filterRoster(q url.Values, students []collaborative.Student) {
	filters := rosterFilters{
		Q: textutil.Truncate(q.Get("q"), 80), Class: strings.TrimSpace(q.Get("class")),
		Group: q.Get("group"), Submission: q.Get("submission"),
	}
	group, _ := strconv.Atoi(filters.Group)
	terms := strings.Fields(strings.ToLower(filters.Q))
	view := page.Roster
	classes := make(map[string]bool)
	if view == nil {
		page.Students = students[:0]
	}
	for i := range students {
		st := &students[i]
		if view != nil {
			// Keep each whole group's progress visible while looking for one student.
			g := &view.Groups[st.GroupNo-1]
			g.Total++
			if st.AssetCount > 0 {
				g.Submitted++
			}
			if !classes[st.ClassName] {
				classes[st.ClassName] = true
				view.Classes = append(view.Classes, st.ClassName)
			}
		}
		if page.StudentIDFilter != 0 && st.ID != page.StudentIDFilter || group > 0 && st.GroupNo != group {
			continue
		}
		if filters.Class != "" && filters.Class != st.ClassName || !matchesRoster(terms, st.ClassName, st.StudentCode, st.Name) {
			continue
		}
		if view != nil {
			view.Total++
			if st.AssetCount > 0 {
				view.Submitted++
			}
		}
		if !submission.Matches(filters.Submission, st.AssetCount) {
			continue
		}
		if view == nil {
			page.Students = append(page.Students, *st)
			continue
		}
		student := rosterStudent{ID: st.ID, Name: st.Name, Code: st.StudentCode, ClassName: st.ClassName, Group: st.GroupNo}
		if !view.Historical {
			student.Works = st.AssetCount
			student.Href = "/m/" + url.PathEscape(st.Token)
		}
		view.Students = append(view.Students, student)
	}
	if view != nil {
		view.Filters = filters
		slices.Sort(view.Classes)
	}
}

// Match the four import columns so a teacher can edit and re-import the list.
func writeMemberRoster(w http.ResponseWriter, members []collaborative.Student) error {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="members.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	if _, err := io.WriteString(w, "\xef\xbb\xbf班级,学号或编号,姓名,小组号\n"); err != nil {
		return err
	}
	out := csv.NewWriter(w)
	for _, s := range members {
		if err := out.Write([]string{export.Cell(s.ClassName), export.Cell(s.StudentCode), export.Cell(s.Name), strconv.Itoa(s.GroupNo)}); err != nil {
			return err
		}
	}
	out.Flush()
	return out.Error()
}
