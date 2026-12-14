package database

import (
	"database/sql"
	"time"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/config"
	"sweet-camp/internal/session"
)

// Only replace an untouched historical record in the original course. The
// teacher's task, group, label position and sort order are independent fields.
func migrateCollaborativeHistory(tx *sql.Tx) error {
	old := []struct {
		no                         int
		date, place, story, source string
	}{
		{1, "1934年11月16日", "河南省罗山县何家冲", "红二十五军的两千九百多名指战员在何家冲整装出发。第二天，队伍从信阳城南越过平汉铁路，进入桐柏山区。", collaborative.MarchSource},
		{2, "1934年11月26日至27日", "河南省方城县独树镇", "红二十五军行至独树镇，遇上寒潮和雨雪。部队当夜改道，27日拂晓进入伏牛山东麓，突破了包围。", "《解放军报》血战独树镇"},
		{1, "1934年11月", "河南省罗山县何家冲", "红二十五军从鄂豫皖出发长征的起点之一，少年队伍在这里整装集结，认识信念与团结的意义。", "中国军网党史资料（待项目组核定）"},
		{2, "1934年11月", "河南省方城县独树镇", "面对严寒雨雪与险峻形势，红军将士在独树镇顽强突围，展现沉着应对困难的勇气。", "地方党史资料（待项目组核定）"},
		{3, "1934年12月", "陕西省丹凤县庾家河", "部队深入秦岭山区开展群众工作与战斗休整，在艰苦环境中坚持学习与互助。", "红色故事汇编（待项目组核定）"},
		{4, "1935年春至1936年", "甘肃省两当县", "两当地区留下重要的革命足迹，体现严谨细致的工作作风与对理想的坚守。", "甘肃党史资料（待项目组核定）"},
		{5, "1935年10月", "宁夏回族自治区隆德县六盘山", "红军翻越长征途中最后一座高山，留下“不到长城非好汉”的壮阔诗篇与豪情。", "党史文献资料（待项目组核定）"},
		{6, "1935年10月", "甘肃省静宁县", "红军主力途经静宁界石铺一带休整会师，按历史行进顺序先过静宁、再翻六盘山。", "长征路线资料（待项目组核定）"},
		{7, "1935年", "陕西省永寿县/陕甘沿线四坡村", "队伍穿行陕甘黄土高原村落，与当地群众鱼水相依、互帮互助。", "地方志资料（待项目组核定）"},
		{8, "1935年", "甘肃省华亭市安口镇", "千年古窑炉火不熄，见证红军艰苦奋斗、自力更生的手艺精神与巧思。", "地方文化资料（待项目组核定）"},
		{9, "1935年", "陕西省志丹县永宁山", "山寨险峻、红旗高扬，红军将士以坚毅的意志守护胜利的火种。", "陕北党史资料（待项目组核定）"},
		{10, "1935年9月", "陕西省延川县永坪镇", "长征胜利会师的重要节点，也是本次“沪皖红联 · 少年长征记”全营汇合的共同终点。", "会师史料（待项目组核定）"},
	}
	for _, prev := range old {
		st := collaborative.DefaultStations[prev.no-1]
		url := ""
		switch prev.source {
		case collaborative.MarchSource:
			url = collaborative.MarchURL
		case "《解放军报》血战独树镇":
			url = "http://www.81.cn/js_208592/16353834.html"
		}
		_, err := tx.Exec(`UPDATE session_stations SET hist_time=?,location=?,story=?,source_label=?,source_url=?
			WHERE campaign_id IN (SELECT id FROM collaborative_sessions WHERE slug='honglian-2026' AND archived=0)
			AND station_no=? AND name=? AND hist_time=? AND location=? AND story=? AND source_label=? AND source_url=?`,
			st.HistTime, st.Location, st.Story, st.SourceLabel, st.SourceURL,
			prev.no, st.Name, prev.date, prev.place, prev.story, prev.source, url)
		if err != nil {
			return err
		}
	}
	return nil
}

func EnsureColumn(tx *sql.Tx, table, column, definition string) error {
	rows, err := tx.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return err
	}
	defer rows.Close()
	found := false
	for rows.Next() {
		var cid, notNull, pk int
		var name, typ string
		var def sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notNull, &def, &pk); err != nil {
			return err
		}
		if name == column {
			found = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if found {
		return nil
	}
	_, err = tx.Exec("ALTER TABLE " + table + " ADD COLUMN " + column + " " + definition)
	return err
}

