package collaborative

import (
	"context"
	"database/sql"
)

func ScanCampaign(scanner interface{ Scan(...any) error }) (Campaign, error) {
	var c Campaign
	var archived, isDefault int
	err := scanner.Scan(
		&c.ID, &c.Slug, &c.ShareToken, &c.Title, &c.Subtitle, &c.Intro, &c.ActivityDate, &c.Deadline, &archived, &isDefault,
		&c.MapEnabled, &c.Historical, &c.GroupsOnly, &c.GroupCount, &c.StationCount, &c.FinaleID, &c.FinaleNo, &c.FinaleOrder,
		&c.AboutBG, &c.AboutSchool, &c.AboutMethod, &c.AboutSources, &c.AboutGuide,
		&c.MaxImageMB, &c.MaxVideoMB, &c.MaxTextChars, &c.MaxSubmitImages, &c.MaxSubmitVideos, &c.MaxSubmitMB, &c.MaxPublishImages, &c.MaxPublishVideos, &c.CreatedAt,
	)
	c.Archived = archived != 0
	c.IsDefault = isDefault != 0
	c.NoFinale = c.FinaleID == 0
	return c, err
}

const CampaignColumns = `id,slug,share_token,title,subtitle,intro,activity_date,deadline,archived,is_default,
map_enabled,historical,groups_only,
(SELECT count(*) FROM session_groups WHERE campaign_id=collaborative_sessions.id),
(SELECT count(*) FROM session_stations WHERE campaign_id=collaborative_sessions.id),
COALESCE((SELECT id FROM session_stations WHERE campaign_id=collaborative_sessions.id AND is_finale=1),0),
COALESCE((SELECT station_no FROM session_stations WHERE campaign_id=collaborative_sessions.id AND is_finale=1),0),
COALESCE((SELECT history_order FROM session_stations WHERE campaign_id=collaborative_sessions.id AND is_finale=1),0),
about_bg,about_school,about_method,about_sources,about_guide,
max_image_mb,max_video_mb,max_text_chars,max_submit_images,max_submit_videos,max_submit_mb,max_publish_images,max_publish_videos,created_at`

func GetDefaultCampaign(ctx context.Context, db *sql.DB) (Campaign, error) {
	row := db.QueryRowContext(ctx, "SELECT "+CampaignColumns+" FROM collaborative_sessions ORDER BY is_default DESC, archived ASC, id DESC LIMIT 1")
	return ScanCampaign(row)
}

func GetCampaignByShare(ctx context.Context, db *sql.DB, share string) (Campaign, error) {
	row := db.QueryRowContext(ctx, "SELECT "+CampaignColumns+" FROM collaborative_sessions WHERE share_token=?", share)
	return ScanCampaign(row)
}

func GetCampaignByID(ctx context.Context, db *sql.DB, id int64) (Campaign, error) {
	row := db.QueryRowContext(ctx, "SELECT "+CampaignColumns+" FROM collaborative_sessions WHERE id=?", id)
	return ScanCampaign(row)
}

