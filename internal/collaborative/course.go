package collaborative

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"sweet-camp/internal/identity"
	"sweet-camp/internal/roster"
	"sweet-camp/internal/session"
)

// A course template controls the initial structure, never the page design.
type Course struct {
	Groups, Stations     int
	Map, Historical      bool
	GroupsOnly, NoFinale bool
}

func (c Course) Normalized() Course {
	if c.Historical {
		c.Groups, c.Stations = len(DefaultStations)-1, len(DefaultStations)
	} else if c.GroupsOnly {
		// Each group owns a separate showcase, not a separate assignment.
		c.Stations = c.Groups + session.Flag(!c.NoFinale)
		c.Map = false
	}
	return c
}

func (c Course) Validate() error {
	if c.Groups < 1 || c.Groups > roster.MaxGroups {
		return errors.New("小组数须为 1 至 30")
	}
	if c.Stations < c.Groups+session.Flag(!c.NoFinale) || c.Stations > MaxStations {
		return errors.New("每组需要一个站点，设全营成果时还需另留一站，总数不超过 50")
	}
	return nil
}

func NewCampaign(options ...Course) Campaign {
	settings := Course{Groups: 9, Stations: 10}
	if len(options) != 0 {
		settings = options[0].Normalized()
	}
	if !settings.Historical {
		return Campaign{
			GroupCount: settings.Groups, StationCount: settings.Stations, MapEnabled: settings.Map,
			GroupsOnly: settings.GroupsOnly, NoFinale: settings.NoFinale,
		}
	}
	cfg := Campaign{
		Historical:   true,
		MapEnabled:   settings.Map,
		NoFinale:     settings.NoFinale,
		GroupCount:   settings.Groups,
		StationCount: settings.Stations,
		Title:        MarchTitle,
		Subtitle:     "十站红色足迹 · 九组科创共创",
		Intro:        "沿着何家冲到永坪的十个历史节点，9个学习小组用照片、视频、制作记录和故事感想，把课内探究与课后回看留存在同一张长征路线图上。",
		AboutBG:      "“" + MarchTitle + "”以红二十五军等红色长征足迹为主线，结合四年级学生认知特点，用 10 个代表性节点串联起历史故事与线下科创挑战。",
		AboutSchool:  "本网站承接校本综合实践与跨学科课程记录：课堂上以小组协作、手工制作、游戏闯关和情景演绎为主，网站负责过程留存、教师精选发布与课后回看。",
		AboutMethod:  "全营设置 10 个活动节点与 9 个学生小组（前 9 站每站对应 1 组，第 10 站永坪为全营共同终点）。每位同学拥有独立个人二维码，先由本人或老师上传素材，再经老师整理并发布到公开路线。",
		AboutSources: "各站历史时间、地点和背景故事均由项目组审核后在后台维护，并保留可点击资料来源链接；路线连线仅作课程路线示意，不作为精确行军轨迹。",
		AboutGuide:   "学生与家长扫描个人码即可查看小组与站点、上传作品或回看下载（开放期结束后自动转为只读）；教师可通过“老师管理”登录后台完成名单导入、代传、草稿编辑、发布与投屏。",
	}
	if cfg.NoFinale {
		cfg.AboutMethod = "前 9 站各由一个小组完成任务，永坪为教学站。学生扫描个人二维码上传素材，老师整理后按组发布成果。"
	}
	return cfg
}

// Place new stations on a serpentine grid within the editable map bounds.
func neutralStation(no, total int) collaborativeStationSeed {
	cols := 2
	for cols*cols < total*2 && cols < total {
		cols++
	}
	rows := (total + cols - 1) / cols
	row, col := (no-1)/cols, (no-1)%cols
	if row%2 == 1 {
		col = cols - 1 - col
	}
	st := collaborativeStationSeed{
		StationNo: no, HistoryOrder: no, Name: fmt.Sprintf("任务 %d", no),
		MapX: 100 + 800*col/(cols-1), MapY: 310,
	}
	if rows > 1 {
		st.MapY = 80 + 460*row/(rows-1)
	}
	return st
}