// All pre-v12 sessions used the historical course and its map. New sessions
// always write both flags explicitly, including when copying a disabled map.
func MigrateCourses(tx *sql.Tx) error {
	for _, column := range []string{"map_enabled", "historical"} {
		if err := EnsureColumn(tx, "collaborative_sessions", column, "INTEGER NOT NULL DEFAULT 1"); err != nil {
			return err
		}
	}
	_, err := tx.Exec(`DROP INDEX IF EXISTS hl_students_campaign_idx;
DROP INDEX IF EXISTS hl_assets_lookup_idx;
DROP INDEX IF EXISTS hl_assets_student_idx;
DROP INDEX IF EXISTS hl_assets_idempotency_idx;
DROP INDEX IF EXISTS hl_publish_items_version_idx;
CREATE INDEX IF NOT EXISTS session_students_campaign_idx ON session_students(campaign_id, group_id, class_name, student_code);
CREATE INDEX IF NOT EXISTS group_assets_lookup_idx ON group_assets(campaign_id, scope, group_id, station_id, deleted_by_student, id DESC);
CREATE INDEX IF NOT EXISTS group_assets_student_idx ON group_assets(student_id, deleted_by_student, id DESC);
CREATE UNIQUE INDEX IF NOT EXISTS group_assets_idempotency_idx ON group_assets(campaign_id, scope, COALESCE(student_id,0), COALESCE(group_id,0), request_id) WHERE request_id<>'';
CREATE INDEX IF NOT EXISTS session_publish_items_version_idx ON session_publish_items(version_id, sort_order, id);`)
	return err
}