func ListCampaigns(ctx context.Context, db *sql.DB, campaignID int64) ([]Campaign, error) {
	rows, err := db.QueryContext(ctx, `SELECT c.id,c.title,c.archived,c.is_default,s.session_no,s.school,s.held_on
		FROM project_sessions s JOIN collaborative_sessions c ON c.id=s.activity_id
		WHERE s.kind='collaborative' AND s.project_id=(SELECT project_id FROM project_sessions WHERE kind='collaborative' AND activity_id=?)
		ORDER BY s.session_no DESC`, campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Campaign
	for rows.Next() {
		var c Campaign
		if err := rows.Scan(&c.ID, &c.Title, &c.Archived, &c.IsDefault, &c.SessionNo, &c.School, &c.HeldOn); err != nil {
			return nil, err
		}
		list = append(list, c)
	}
	return list, rows.Err()
}

func LoadProgress(ctx context.Context, db *sql.DB, c *Campaign) error {
	return db.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM session_students WHERE campaign_id=?),
		(SELECT count(DISTINCT s.id) FROM group_assets a`+AssetLocationSQL+`
			WHERE a.campaign_id=? AND a.student_id IS NOT NULL AND a.deleted_by_student=0),
		(SELECT count(*) FROM session_showcases WHERE campaign_id=? AND scope='group' AND published_version_id IS NOT NULL),
		(SELECT count(*) FROM group_assets WHERE campaign_id=? AND scope='camp' AND deleted_by_student=0)`,
		c.ID, c.ID, c.ID, c.ID).Scan(&c.StudentCount, &c.SubmittedCount, &c.GroupPublished, &c.CampAssetCount)
}

func ListStationsByHistory(ctx context.Context, db *sql.DB, campaignID int64) ([]Station, error) {
	rows, err := db.QueryContext(ctx, `SELECT id,campaign_id,station_no,history_order,name,hist_time,location,map_x,map_y,story,source_label,source_url,task_summary,is_finale
		FROM session_stations WHERE campaign_id=? ORDER BY history_order ASC, station_no ASC`, campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Station
	for rows.Next() {
		var s Station
		var finale int
		if err := rows.Scan(&s.ID, &s.CampaignID, &s.StationNo, &s.HistoryOrder, &s.Name, &s.HistTime, &s.Location, &s.MapX, &s.MapY, &s.Story, &s.SourceLabel, &s.SourceURL, &s.TaskSummary, &finale); err != nil {
			return nil, err
		}
		s.IsFinale = finale != 0
		list = append(list, s)
	}
	return list, rows.Err()
}

func GetStationByNo(ctx context.Context, db *sql.DB, campaignID int64, stationNo int) (Station, error) {
	var s Station
	var finale int
	err := db.QueryRowContext(ctx, `SELECT id,campaign_id,station_no,history_order,name,hist_time,location,map_x,map_y,story,source_label,source_url,task_summary,is_finale
		FROM session_stations WHERE campaign_id=? AND station_no=?`, campaignID, stationNo).Scan(
		&s.ID, &s.CampaignID, &s.StationNo, &s.HistoryOrder, &s.Name, &s.HistTime, &s.Location, &s.MapX, &s.MapY, &s.Story, &s.SourceLabel, &s.SourceURL, &s.TaskSummary, &finale)
	s.IsFinale = finale != 0
	return s, err
}

func ListGroups(ctx context.Context, db *sql.DB, campaignID int64) ([]Group, error) {
	rows, err := db.QueryContext(ctx, `SELECT g.id,g.campaign_id,g.group_no,g.name,g.station_id,
		st.station_no,st.name,st.history_order,
		COALESCE(sh.published_version_id,0) > 0,
		COALESCE(sh.draft_title,''),
		(SELECT count(*) FROM session_students s WHERE s.group_id=g.id AND s.campaign_id=g.campaign_id)
		FROM session_groups g
		JOIN session_stations st ON st.id=g.station_id AND st.campaign_id=g.campaign_id
		LEFT JOIN session_showcases sh ON sh.campaign_id=g.campaign_id AND sh.station_id=g.station_id
		WHERE g.campaign_id=? ORDER BY g.group_no ASC`, campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Group
	for rows.Next() {
		var g Group
		var pub int
		if err := rows.Scan(&g.ID, &g.CampaignID, &g.GroupNo, &g.Name, &g.StationID, &g.StationNo, &g.StationName, &g.HistoryOrder, &pub, &g.DraftTitle, &g.StudentCount); err != nil {
			return nil, err
		}
		g.Published = pub != 0
		list = append(list, g)
	}
	return list, rows.Err()
}

func GetGroupByNo(ctx context.Context, db *sql.DB, campaignID int64, groupNo int) (Group, error) {
	var g Group
	err := db.QueryRowContext(ctx, `SELECT g.id,g.campaign_id,g.group_no,g.name,g.station_id,st.station_no,st.name,st.history_order
		FROM session_groups g JOIN session_stations st ON st.id=g.station_id AND st.campaign_id=g.campaign_id
		WHERE g.campaign_id=? AND g.group_no=?`, campaignID, groupNo).Scan(
		&g.ID, &g.CampaignID, &g.GroupNo, &g.Name, &g.StationID, &g.StationNo, &g.StationName, &g.HistoryOrder)
	return g, err
}
