package app

import (
	"database/sql"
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
	"sweet-camp/internal/identity"
	"sweet-camp/internal/individual"
	"sweet-camp/internal/roster"
	"sweet-camp/internal/session"
	"sweet-camp/internal/submission"
	"sweet-camp/internal/textutil"
)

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
	page, err := a.collaborativeAdminBasePage(r.Context(), camp, "students", "/admin/collaborative/students", "名单与二维码 · "+camp.Title)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if !camp.Archived && page.CanManage {
		if raw := r.URL.Query().Get("from_period"); raw != "" && r.Method == http.MethodGet {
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
				data, readErr := io.ReadAll(io.LimitReader(file, 1<<20))
				file.Close()
				if readErr == nil && len(strings.TrimSpace(string(data))) > 0 {
					rosterText = string(data)
				}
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
				fmt.Fprintf(&draft, "%s\t%s\t%s\t", strings.Join(strings.Fields(student.ClassName), " "), student.StudentNumber, student.Name)
			}
			page.RosterText = draft.String()
			page.Notice = fmt.Sprintf("已从「%s」#%d 带入 %d 人，尚未导入。请补齐编号和组号，再预览检查冲突。", page.RosterSources[i].Title, id, len(students))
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
				msg := fmt.Sprintf("导入完成：新增 %d 人，更新 %d 人，保留原码 %d 人", added, updated, kept)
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
					http.Redirect(w, r, fmt.Sprintf("/admin/collaborative/students?campaign=%d&notice=%s", camp.ID, url.QueryEscape("已新增学生并生成个人二维码")), 303)
					return
				}
			}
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
				if _, err := a.db.ExecContext(r.Context(), "UPDATE session_students SET name=?, group_id=? WHERE id=? AND campaign_id=?", name, grp.ID, sid, camp.ID); err != nil {
					a.internal(w, r, err)
					return
				}
				a.audit(r, "collaborative", camp.ID, "修改学生", sid)
				http.Redirect(w, r, fmt.Sprintf("/admin/collaborative/students?campaign=%d&notice=%s", camp.ID, url.QueryEscape("学生信息已更新，原二维码与已提交作品保留不变")), 303)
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
				http.Redirect(w, r, fmt.Sprintf("/admin/collaborative/students?campaign=%d&notice=%s", camp.ID, url.QueryEscape("个人访问码已重置：旧二维码已立即失效，原作品保留，请点击“补打码”打印新标签")), 303)
				return
			}
		default:
			page.Error = "无效操作"
		}
	}

	students, err := collaborative.ListStudents(r.Context(), a.db, camp.ID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	page.GroupFilter, _ = strconv.Atoi(r.URL.Query().Get("group"))
	page.Search = textutil.Truncate(r.URL.Query().Get("q"), 80)
	page.Submission = r.URL.Query().Get("submission")
	page.ClassFilter = r.URL.Query().Get("class")
	classes := make(map[string]bool)
	for _, st := range students {
		if !classes[st.ClassName] {
			classes[st.ClassName] = true
			page.Classes = append(page.Classes, st.ClassName)
		}
		if !submission.Matches(page.Submission, st.AssetCount) || page.ClassFilter != "" && page.ClassFilter != st.ClassName {
			continue
		}
		if page.GroupFilter > 0 && st.GroupNo != page.GroupFilter {
			continue
		}
		if page.Search != "" && !strings.Contains(strings.ToLower(st.Name+" "+st.StudentCode+" "+st.ClassName), strings.ToLower(page.Search)) {
			continue
		}
		page.Students = append(page.Students, st)
	}
	if r.Method == http.MethodGet && r.URL.Query().Get("format") == "csv" {
		if !a.collaborativeAdminRequireManage(w, r, camp.ID) {
			return
		}
		if err := writeSubmissions(w, camp.Title, nil, page.Students); err != nil {
			a.logger.Error("export submissions", "error", err)
		}
		return
	}
	slices.Sort(page.Classes)
	code := 200
	if page.Error != "" {
		code = 400
	}
	a.collaborativeRender(w, r, "collaborative_admin_students", page, code)
}

func (a *App) collaborativeAdminQR(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.collaborativeAdminCampaignFromQuery(w, r)
	if !ok {
		return
	}
	if !a.collaborativeAdminRequireManage(w, r, camp.ID) {
		return
	}
	page, err := a.collaborativeAdminBasePage(r.Context(), camp, "students", "/admin/collaborative/qr", "打印二维码标签 · "+camp.Title)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	page.OnlyShare = r.URL.Query().Get("only_share") == "1"
	page.GroupFilter, _ = strconv.Atoi(r.URL.Query().Get("group"))
	page.ClassFilter = strings.TrimSpace(r.URL.Query().Get("class"))
	singleID, _ := strconv.ParseInt(r.URL.Query().Get("student"), 10, 64)
	page.StudentIDFilter = singleID
	if !page.OnlyShare {
		students, err := collaborative.ListStudents(r.Context(), a.db, camp.ID)
		if err != nil {
			a.internal(w, r, err)
			return
		}
		for _, st := range students {
			if singleID > 0 && st.ID != singleID {
				continue
			}
			if page.GroupFilter > 0 && st.GroupNo != page.GroupFilter {
				continue
			}
			if page.ClassFilter != "" && st.ClassName != page.ClassFilter {
				continue
			}
			page.Students = append(page.Students, st)
		}
	}
	a.collaborativeRender(w, r, "collaborative_admin_qr", page, 200)
}