func migrateCollaborative(tx *sql.Tx, c config.Config) error {
	schema := `CREATE TABLE IF NOT EXISTS collaborative_sessions (
	id INTEGER PRIMARY KEY,
	slug TEXT UNIQUE NOT NULL,
	share_token TEXT UNIQUE NOT NULL,
	title TEXT NOT NULL,
	subtitle TEXT NOT NULL DEFAULT '',
	intro TEXT NOT NULL DEFAULT '',
	activity_date TEXT NOT NULL DEFAULT '',
	deadline TEXT NOT NULL,
	archived INTEGER NOT NULL DEFAULT 0,
	is_default INTEGER NOT NULL DEFAULT 0,
	map_enabled INTEGER NOT NULL DEFAULT 0,
	historical INTEGER NOT NULL DEFAULT 0,
	groups_only INTEGER NOT NULL DEFAULT 0,
	about_bg TEXT NOT NULL DEFAULT '',
	about_school TEXT NOT NULL DEFAULT '',
	about_method TEXT NOT NULL DEFAULT '',
	about_sources TEXT NOT NULL DEFAULT '',
	about_guide TEXT NOT NULL DEFAULT '',
	max_image_mb INTEGER NOT NULL DEFAULT 10,
	max_video_mb INTEGER NOT NULL DEFAULT 50,
	max_text_chars INTEGER NOT NULL DEFAULT 3000,
	max_submit_images INTEGER NOT NULL DEFAULT 6,
	max_submit_videos INTEGER NOT NULL DEFAULT 2,
	max_submit_mb INTEGER NOT NULL DEFAULT 200,
	max_publish_images INTEGER NOT NULL DEFAULT 6,
	max_publish_videos INTEGER NOT NULL DEFAULT 2,
	created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS session_stations (
	id INTEGER PRIMARY KEY,
	campaign_id INTEGER NOT NULL REFERENCES collaborative_sessions(id),
	station_no INTEGER NOT NULL,
	history_order INTEGER NOT NULL,
	name TEXT NOT NULL,
	hist_time TEXT NOT NULL DEFAULT '',
	location TEXT NOT NULL DEFAULT '',
	map_x INTEGER NOT NULL,
	map_y INTEGER NOT NULL,
	story TEXT NOT NULL DEFAULT '',
	source_label TEXT NOT NULL DEFAULT '',
	source_url TEXT NOT NULL DEFAULT '',
	task_summary TEXT NOT NULL DEFAULT '',
	is_finale INTEGER NOT NULL DEFAULT 0,
	UNIQUE(campaign_id, station_no),
	UNIQUE(campaign_id, history_order)
);
CREATE TABLE IF NOT EXISTS session_groups (
	id INTEGER PRIMARY KEY,
	campaign_id INTEGER NOT NULL REFERENCES collaborative_sessions(id),
	group_no INTEGER NOT NULL,
	name TEXT NOT NULL,
	station_id INTEGER NOT NULL REFERENCES session_stations(id),
	UNIQUE(campaign_id, group_no)
);
CREATE TABLE IF NOT EXISTS session_students (
	id INTEGER PRIMARY KEY,
	campaign_id INTEGER NOT NULL REFERENCES collaborative_sessions(id),
	class_name TEXT NOT NULL,
	student_code TEXT NOT NULL,
	name TEXT NOT NULL,
	group_id INTEGER NOT NULL REFERENCES session_groups(id),
	token TEXT UNIQUE NOT NULL,
	token_reset_at TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	UNIQUE(campaign_id, class_name, student_code)
);
CREATE TABLE IF NOT EXISTS group_assets (
	id INTEGER PRIMARY KEY,
	campaign_id INTEGER NOT NULL REFERENCES collaborative_sessions(id),
	scope TEXT NOT NULL,
	student_id INTEGER REFERENCES session_students(id),
	group_id INTEGER REFERENCES session_groups(id),
	station_id INTEGER NOT NULL REFERENCES session_stations(id),
	source TEXT NOT NULL,
	kind TEXT NOT NULL,
	title TEXT NOT NULL DEFAULT '',
	body TEXT NOT NULL DEFAULT '',
	filename TEXT NOT NULL DEFAULT '',
	preview_filename TEXT NOT NULL DEFAULT '',
	original_name TEXT NOT NULL DEFAULT '',
	mime_type TEXT NOT NULL DEFAULT '',
	size_bytes INTEGER NOT NULL DEFAULT 0,
	batch_id TEXT NOT NULL DEFAULT '',
	request_id TEXT NOT NULL DEFAULT '',
	content_hash TEXT NOT NULL DEFAULT '',
	deleted_by_student INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS session_showcases (
	id INTEGER PRIMARY KEY,
	campaign_id INTEGER NOT NULL REFERENCES collaborative_sessions(id),
	scope TEXT NOT NULL,
	group_id INTEGER REFERENCES session_groups(id),
	station_id INTEGER NOT NULL REFERENCES session_stations(id),
	draft_title TEXT NOT NULL DEFAULT '',
	draft_summary TEXT NOT NULL DEFAULT '',
	draft_process TEXT NOT NULL DEFAULT '',
	draft_reflection TEXT NOT NULL DEFAULT '',
	draft_cover_asset_id INTEGER NOT NULL DEFAULT 0,
	draft_items_json TEXT NOT NULL DEFAULT '[]',
	draft_version INTEGER NOT NULL DEFAULT 1,
	published_version_id INTEGER REFERENCES session_publish_versions(id) ON DELETE SET NULL,
	updated_at TEXT NOT NULL,
	UNIQUE(campaign_id, station_id)
);
CREATE TABLE IF NOT EXISTS session_publish_versions (
	id INTEGER PRIMARY KEY,
	campaign_id INTEGER NOT NULL REFERENCES collaborative_sessions(id),
	showcase_id INTEGER NOT NULL REFERENCES session_showcases(id) ON DELETE CASCADE,
	version_no INTEGER NOT NULL,
	title TEXT NOT NULL,
	summary TEXT NOT NULL DEFAULT '',
	process_note TEXT NOT NULL DEFAULT '',
	reflection_note TEXT NOT NULL DEFAULT '',
	cover_public_id TEXT NOT NULL DEFAULT '',
	published_at TEXT NOT NULL,
	withdrawn_at TEXT NOT NULL DEFAULT '',
	UNIQUE(showcase_id, version_no)
);
CREATE TABLE IF NOT EXISTS session_publish_items (
	id INTEGER PRIMARY KEY,
	version_id INTEGER NOT NULL REFERENCES session_publish_versions(id) ON DELETE CASCADE,
	campaign_id INTEGER NOT NULL REFERENCES collaborative_sessions(id),
	source_asset_id INTEGER REFERENCES group_assets(id) ON DELETE SET NULL,
	public_id TEXT UNIQUE NOT NULL,
	role TEXT NOT NULL DEFAULT 'gallery',
	kind TEXT NOT NULL,
	title TEXT NOT NULL DEFAULT '',
	body TEXT NOT NULL DEFAULT '',
	caption TEXT NOT NULL DEFAULT '',
	filename TEXT NOT NULL DEFAULT '',
	preview_filename TEXT NOT NULL DEFAULT '',
	original_name TEXT NOT NULL DEFAULT '',
	mime_type TEXT NOT NULL DEFAULT '',
	sort_order INTEGER NOT NULL DEFAULT 0
);`
	if _, err := tx.Exec(schema); err != nil {
		return err
	}
	var count int
	if err := tx.QueryRow("SELECT count(*) FROM collaborative_sessions").Scan(&count); err != nil {
		return err
	}
	if count == 0 {
		deadline := c.DefaultDeadline
		if parsed, err := time.Parse(time.RFC3339, deadline); err != nil || parsed.Before(time.Date(2026, 12, 31, 0, 0, 0, 0, session.Shanghai)) {
			deadline = "2026-12-31T23:59:59+08:00"
		}
		cfg := collaborative.NewCampaign(collaborative.Course{Historical: true, Map: true})
		cfg.Slug, cfg.Title = "honglian-2026", "沪皖红联 · 少年长征记"
		cfg.ActivityDate, cfg.Deadline, cfg.IsDefault = "2026年12月", deadline, true
		_, err := collaborative.SeedCampaignTx(tx, cfg)
		return err
	}
	return nil
}
