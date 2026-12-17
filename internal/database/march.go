package database

import (
	"database/sql"
	"fmt"
	"strings"

	"sweet-camp/internal/collaborative"
)

// Keys 6 and 5 identify the places, not the groups. Keep the station, group,
// student and showcase rows in place, including all printed links.
func migrateMarchCourse(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT ps.project_id,ps.session_no,c.id,j.id,l.id,g5.id,g6.id,
		(SELECT count(*) FROM group_assets a LEFT JOIN session_students s ON a.student_id=s.id
		 WHERE a.campaign_id=c.id AND (a.station_id IN (j.id,l.id) OR a.group_id IN (g5.id,g6.id) OR s.group_id IN (g5.id,g6.id))),
		(SELECT count(*) FROM session_showcases sh WHERE sh.campaign_id=c.id AND sh.station_id IN (j.id,l.id)
		 AND (sh.draft_title<>'' OR sh.draft_summary<>'' OR sh.draft_process<>'' OR sh.draft_reflection<>''
		 OR sh.draft_cover_asset_id<>0 OR sh.draft_items_json NOT IN ('[]','null'))),
		(SELECT count(*) FROM session_publish_versions WHERE showcase_id IN (sj.id,sl.id))
		FROM collaborative_sessions c
		JOIN project_sessions ps ON ps.kind='collaborative' AND ps.activity_id=c.id
		JOIN session_stations j ON j.campaign_id=c.id AND j.station_no=6
		JOIN session_stations l ON l.campaign_id=c.id AND l.station_no=5
		JOIN session_groups g5 ON g5.campaign_id=c.id AND g5.group_no=5
		JOIN session_groups g6 ON g6.campaign_id=c.id AND g6.group_no=6
		JOIN session_showcases sj ON sj.campaign_id=c.id AND sj.station_id=j.id
		JOIN session_showcases sl ON sl.campaign_id=c.id AND sl.station_id=l.id
		WHERE c.historical=1 AND (g5.station_id<>j.id OR g6.station_id<>l.id OR sj.group_id IS NOT g5.id OR sl.group_id IS NOT g6.id)
		ORDER BY ps.project_id,ps.session_no`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type assignment struct{ campaign, jingning, liupan, group5, group6 int64 }
	var changes []assignment
	var conflicts []string
	for rows.Next() {
		var a assignment
		var project, period, assets, drafts, versions int
		if err := rows.Scan(&project, &period, &a.campaign, &a.jingning, &a.liupan, &a.group5, &a.group6, &assets, &drafts, &versions); err != nil {
			return err
		}
		if assets+drafts+versions > 0 {
			conflicts = append(conflicts, fmt.Sprintf("项目%d第%d期（活动%d）：素材%d件、草稿%d份、发布版本%d个", project, period, a.campaign, assets, drafts, versions))
		}
		changes = append(changes, a)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(conflicts) != 0 {
		return fmt.Errorf("第5、6组归属待确认，已停止迁移（含已移除素材和已撤回版本）：%s", strings.Join(conflicts, "；"))
	}
	for _, a := range changes {
		if _, err := tx.Exec(`UPDATE session_groups SET station_id=CASE id WHEN ?1 THEN ?3 ELSE ?4 END
			WHERE campaign_id=?5 AND id IN (?1,?2)`, a.group5, a.group6, a.jingning, a.liupan, a.campaign); err != nil {
			return err
		}
		// Invalidate editors opened against the previous assignment.
		if _, err := tx.Exec(`UPDATE session_showcases SET group_id=CASE station_id WHEN ?1 THEN ?3 ELSE ?4 END,
			draft_version=draft_version+1 WHERE campaign_id=?5 AND station_id IN (?1,?2)`, a.jingning, a.liupan, a.group5, a.group6, a.campaign); err != nil {
			return err
		}
	}
	// A leading group label assigns the task. Other mentions can refer to
	// classmates, for example “第6组采访第5组”, and must stay intact.
	for _, task := range []struct {
		key                  int
		old, label, oldLabel string
	}{
		{6, "记录第6组在历史第5站节点的研究创作与体会。", "第5组", "第6组"},
		{5, "围绕翻越难关主题提交第5组作品、视频或感想。", "第6组", "第5组"},
	} {
		if _, err := tx.Exec(`UPDATE session_stations SET task_summary=CASE
			WHEN instr(task_summary,?1)>0 THEN replace(task_summary,?1,?2)
			ELSE ?4 || substr(task_summary,length(?5)+1) END
			WHERE station_no=?3 AND (instr(task_summary,?1)>0 OR instr(task_summary,?5)=1)
			AND campaign_id IN (SELECT id FROM collaborative_sessions WHERE historical=1)`,
			task.old, collaborative.DefaultStations[task.key-1].TaskSummary, task.key, task.label, task.oldLabel); err != nil {
			return err
		}
	}
	return migrateMarchTitle(tx)
}

// Replace only the old built-in participation instructions, never teacher edits.
func migrateStationSubmissions(tx *sql.Tx) error {
	course := collaborative.NewCampaign(collaborative.Course{Historical: true})
	withoutFinale := collaborative.NewCampaign(collaborative.Course{Historical: true, NoFinale: true})
	if _, err := tx.Exec(`UPDATE collaborative_sessions SET about_method=CASE about_method
		WHEN ?1 THEN ?2 WHEN ?3 THEN ?4 ELSE about_method END,
		about_guide=CASE about_guide WHEN ?5 THEN ?6 ELSE about_guide END
		WHERE historical=1 AND (about_method IN (?1,?3) OR about_guide=?5)`,
		"全营设置 10 个活动节点与 9 个学生小组（前 9 站每站对应 1 组，第 10 站永坪为全营共同终点）。每位同学拥有独立个人二维码，先由本人或老师上传素材，再经老师整理并发布到公开路线。", course.AboutMethod,
		"前 9 站各由一个小组完成任务，永坪为教学站。学生扫描个人二维码上传素材，老师整理后按组发布成果。", withoutFinale.AboutMethod,
		"学生与家长扫描个人码即可查看小组与站点、上传作品或回看下载（开放期结束后自动转为只读）；教师可通过“老师管理”登录后台完成名单导入、代传、草稿编辑、发布与投屏。", course.AboutGuide); err != nil {
		return err
	}
	// Completed archives may contain personal QR codes. Expire the cached ZIP,
	// leaving its source materials and all other courses untouched.
	_, err := tx.Exec(`UPDATE jobs SET updated_at=min(updated_at,unixepoch()-86400)
		WHERE kind='export' AND scope='collaborative' AND state='done'
		AND activity_id IN (SELECT id FROM collaborative_sessions WHERE historical=1);
		PRAGMA user_version=17;`)
	return err
}

// Replace the course name inside teacher-edited copy, never the surrounding
// text, the organizer's name on its own, or a student's work.
func migrateMarchTitle(tx *sql.Tx) error {
	for _, old := range []string{
		"沪皖红联 · 少年长征记", "沪皖红联· 少年长征记", "沪皖红联 ·少年长征记", "沪皖红联·少年长征记",
		"沪皖红联 少年长征记", "沪皖红联少年长征记", "少年长征记",
	} {
		for _, query := range []string{
			`UPDATE collaborative_sessions SET
			 title=CASE WHEN title=?1||' · 第'||(SELECT session_no FROM project_sessions WHERE kind='collaborative' AND activity_id=collaborative_sessions.id)||'期'
			 THEN ?2 ELSE replace(title,?1,?2) END,
			 subtitle=replace(subtitle,?1,?2),intro=replace(intro,?1,?2),about_bg=replace(about_bg,?1,?2),
			 about_school=replace(about_school,?1,?2),about_method=replace(about_method,?1,?2),
			 about_sources=replace(about_sources,?1,?2),about_guide=replace(about_guide,?1,?2)
			 WHERE historical=1 AND instr(title||subtitle||intro||about_bg||about_school||about_method||about_sources||about_guide,?1)>0`,
			`UPDATE session_stations SET story=replace(story,?1,?2),task_summary=replace(task_summary,?1,?2)
			 WHERE campaign_id IN (SELECT id FROM collaborative_sessions WHERE historical=1) AND instr(story||task_summary,?1)>0`,
			`UPDATE project_sessions SET task=replace(task,?1,?2) WHERE kind='collaborative'
			 AND activity_id IN (SELECT id FROM collaborative_sessions WHERE historical=1) AND instr(task,?1)>0`,
			`UPDATE projects SET title=replace(title,?1,?2),description=replace(description,?1,?2),task=replace(task,?1,?2)
			 WHERE kind='collaborative' AND id IN (SELECT project_id FROM course_defaults WHERE historical=1)
			 AND instr(title||description||task,?1)>0`,
		} {
			if _, err := tx.Exec(query, old, collaborative.MarchTitle); err != nil {
				return err
			}
		}
	}
	return nil
}