func SeedCampaignTx(tx *sql.Tx, cfg Campaign) (int64, error) {
	settings := Course{Groups: cfg.GroupCount, Stations: cfg.StationCount, NoFinale: cfg.NoFinale}
	if err := settings.Validate(); err != nil {
		return 0, err
	}
	nowStr := time.Now().In(session.Shanghai).Format(time.RFC3339)
	if cfg.ShareToken == "" {
		cfg.ShareToken = identity.Token()[:24]
	}
	if cfg.Slug == "" {
		cfg.Slug = "collaborative-" + identity.Token()[:8]
	}
	if cfg.MaxImageMB <= 0 {
		cfg.MaxImageMB = 10
	}
	if cfg.MaxVideoMB <= 0 {
		cfg.MaxVideoMB = 50
	}
	if cfg.MaxTextChars <= 0 {
		cfg.MaxTextChars = 3000
	}
	if cfg.MaxSubmitImages <= 0 {
		cfg.MaxSubmitImages = 6
	}
	if cfg.MaxSubmitVideos <= 0 {
		cfg.MaxSubmitVideos = 2
	}
	if cfg.MaxSubmitMB <= 0 {
		cfg.MaxSubmitMB = 200
	}
	if cfg.MaxPublishImages <= 0 {
		cfg.MaxPublishImages = 6
	}
	if cfg.MaxPublishVideos <= 0 {
		cfg.MaxPublishVideos = 2
	}
	if cfg.IsDefault {
		if _, err := tx.Exec("UPDATE collaborative_sessions SET is_default=0"); err != nil {
			return 0, err
		}
	}
	res, err := tx.Exec(`INSERT INTO collaborative_sessions (
		slug,share_token,title,subtitle,intro,activity_date,deadline,archived,is_default,map_enabled,historical,groups_only,
		about_bg,about_school,about_method,about_sources,about_guide,
		max_image_mb,max_video_mb,max_text_chars,max_submit_images,max_submit_videos,max_submit_mb,max_publish_images,max_publish_videos,created_at
	) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		cfg.Slug, cfg.ShareToken, cfg.Title, cfg.Subtitle, cfg.Intro, cfg.ActivityDate, cfg.Deadline, session.Flag(cfg.Archived), session.Flag(cfg.IsDefault),
		session.Flag(cfg.MapEnabled), session.Flag(cfg.Historical), session.Flag(cfg.GroupsOnly),
		cfg.AboutBG, cfg.AboutSchool, cfg.AboutMethod, cfg.AboutSources, cfg.AboutGuide,
		cfg.MaxImageMB, cfg.MaxVideoMB, cfg.MaxTextChars, cfg.MaxSubmitImages, cfg.MaxSubmitVideos, cfg.MaxSubmitMB, cfg.MaxPublishImages, cfg.MaxPublishVideos, nowStr)
	if err != nil {
		return 0, err
	}
	campaignID, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if cfg.ID != 0 {
		err = copyCollaborativeSessionRoute(tx, cfg.ID, campaignID)
	} else {
		err = seedCollaborativeRoute(tx, campaignID, cfg)
	}
	if err != nil {
		return 0, err
	}
	// Teaching-only stops have course content but no upload or publishing target.
	_, err = tx.Exec(`INSERT INTO session_showcases (campaign_id,scope,group_id,station_id,updated_at)
		SELECT st.campaign_id,CASE WHEN st.is_finale THEN 'camp' ELSE 'group' END,g.id,st.id,?
		FROM session_stations st LEFT JOIN session_groups g ON g.campaign_id=st.campaign_id AND g.station_id=st.id
		WHERE st.campaign_id=? AND (st.is_finale OR g.id IS NOT NULL) ORDER BY st.station_no`, nowStr, campaignID)
	return campaignID, err
}

func seedCollaborativeRoute(tx *sql.Tx, campaignID int64, cfg Campaign) error {
	for no := 1; no <= cfg.StationCount; no++ {
		var st collaborativeStationSeed
		switch {
		case cfg.GroupsOnly:
			st = collaborativeStationSeed{StationNo: no, HistoryOrder: no, Name: fmt.Sprintf("第%d组", no)}
			if no > cfg.GroupCount {
				st.IsFinale, st.Name = true, "全营成果"
			}
		case cfg.Historical:
			st = DefaultStations[no-1]
			if cfg.NoFinale && st.IsFinale {
				st.IsFinale, st.TaskSummary = false, ""
			}
		default:
			st = neutralStation(no, cfg.StationCount)
			if !cfg.NoFinale && no == cfg.StationCount {
				st.IsFinale, st.Name = true, "汇报交流"
			}
		}
		_, err := tx.Exec(`INSERT INTO session_stations (campaign_id,station_no,history_order,name,hist_time,location,map_x,map_y,story,source_label,source_url,task_summary,is_finale)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			campaignID, st.StationNo, st.HistoryOrder, st.Name, st.HistTime, st.Location, st.MapX, st.MapY, st.Story, st.SourceLabel, st.SourceURL, st.TaskSummary, session.Flag(st.IsFinale))
		if err != nil {
			return err
		}
	}
	_, err := tx.Exec(`INSERT INTO session_groups (campaign_id,group_no,name,station_id)
		SELECT campaign_id,history_order,'第'||history_order||'组',id FROM session_stations
		WHERE campaign_id=? AND history_order<=? ORDER BY history_order`, campaignID, cfg.GroupCount)
	return err
}

func copyCollaborativeSessionRoute(tx *sql.Tx, source, target int64) error {
	const fields = `station_no,history_order,name,hist_time,location,map_x,map_y,story,source_label,source_url,task_summary,is_finale`
	if _, err := tx.Exec(`INSERT INTO session_stations(campaign_id,`+fields+`)
		SELECT ?,`+fields+` FROM session_stations WHERE campaign_id=? ORDER BY station_no`, target, source); err != nil {
		return err
	}
	_, err := tx.Exec(`INSERT INTO session_groups(campaign_id,group_no,name,station_id)
		SELECT dst.campaign_id,g.group_no,g.name,dst.id FROM session_groups g
		JOIN session_stations src ON src.campaign_id=g.campaign_id AND src.id=g.station_id
		JOIN session_stations dst ON dst.campaign_id=? AND dst.station_no=src.station_no
		WHERE g.campaign_id=? ORDER BY g.group_no`, target, source)
	return err
}
