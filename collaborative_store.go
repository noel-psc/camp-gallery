package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type collaborativeStationSeed struct {
	StationNo    int
	HistoryOrder int
	Name         string
	HistTime     string
	Location     string
	MapX         int
	MapY         int
	Story        string
	SourceLabel  string
	SourceURL    string
	TaskSummary  string
	IsFinale     bool
}

const (
	collaborativeMarchSource = "中国军网《红二十五军长征》"
	collaborativeMarchURL    = "http://www.81.cn/yljnt_208627/lsda_208656/16499156.html"
	collaborativeGansuSource = "中共甘肃省委党史研究室《红二十五军长征在甘肃的历程》"
	collaborativeGansuURL    = "https://www.cngsda.net/shjj/33212.jhtml"
)

var defaultCollaborativeStations = []collaborativeStationSeed{
	{1, 1, "何家冲", "1934年11月16日", "河南省罗山县何家冲", 845, 495, "红二十五军的两千九百多名指战员从何家冲出发。11月17日晚，队伍从信阳城南越过平汉铁路，随后进入桐柏山区。", "河南省委党史和地方史志研究室《红二十五军的长征》", "https://www.dswxyjy.org.cn/n1/2026/0903/c244516-40791810.html", "结合集结出发故事完成第1站创意作品与体会记录。", false},
	{2, 2, "独树镇", "1934年11月26日至27日", "河南省方城县独树镇", 755, 435, "红二十五军在独树镇外的七里岗一带遇上寒潮和雨雪，冒着风雪战斗。部队当夜改道，27日拂晓进入伏牛山东麓，突破了包围。", "《解放军报》血战独树镇", "http://www.81.cn/js_208592/16353834.html", "记录第2站合作挑战过程、作品照片与心得。", false},
	{3, 3, "庾家河", "1934年12月9日至10日", "陕西省丹凤县庾家河", 620, 425, "队伍从河南进入陕南，在庾家河宿营。第二天，省委在这里开会，决定留下来创建鄂豫陕革命根据地。过了半年多，红二十五军才继续向西出发。", collaborativeMarchSource, collaborativeMarchURL, "整理第3站主题创作、实践记录与感想。", false},
	{4, 4, "两当", "1935年8月3日", "甘肃省两当县", 425, 470, "从陕西凤县双石铺出发后，红二十五军进入甘肃，攻占两当县城。战士们帮当地群众抢收庄稼，随后向天水方向进发。", collaborativeGansuSource, collaborativeGansuURL, "展示第4站设计作品、制作过程与感悟。", false},
	{5, 6, "六盘山", "1935年8月中旬", "宁夏隆德一带的六盘山", 340, 255, "红二十五军从静宁以北转向东行，经过隆德，连夜翻越六盘山，向平凉方向前进。这次翻山比中央红军经过六盘山早。", collaborativeGansuSource, collaborativeGansuURL, "围绕翻越难关主题提交第5组作品、视频或感想。", false},
	{6, 5, "静宁", "1935年8月中旬", "甘肃省静宁县", 230, 345, "红二十五军渡过渭河，经秦安北上，来到静宁一带。队伍在单家集、兴隆镇一带短暂休整，战士们尊重当地回族群众的风俗习惯。", collaborativeGansuSource, collaborativeGansuURL, "记录第6组在历史第5站节点的研究创作与体会。", false},
	{7, 7, "四坡村", "1935年8月21日", "甘肃省泾川县四坡村一带", 490, 315, "红二十五军在泾川渡汭河时，山洪把队伍隔在两岸。四坡村一带发生战斗，军政委吴焕先在战斗中牺牲。", collaborativeGansuSource, collaborativeGansuURL, "上传第7站小组制作照片、过程记录与心得。", false},
	{8, 8, "安口窑", "1935年8月下旬", "甘肃省华亭市安口镇一带", 385, 370, "四坡村战斗后，红二十五军曾在灵台、崇信、华亭安口和陕西陇县等地回旋，打听中央红军的消息。地图上向西折返的箭头就表示这段行程。", collaborativeGansuSource, collaborativeGansuURL, "提交第8站主题作品、手工记录与感想。", false},
	{9, 9, "永宁山", "1935年9月9日", "陕西省志丹县永宁山一带", 545, 200, "红二十五军经陇东进入陕甘根据地，经过豹子川，来到保安县的永宁山。保安县就是今天的志丹县。", collaborativeGansuSource, collaborativeGansuURL, "分享第9站作品、演示视频与创作感悟。", false},
	{10, 10, "永坪", "1935年9月15日抵达", "陕西省延川县永坪镇", 660, 165, "从何家冲出发约十个月后，红二十五军抵达永坪。第二天，队伍与红二十六军、红二十七军会师，随后合编为红十五军团。", collaborativeMarchSource, collaborativeMarchURL, "汇总全营成果大地图、集体合影、共同收尾说明与新年贺卡。", true},
}

// Only replace an untouched historical record in the original course. The
// teacher's task, group, label position and sort order are independent fields.
func migrateCollaborativeHistory(tx *sql.Tx) error {
	old := []struct {
		no                         int
		date, place, story, source string
	}{
		{1, "1934年11月16日", "河南省罗山县何家冲", "红二十五军的两千九百多名指战员在何家冲整装出发。第二天，队伍从信阳城南越过平汉铁路，进入桐柏山区。", collaborativeMarchSource},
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
		st := defaultCollaborativeStations[prev.no-1]
		url := ""
		switch prev.source {
		case collaborativeMarchSource:
			url = collaborativeMarchURL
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

func ensureTableColumn(tx *sql.Tx, table, column, definition string) error {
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

func enqueuePreviewMigrationJob(ctx context.Context, tx *sql.Tx, scope string, activityID, resourceID int64) error {
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM jobs
		WHERE kind='preview' AND scope=? AND activity_id=? AND resource_id=?`, scope, activityID, resourceID).Scan(&exists); err != nil {
		return err
	}
	if exists > 0 {
		return nil
	}
	_, err := enqueueJob(ctx, tx, backgroundJob{Kind: "preview", Scope: scope, ActivityID: activityID, ResourceID: resourceID})
	return err
}

// migratePreviews adds derivative columns and queues every historical image.
// It is safe to rerun: columns are checked and jobs are deduplicated by target.
func migratePreviews(tx *sql.Tx) error {
	ctx := context.Background()
	for _, table := range []string{"works", "group_assets", "session_publish_items"} {
		if err := ensureTableColumn(tx, table, "preview_filename", "TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	}

	rows, err := tx.QueryContext(ctx, `SELECT w.id,s.activity_id,w.filename
		FROM works w JOIN students s ON s.id=w.student_id
		WHERE w.filename<>'' AND w.preview_filename=''`)
	if err != nil {
		return err
	}
	type individualPreview struct {
		id, activityID int64
		filename       string
	}
	var individual []individualPreview
	for rows.Next() {
		var p individualPreview
		if err := rows.Scan(&p.id, &p.activityID, &p.filename); err != nil {
			rows.Close()
			return err
		}
		if collaborativeExtensionKind(extension(p.filename)) == "image" {
			individual = append(individual, p)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, p := range individual {
		if err := enqueuePreviewMigrationJob(ctx, tx, "individual", p.activityID, p.id); err != nil {
			return err
		}
	}

	rows, err = tx.QueryContext(ctx, `SELECT id,campaign_id,filename,preview_filename
		FROM group_assets WHERE filename<>'' AND (preview_filename='' OR preview_filename NOT LIKE '%-small.jpg')`)
	if err != nil {
		return err
	}
	type collaborativePreview struct {
		id, campaignID    int64
		filename, preview string
	}
	var collaborative []collaborativePreview
	for rows.Next() {
		var p collaborativePreview
		if err := rows.Scan(&p.id, &p.campaignID, &p.filename, &p.preview); err != nil {
			rows.Close()
			return err
		}
		if collaborativeExtensionKind(extension(p.filename)) == "image" {
			collaborative = append(collaborative, p)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, p := range collaborative {
		if err := enqueuePreviewMigrationJob(ctx, tx, "collaborative", p.campaignID, p.id); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE session_publish_items
		SET preview_filename=(SELECT a.preview_filename FROM group_assets a WHERE a.id=session_publish_items.source_asset_id)
		WHERE source_asset_id IS NOT NULL AND preview_filename='' AND EXISTS (
			SELECT 1 FROM group_assets a WHERE a.id=session_publish_items.source_asset_id AND a.preview_filename<>''
		)`)
	return err
}

// All pre-v12 sessions used the historical course and its map. New sessions
// always write both flags explicitly, including when copying a disabled map.
func migrateCourses(tx *sql.Tx) error {
	for _, column := range []string{"map_enabled", "historical"} {
		if err := ensureTableColumn(tx, "collaborative_sessions", column, "INTEGER NOT NULL DEFAULT 1"); err != nil {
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

func migrateCollaborative(tx *sql.Tx, c Config) error {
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
		if parsed, err := time.Parse(time.RFC3339, deadline); err != nil || parsed.Before(time.Date(2026, 12, 31, 0, 0, 0, 0, shanghai)) {
			deadline = "2026-12-31T23:59:59+08:00"
		}
		cfg := newCollaborativeCourse(courseSettings{Historical: true, Map: true})
		cfg.Slug, cfg.Title = "honglian-2026", "沪皖红联 · 少年长征记"
		cfg.ActivityDate, cfg.Deadline, cfg.IsDefault = "2026年12月", deadline, true
		_, err := seedCollaborativeCampaignTx(tx, cfg)
		return err
	}
	return nil
}

func newCollaborativeCourse(options ...courseSettings) CollaborativeCampaign {
	settings := courseSettings{Groups: 9, Stations: 10}
	if len(options) != 0 {
		settings = options[0].normalized()
	}
	if !settings.Historical {
		return CollaborativeCampaign{
			GroupCount: settings.Groups, StationCount: settings.Stations, MapEnabled: settings.Map,
			GroupsOnly: settings.GroupsOnly, NoFinale: settings.NoFinale,
		}
	}
	cfg := CollaborativeCampaign{
		Historical:   true,
		MapEnabled:   settings.Map,
		NoFinale:     settings.NoFinale,
		GroupCount:   settings.Groups,
		StationCount: settings.Stations,
		Subtitle:     "十站红色足迹 · 九组科创共创",
		Intro:        "沿着何家冲到永坪的十个历史节点，9个学习小组用照片、视频、制作记录和故事感想，把课内探究与课后回看留存在同一张长征路线图上。",
		AboutBG:      "“沪皖红联 · 少年长征记”以红二十五军等红色长征足迹为主线，结合四年级学生认知特点，用 10 个代表性节点串联起历史故事与线下科创挑战。",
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

func seedCollaborativeCampaignTx(tx *sql.Tx, cfg CollaborativeCampaign) (int64, error) {
	settings := courseSettings{Groups: cfg.GroupCount, Stations: cfg.StationCount, NoFinale: cfg.NoFinale}
	if err := settings.validate(); err != nil {
		return 0, err
	}
	nowStr := time.Now().In(shanghai).Format(time.RFC3339)
	if cfg.ShareToken == "" {
		cfg.ShareToken = randomID()[:24]
	}
	if cfg.Slug == "" {
		cfg.Slug = "collaborative-" + randomID()[:8]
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
		cfg.Slug, cfg.ShareToken, cfg.Title, cfg.Subtitle, cfg.Intro, cfg.ActivityDate, cfg.Deadline, boolToInt(cfg.Archived), boolToInt(cfg.IsDefault),
		boolToInt(cfg.MapEnabled), boolToInt(cfg.Historical), boolToInt(cfg.GroupsOnly),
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

func seedCollaborativeRoute(tx *sql.Tx, campaignID int64, cfg CollaborativeCampaign) error {
	for no := 1; no <= cfg.StationCount; no++ {
		var st collaborativeStationSeed
		switch {
		case cfg.GroupsOnly:
			st = collaborativeStationSeed{StationNo: no, HistoryOrder: no, Name: fmt.Sprintf("第%d组", no)}
			if no > cfg.GroupCount {
				st.IsFinale, st.Name = true, "全营成果"
			}
		case cfg.Historical:
			st = defaultCollaborativeStations[no-1]
			if cfg.NoFinale && st.IsFinale {
				st.IsFinale, st.TaskSummary = false, ""
			}
		default:
			st = neutralStation(no, cfg.StationCount)
			if !cfg.NoFinale && no == cfg.StationCount {
				st.IsFinale, st.Name = true, "汇报交流"
			}
		}
		sres, err := tx.Exec(`INSERT INTO session_stations (campaign_id,station_no,history_order,name,hist_time,location,map_x,map_y,story,source_label,source_url,task_summary,is_finale)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			campaignID, st.StationNo, st.HistoryOrder, st.Name, st.HistTime, st.Location, st.MapX, st.MapY, st.Story, st.SourceLabel, st.SourceURL, st.TaskSummary, boolToInt(st.IsFinale))
		if err != nil {
			return err
		}
		if no <= cfg.GroupCount {
			sid, err := sres.LastInsertId()
			if err != nil {
				return err
			}
			if _, err := tx.Exec("INSERT INTO session_groups (campaign_id,group_no,name,station_id) VALUES (?,?,?,?)", campaignID, no, fmt.Sprintf("第%d组", no), sid); err != nil {
				return err
			}
		}
	}
	return nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func scanCollaborativeCampaign(scanner interface{ Scan(...any) error }) (CollaborativeCampaign, error) {
	var c CollaborativeCampaign
	var archived, isDefault int
	err := scanner.Scan(
		&c.ID, &c.Slug, &c.ShareToken, &c.Title, &c.Subtitle, &c.Intro, &c.ActivityDate, &c.Deadline, &archived, &isDefault,
		&c.MapEnabled, &c.Historical, &c.GroupsOnly, &c.GroupCount, &c.StationCount, &c.FinaleID, &c.FinaleNo,
		&c.AboutBG, &c.AboutSchool, &c.AboutMethod, &c.AboutSources, &c.AboutGuide,
		&c.MaxImageMB, &c.MaxVideoMB, &c.MaxTextChars, &c.MaxSubmitImages, &c.MaxSubmitVideos, &c.MaxSubmitMB, &c.MaxPublishImages, &c.MaxPublishVideos, &c.CreatedAt,
	)
	c.Archived = archived != 0
	c.IsDefault = isDefault != 0
	c.NoFinale = c.FinaleID == 0
	return c, err
}

const collaborativeCampaignColumns = `id,slug,share_token,title,subtitle,intro,activity_date,deadline,archived,is_default,
map_enabled,historical,groups_only,
(SELECT count(*) FROM session_groups WHERE campaign_id=collaborative_sessions.id),
(SELECT count(*) FROM session_stations WHERE campaign_id=collaborative_sessions.id),
COALESCE((SELECT id FROM session_stations WHERE campaign_id=collaborative_sessions.id AND is_finale=1),0),
COALESCE((SELECT station_no FROM session_stations WHERE campaign_id=collaborative_sessions.id AND is_finale=1),0),
about_bg,about_school,about_method,about_sources,about_guide,
max_image_mb,max_video_mb,max_text_chars,max_submit_images,max_submit_videos,max_submit_mb,max_publish_images,max_publish_videos,created_at`

func getDefaultCollaborativeCampaign(ctx context.Context, db *sql.DB) (CollaborativeCampaign, error) {
	row := db.QueryRowContext(ctx, "SELECT "+collaborativeCampaignColumns+" FROM collaborative_sessions ORDER BY is_default DESC, archived ASC, id DESC LIMIT 1")
	return scanCollaborativeCampaign(row)
}

func getCollaborativeCampaignByShare(ctx context.Context, db *sql.DB, share string) (CollaborativeCampaign, error) {
	row := db.QueryRowContext(ctx, "SELECT "+collaborativeCampaignColumns+" FROM collaborative_sessions WHERE share_token=?", share)
	return scanCollaborativeCampaign(row)
}

func getCollaborativeCampaignByID(ctx context.Context, db *sql.DB, id int64) (CollaborativeCampaign, error) {
	row := db.QueryRowContext(ctx, "SELECT "+collaborativeCampaignColumns+" FROM collaborative_sessions WHERE id=?", id)
	return scanCollaborativeCampaign(row)
}

func listCollaborativeCampaigns(ctx context.Context, db *sql.DB, campaignID int64) ([]CollaborativeCampaign, error) {
	rows, err := db.QueryContext(ctx, `SELECT c.id,c.title,c.archived,c.is_default,s.session_no
		FROM project_sessions s JOIN collaborative_sessions c ON c.id=s.activity_id
		WHERE s.kind='collaborative' AND s.project_id=(SELECT project_id FROM project_sessions WHERE kind='collaborative' AND activity_id=?)
		ORDER BY s.session_no DESC`, campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []CollaborativeCampaign
	for rows.Next() {
		var c CollaborativeCampaign
		if err := rows.Scan(&c.ID, &c.Title, &c.Archived, &c.IsDefault, &c.SessionNo); err != nil {
			return nil, err
		}
		list = append(list, c)
	}
	return list, rows.Err()
}

func loadCollaborativeProgress(ctx context.Context, db *sql.DB, c *CollaborativeCampaign) error {
	return db.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM session_students WHERE campaign_id=?),
		(SELECT count(DISTINCT s.id) FROM group_assets a`+collaborativeAssetLocationSQL+`
			WHERE a.campaign_id=? AND a.student_id IS NOT NULL AND a.deleted_by_student=0),
		(SELECT count(*) FROM session_showcases WHERE campaign_id=? AND scope='group' AND published_version_id IS NOT NULL),
		(SELECT count(*) FROM group_assets WHERE campaign_id=? AND scope='camp' AND deleted_by_student=0)`,
		c.ID, c.ID, c.ID, c.ID).Scan(&c.StudentCount, &c.SubmittedCount, &c.GroupPublished, &c.CampAssetCount)
}

func listCollaborativeStationsByHistory(ctx context.Context, db *sql.DB, campaignID int64) ([]CollaborativeStation, error) {
	rows, err := db.QueryContext(ctx, `SELECT id,campaign_id,station_no,history_order,name,hist_time,location,map_x,map_y,story,source_label,source_url,task_summary,is_finale
		FROM session_stations WHERE campaign_id=? ORDER BY history_order ASC, station_no ASC`, campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []CollaborativeStation
	for rows.Next() {
		var s CollaborativeStation
		var finale int
		if err := rows.Scan(&s.ID, &s.CampaignID, &s.StationNo, &s.HistoryOrder, &s.Name, &s.HistTime, &s.Location, &s.MapX, &s.MapY, &s.Story, &s.SourceLabel, &s.SourceURL, &s.TaskSummary, &finale); err != nil {
			return nil, err
		}
		s.IsFinale = finale != 0
		list = append(list, s)
	}
	return list, rows.Err()
}

func getCollaborativeStationByNo(ctx context.Context, db *sql.DB, campaignID int64, stationNo int) (CollaborativeStation, error) {
	var s CollaborativeStation
	var finale int
	err := db.QueryRowContext(ctx, `SELECT id,campaign_id,station_no,history_order,name,hist_time,location,map_x,map_y,story,source_label,source_url,task_summary,is_finale
		FROM session_stations WHERE campaign_id=? AND station_no=?`, campaignID, stationNo).Scan(
		&s.ID, &s.CampaignID, &s.StationNo, &s.HistoryOrder, &s.Name, &s.HistTime, &s.Location, &s.MapX, &s.MapY, &s.Story, &s.SourceLabel, &s.SourceURL, &s.TaskSummary, &finale)
	s.IsFinale = finale != 0
	return s, err
}

func listCollaborativeGroups(ctx context.Context, db *sql.DB, campaignID int64) ([]CollaborativeGroup, error) {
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
	var list []CollaborativeGroup
	for rows.Next() {
		var g CollaborativeGroup
		var pub int
		if err := rows.Scan(&g.ID, &g.CampaignID, &g.GroupNo, &g.Name, &g.StationID, &g.StationNo, &g.StationName, &g.HistoryOrder, &pub, &g.DraftTitle, &g.StudentCount); err != nil {
			return nil, err
		}
		g.Published = pub != 0
		list = append(list, g)
	}
	return list, rows.Err()
}

func getCollaborativeGroupByNo(ctx context.Context, db *sql.DB, campaignID int64, groupNo int) (CollaborativeGroup, error) {
	var g CollaborativeGroup
	err := db.QueryRowContext(ctx, `SELECT g.id,g.campaign_id,g.group_no,g.name,g.station_id,st.station_no,st.name,st.history_order
		FROM session_groups g JOIN session_stations st ON st.id=g.station_id AND st.campaign_id=g.campaign_id
		WHERE g.campaign_id=? AND g.group_no=?`, campaignID, groupNo).Scan(
		&g.ID, &g.CampaignID, &g.GroupNo, &g.Name, &g.StationID, &g.StationNo, &g.StationName, &g.HistoryOrder)
	return g, err
}

func getCollaborativeStudentByToken(ctx context.Context, db *sql.DB, token string) (CollaborativeStudent, error) {
	var s CollaborativeStudent
	err := db.QueryRowContext(ctx, `SELECT s.id,s.campaign_id,s.class_name,s.student_code,s.name,s.group_id,s.token,s.token_reset_at,s.created_at,
		g.group_no,g.name,st.station_no,st.name
		FROM session_students s
		JOIN session_groups g ON g.id=s.group_id AND g.campaign_id=s.campaign_id
		JOIN session_stations st ON st.id=g.station_id AND st.campaign_id=g.campaign_id
		WHERE s.token=?`, token).Scan(
		&s.ID, &s.CampaignID, &s.ClassName, &s.StudentCode, &s.Name, &s.GroupID, &s.Token, &s.TokenResetAt, &s.CreatedAt,
		&s.GroupNo, &s.GroupName, &s.StationNo, &s.StationName)
	return s, err
}

func getCollaborativeStudentByID(ctx context.Context, db *sql.DB, campaignID, studentID int64) (CollaborativeStudent, error) {
	var s CollaborativeStudent
	err := db.QueryRowContext(ctx, `SELECT s.id,s.campaign_id,s.class_name,s.student_code,s.name,s.group_id,s.token,s.token_reset_at,s.created_at,
		g.group_no,g.name,st.station_no,st.name
		FROM session_students s
		JOIN session_groups g ON g.id=s.group_id AND g.campaign_id=s.campaign_id
		JOIN session_stations st ON st.id=g.station_id AND st.campaign_id=g.campaign_id
		WHERE s.campaign_id=? AND s.id=?`, campaignID, studentID).Scan(
		&s.ID, &s.CampaignID, &s.ClassName, &s.StudentCode, &s.Name, &s.GroupID, &s.Token, &s.TokenResetAt, &s.CreatedAt,
		&s.GroupNo, &s.GroupName, &s.StationNo, &s.StationName)
	return s, err
}

type collaborativeReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func listCollaborativeStudents(ctx context.Context, db collaborativeReader, campaignID int64) ([]CollaborativeStudent, error) {
	rows, err := db.QueryContext(ctx, `SELECT s.id,s.campaign_id,s.class_name,s.student_code,s.name,s.group_id,s.token,s.token_reset_at,s.created_at,
		g.group_no,g.name,st.station_no,st.name,
		(SELECT count(*) FROM group_assets a WHERE a.student_id=s.id AND a.campaign_id=s.campaign_id AND a.deleted_by_student=0)
		FROM session_students s
		JOIN session_groups g ON g.id=s.group_id AND g.campaign_id=s.campaign_id
		JOIN session_stations st ON st.id=g.station_id AND st.campaign_id=g.campaign_id
		WHERE s.campaign_id=?
		ORDER BY g.group_no ASC, s.class_name ASC, s.student_code ASC, s.id ASC`, campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []CollaborativeStudent
	for rows.Next() {
		var s CollaborativeStudent
		if err := rows.Scan(&s.ID, &s.CampaignID, &s.ClassName, &s.StudentCode, &s.Name, &s.GroupID, &s.Token, &s.TokenResetAt, &s.CreatedAt,
			&s.GroupNo, &s.GroupName, &s.StationNo, &s.StationName, &s.AssetCount); err != nil {
			return nil, err
		}
		list = append(list, s)
	}
	return list, rows.Err()
}

type CollaborativeRosterRow struct {
	Line        int
	ClassName   string
	StudentCode string
	Name        string
	GroupNo     int
	Status      string // new | unchanged | update_conflict | error
	Detail      string
	ExistingID  int64
}

type CollaborativeRosterPreview struct {
	Rows          []CollaborativeRosterRow
	NewCount      int
	Unchanged     int
	ConflictCount int
	ErrorCount    int
}

func parseCollaborativeGroupNo(raw string) (int, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "第")
	s = strings.TrimSuffix(s, "组")
	s = strings.TrimSpace(s)
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > collaborativeMaxGroups {
		return 0, false
	}
	return n, true
}

func splitCollaborativeRosterFields(line string) []string {
	if strings.ContainsRune(line, '\t') {
		return strings.Split(line, "\t")
	}
	if strings.ContainsAny(line, ",，") {
		return strings.Split(strings.ReplaceAll(line, "，", ","), ",")
	}
	return strings.Fields(line)
}

func parseCollaborativeRoster(raw string, groupCount int) ([]CollaborativeRosterRow, error) {
	if !utf8.ValidString(raw) {
		return nil, errors.New("名单内容不是有效的 UTF-8 文本；如使用 Excel/WPS 导出，请另存为 UTF-8 CSV 或直接复制粘贴表格")
	}
	raw = strings.TrimPrefix(raw, "\xef\xbb\xbf")
	var rows []CollaborativeRosterRow
	for i, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := splitCollaborativeRosterFields(line)
		for idx := range parts {
			parts[idx] = strings.TrimSpace(strings.Trim(parts[idx], `"`))
		}
		// Skip header line only when it is genuinely a header (not a class name like "四年级1班").
		if i == 0 && len(parts) >= 3 {
			validGroup := false
			if len(parts) >= 4 {
				_, validGroup = parseCollaborativeGroupNo(parts[3])
			}
			if !validGroup && (strings.TrimSpace(parts[0]) == "班级" || strings.Contains(parts[1], "学号") || strings.Contains(parts[1], "编号") || strings.Contains(parts[2], "姓名")) {
				continue
			}
		}
		row := CollaborativeRosterRow{Line: i + 1}
		if len(parts) < 4 {
			row.Status = "error"
			row.Detail = "缺项：请按“班级, 学号或编号, 姓名, 小组号”四列填写"
			rows = append(rows, row)
			continue
		}
		row.ClassName = parts[0]
		row.StudentCode = parts[1]
		row.Name = strings.Join(strings.Fields(parts[2]), " ")
		groupNo, ok := parseCollaborativeGroupNo(parts[3])
		row.GroupNo = groupNo
		switch {
		case row.ClassName == "" || len([]rune(row.ClassName)) > 80:
			row.Status = "error"
			row.Detail = "班级须为 1–80 个字"
		case !numberPattern.MatchString(row.StudentCode):
			row.Status = "error"
			row.Detail = "学号或活动编号须为 1–32 位字母、数字或连字符"
		case row.Name == "" || len([]rune(row.Name)) > 80:
			row.Status = "error"
			row.Detail = "姓名须为 1–80 个字"
		case !ok || groupNo > groupCount:
			row.Status = "error"
			row.Detail = fmt.Sprintf("小组号无效：本期仅有第 1–%d 组", groupCount)
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return nil, errors.New("请填写至少一行学生名单")
	}
	if len(rows) > 300 {
		return nil, errors.New("单次最多导入 300 行学生名单")
	}
	return rows, nil
}

func previewCollaborativeRoster(ctx context.Context, db *sql.DB, campaignID int64, raw string) (CollaborativeRosterPreview, error) {
	var groupCount int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM session_groups WHERE campaign_id=?", campaignID).Scan(&groupCount); err != nil {
		return CollaborativeRosterPreview{}, err
	}
	parsed, err := parseCollaborativeRoster(raw, groupCount)
	if err != nil {
		return CollaborativeRosterPreview{}, err
	}
	existing, err := listCollaborativeStudents(ctx, db, campaignID)
	if err != nil {
		return CollaborativeRosterPreview{}, err
	}
	byKey := make(map[string]CollaborativeStudent, len(existing))
	for _, s := range existing {
		byKey[s.ClassName+"\x00"+s.StudentCode] = s
	}
	seen := map[string]int{}
	var out CollaborativeRosterPreview
	for _, row := range parsed {
		if row.Status == "error" {
			out.ErrorCount++
			out.Rows = append(out.Rows, row)
			continue
		}
		key := row.ClassName + "\x00" + row.StudentCode
		if firstLine, dup := seen[key]; dup {
			row.Status = "error"
			row.Detail = fmt.Sprintf("批内同班同号重复（与第 %d 行冲突）", firstLine)
			out.ErrorCount++
			out.Rows = append(out.Rows, row)
			continue
		}
		seen[key] = row.Line
		if old, exists := byKey[key]; exists {
			row.ExistingID = old.ID
			if old.Name == row.Name && old.GroupNo == row.GroupNo {
				row.Status = "unchanged"
				row.Detail = "保留原个人空间与二维码"
				out.Unchanged++
			} else {
				row.Status = "update_conflict"
				row.Detail = fmt.Sprintf("同号信息不同：原为“%s / 第%d组”，勾选确认后才会更新（保留二维码与作品）", old.Name, old.GroupNo)
				out.ConflictCount++
			}
		} else {
			row.Status = "new"
			row.Detail = "新增学生并生成个人二维码"
			out.NewCount++
		}
		out.Rows = append(out.Rows, row)
	}
	return out, nil
}

func commitCollaborativeRoster(ctx context.Context, db *sql.DB, campaignID int64, raw string, applyConflicts bool) (added, updated, kept int, err error) {
	preview, err := previewCollaborativeRoster(ctx, db, campaignID, raw)
	if err != nil {
		return 0, 0, 0, err
	}
	if preview.ErrorCount > 0 {
		return 0, 0, 0, fmt.Errorf("名单存在 %d 处错误，请修正后再导入", preview.ErrorCount)
	}
	if preview.ConflictCount > 0 && !applyConflicts {
		return 0, 0, 0, fmt.Errorf("检测到 %d 条同号冲突，请核对后勾选“确认更新同号差异信息”", preview.ConflictCount)
	}
	groups, err := listCollaborativeGroups(ctx, db, campaignID)
	if err != nil {
		return 0, 0, 0, err
	}
	groupIDByNo := make(map[int]int64, len(groups))
	for _, g := range groups {
		groupIDByNo[g.GroupNo] = g.ID
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, 0, err
	}
	defer tx.Rollback()
	nowStr := time.Now().In(shanghai).Format(time.RFC3339)
	for _, row := range preview.Rows {
		gid := groupIDByNo[row.GroupNo]
		if gid == 0 {
			return 0, 0, 0, fmt.Errorf("第 %d 行小组不存在", row.Line)
		}
		switch row.Status {
		case "new":
			if _, err := tx.ExecContext(ctx, `INSERT INTO session_students (campaign_id,class_name,student_code,name,group_id,token,created_at) VALUES (?,?,?,?,?,?,?)`,
				campaignID, row.ClassName, row.StudentCode, row.Name, gid, randomID(), nowStr); err != nil {
				return 0, 0, 0, err
			}
			added++
		case "unchanged":
			kept++
		case "update_conflict":
			if _, err := tx.ExecContext(ctx, `UPDATE session_students SET name=?, group_id=? WHERE id=? AND campaign_id=?`,
				row.Name, gid, row.ExistingID, campaignID); err != nil {
				return 0, 0, 0, err
			}
			updated++
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, 0, err
	}
	return added, updated, kept, nil
}

func resetCollaborativeStudentToken(ctx context.Context, db *sql.DB, campaignID, studentID int64, now time.Time) (string, error) {
	newToken := randomID()
	res, err := db.ExecContext(ctx, `UPDATE session_students SET token=?, token_reset_at=? WHERE id=? AND campaign_id=?`,
		newToken, now.In(shanghai).Format(time.RFC3339), studentID, campaignID)
	if err != nil {
		return "", err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return "", sql.ErrNoRows
	}
	return newToken, nil
}

func findCollaborativeAssetByRequestID(ctx context.Context, db *sql.DB, campaignID int64, scope string, studentID, groupID int64, requestID string) (CollaborativeAsset, error) {
	if requestID == "" {
		return CollaborativeAsset{}, sql.ErrNoRows
	}
	var a CollaborativeAsset
	var sid, gid sql.NullInt64
	var deleted int
	err := db.QueryRowContext(ctx, `SELECT id,campaign_id,scope,student_id,group_id,station_id,source,kind,title,body,filename,preview_filename,original_name,mime_type,size_bytes,batch_id,request_id,content_hash,deleted_by_student,created_at
		FROM group_assets WHERE campaign_id=? AND scope=? AND COALESCE(student_id,0)=? AND COALESCE(group_id,0)=? AND request_id=?`,
		campaignID, scope, studentID, groupID, requestID).Scan(
		&a.ID, &a.CampaignID, &a.Scope, &sid, &gid, &a.StationID, &a.Source, &a.Kind, &a.Title, &a.Body,
		&a.Filename, &a.PreviewFilename, &a.OriginalName, &a.MimeType, &a.SizeBytes, &a.BatchID, &a.RequestID, &a.ContentHash, &deleted, &a.CreatedAt)
	a.StudentID = sid.Int64
	a.GroupID = gid.Int64
	a.DeletedByStudent = deleted != 0
	return a, err
}

// Check the destination and remaining allowance inside the insertion transaction.
// A second request cannot spend the last slot while the first is committing.
func checkCollaborativeBatch(ctx context.Context, tx *sql.Tx, target collaborativeUploadTarget, a *CollaborativeAsset) error {
	rows, err := tx.QueryContext(ctx, `SELECT COALESCE(student_id,0), COALESCE(group_id,0), kind, size_bytes, batch_id, deleted_by_student
		FROM group_assets WHERE campaign_id=? AND scope=? AND (batch_id=? OR request_id=?)`,
		target.Campaign.ID, target.Scope, a.BatchID, a.RequestID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var quota collaborativeBatchQuota
	for rows.Next() {
		var studentID, groupID, size int64
		var kind, batchID string
		var deleted bool
		if err := rows.Scan(&studentID, &groupID, &kind, &size, &batchID, &deleted); err != nil {
			return err
		}
		if studentID != target.StudentID || groupID != target.GroupID {
			return errCollaborativeBatchTarget
		}
		if !deleted && batchID == a.BatchID {
			if err := quota.add(target.Campaign, kind, size); err != nil {
				return err
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return quota.add(target.Campaign, a.Kind, a.SizeBytes)
}

var errCollaborativeUploadClosed = errors.New("上传已截止或个人访问码已失效，未能保存")

func insertCollaborativeAssetForTarget(ctx context.Context, db *sql.DB, target collaborativeUploadTarget, a *CollaborativeAsset, now time.Time) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var deadline string
	var archived int
	err = tx.QueryRowContext(ctx, `SELECT deadline,archived FROM collaborative_sessions WHERE id=?`, target.Campaign.ID).Scan(&deadline, &archived)
	if err != nil {
		return err
	}
	if target.IsTeacher {
		if archived != 0 && !target.RequireBackfillConfirm {
			return errCollaborativeUploadClosed
		}
	} else {
		freshCamp := CollaborativeCampaign{Deadline: deadline, Archived: archived != 0}
		var ok int
		err = tx.QueryRowContext(ctx, `SELECT count(*) FROM session_students WHERE id=? AND token=? AND campaign_id=? AND group_id=?`,
			target.StudentID, target.StudentToken, target.Campaign.ID, target.GroupID).Scan(&ok)
		if err != nil {
			return err
		}
		if ok == 0 || !freshCamp.Editable(now) {
			return errCollaborativeUploadClosed
		}
	}
	if a.BatchID != "" {
		if err := checkCollaborativeBatch(ctx, tx, target, a); err != nil {
			return err
		}
	}
	var id int64
	if err := tx.QueryRowContext(ctx, `UPDATE group_asset_sequence SET last_id=last_id+1 WHERE singleton=1 RETURNING last_id`).Scan(&id); err != nil {
		return err
	}
	var sid, gid sql.NullInt64
	if a.StudentID > 0 {
		sid = sql.NullInt64{Int64: a.StudentID, Valid: true}
	}
	if a.GroupID > 0 {
		gid = sql.NullInt64{Int64: a.GroupID, Valid: true}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO group_assets (
		id,campaign_id,scope,student_id,group_id,station_id,source,kind,title,body,filename,preview_filename,original_name,mime_type,size_bytes,batch_id,request_id,content_hash,created_at
	) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, a.CampaignID, a.Scope, sid, gid, a.StationID, a.Source, a.Kind, a.Title, a.Body,
		a.Filename, a.PreviewFilename, a.OriginalName, a.MimeType, a.SizeBytes, a.BatchID, a.RequestID, a.ContentHash, a.CreatedAt)
	if err != nil {
		return err
	}
	if a.Kind == "image" && a.Filename != "" && a.PreviewFilename == "" {
		if _, err := enqueueJob(ctx, tx, backgroundJob{Kind: "preview", Scope: "collaborative", ActivityID: a.CampaignID, ResourceID: id}); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	a.ID = id
	return nil
}

type CollaborativeAssetFilter struct {
	CampaignID int64
	StudentID  int64
	GroupID    int64
	StationID  int64
	Kind       string
	Source     string
	Scope      string
	Limit      int
	Offset     int
}

const collaborativeAssetSQL = `SELECT a.id,a.campaign_id,a.scope,a.student_id,g.id,st.id,a.source,a.kind,a.title,a.body,
	a.filename,a.preview_filename,a.original_name,a.mime_type,a.size_bytes,a.batch_id,a.request_id,a.content_hash,a.deleted_by_student,a.created_at,
	COALESCE(s.name,''), COALESCE(s.class_name,''), COALESCE(s.student_code,''),
	COALESCE(g.group_no,0), COALESCE(g.name,''), st.station_no, st.name,
	EXISTS (SELECT 1 FROM session_publish_items pi JOIN session_showcases sh ON sh.published_version_id=pi.version_id
		WHERE pi.source_asset_id=a.id AND pi.campaign_id=a.campaign_id AND sh.campaign_id=a.campaign_id)
	FROM group_assets a` + collaborativeAssetLocationSQL

func listCollaborativeAssets(ctx context.Context, db collaborativeReader, f CollaborativeAssetFilter) ([]CollaborativeAsset, error) {
	where, args := f.where()
	query := collaborativeAssetSQL + where + " ORDER BY a.id DESC"
	if f.Limit > 0 {
		query += " LIMIT ? OFFSET ?"
		args = append(args, f.Limit, f.Offset)
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []CollaborativeAsset
	for rows.Next() {
		a, err := scanCollaborativeAsset(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, a)
	}
	return list, rows.Err()
}

func getCollaborativeAsset(ctx context.Context, db *sql.DB, campaignID, assetID int64) (CollaborativeAsset, error) {
	return scanCollaborativeAsset(db.QueryRowContext(ctx, collaborativeAssetSQL+`
		WHERE a.campaign_id=? AND a.id=? AND a.deleted_by_student=0`, campaignID, assetID))
}

func scanCollaborativeAsset(row interface{ Scan(...any) error }) (CollaborativeAsset, error) {
	var a CollaborativeAsset
	var sid, gid sql.NullInt64
	var deleted, pub int
	err := row.Scan(
		&a.ID, &a.CampaignID, &a.Scope, &sid, &gid, &a.StationID, &a.Source, &a.Kind, &a.Title, &a.Body,
		&a.Filename, &a.PreviewFilename, &a.OriginalName, &a.MimeType, &a.SizeBytes, &a.BatchID, &a.RequestID, &a.ContentHash, &deleted, &a.CreatedAt,
		&a.StudentName, &a.ClassName, &a.StudentCode, &a.GroupNo, &a.GroupName, &a.StationNo, &a.StationName, &pub)
	a.StudentID = sid.Int64
	a.GroupID = gid.Int64
	a.DeletedByStudent = deleted != 0
	a.IsPublished = pub != 0
	return a, err
}

func deleteCollaborativeStudentAsset(ctx context.Context, db *sql.DB, student CollaborativeStudent, assetID int64, versionFilename string) (softDeleted bool, removedFiles []string, err error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, nil, err
	}
	defer tx.Rollback()
	var filename, previewFilename, kind string
	err = tx.QueryRowContext(ctx, `SELECT a.filename,a.preview_filename,a.kind FROM group_assets a
		JOIN session_students s ON s.id=a.student_id
		WHERE a.id=? AND a.student_id=? AND a.campaign_id=? AND a.deleted_by_student=0 AND s.token=?`,
		assetID, student.ID, student.CampaignID, student.Token).Scan(&filename, &previewFilename, &kind)
	if err != nil {
		return false, nil, err
	}
	if kind != "note" && filename != versionFilename {
		return false, nil, errors.New("stale_version")
	}
	var refs int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM session_publish_items WHERE source_asset_id=?", assetID).Scan(&refs); err != nil {
		return false, nil, err
	}
	if refs > 0 {
		if _, err := tx.ExecContext(ctx, "UPDATE group_assets SET deleted_by_student=1 WHERE id=? AND student_id=?", assetID, student.ID); err != nil {
			return false, nil, err
		}
		if err := tx.Commit(); err != nil {
			return false, nil, err
		}
		return true, nil, nil
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM group_assets WHERE id=? AND student_id=?", assetID, student.ID); err != nil {
		return false, nil, err
	}
	if err := tx.Commit(); err != nil {
		return false, nil, err
	}
	if filename != "" {
		removedFiles = append(removedFiles, filename)
	}
	if previewFilename != "" {
		removedFiles = append(removedFiles, previewFilename)
	}
	return false, removedFiles, nil
}

func getCollaborativeShowcaseByStation(ctx context.Context, db collaborativeReader, campaignID, stationID int64) (CollaborativeShowcase, error) {
	var sh CollaborativeShowcase
	var gid, pubID sql.NullInt64
	var finale int
	err := db.QueryRowContext(ctx, `SELECT sh.id,sh.campaign_id,sh.scope,sh.group_id,sh.station_id,
		sh.draft_title,sh.draft_summary,sh.draft_process,sh.draft_reflection,sh.draft_cover_asset_id,sh.draft_items_json,sh.draft_version,sh.published_version_id,sh.updated_at,
		st.station_no,st.name,COALESCE(g.group_no,0),COALESCE(g.name,''),st.is_finale,c.groups_only
		FROM session_showcases sh
		JOIN collaborative_sessions c ON c.id=sh.campaign_id
		JOIN session_stations st ON st.id=sh.station_id AND st.campaign_id=sh.campaign_id
		LEFT JOIN session_groups g ON g.id=sh.group_id AND g.campaign_id=sh.campaign_id
		WHERE sh.campaign_id=? AND sh.station_id=?`, campaignID, stationID).Scan(
		&sh.ID, &sh.CampaignID, &sh.Scope, &gid, &sh.StationID,
		&sh.DraftTitle, &sh.DraftSummary, &sh.DraftProcess, &sh.DraftReflection, &sh.DraftCoverAssetID, &sh.DraftItemsJSON, &sh.DraftVersion, &pubID, &sh.UpdatedAt,
		&sh.StationNo, &sh.StationName, &sh.GroupNo, &sh.GroupName, &finale, &sh.GroupsOnly)
	sh.GroupID = gid.Int64
	sh.PublishedVersionID = pubID.Int64
	sh.IsFinale = finale != 0
	return sh, err
}

func listCollaborativeShowcases(ctx context.Context, db *sql.DB, campaignID int64) ([]CollaborativeShowcase, error) {
	rows, err := db.QueryContext(ctx, `SELECT sh.id,sh.campaign_id,sh.scope,sh.group_id,sh.station_id,
		sh.draft_title,sh.draft_summary,sh.draft_process,sh.draft_reflection,sh.draft_cover_asset_id,sh.draft_items_json,sh.draft_version,sh.published_version_id,sh.updated_at,
		st.station_no,st.name,COALESCE(g.group_no,0),COALESCE(g.name,''),st.is_finale,c.groups_only
		FROM session_showcases sh
		JOIN collaborative_sessions c ON c.id=sh.campaign_id
		JOIN session_stations st ON st.id=sh.station_id AND st.campaign_id=sh.campaign_id
		LEFT JOIN session_groups g ON g.id=sh.group_id AND g.campaign_id=sh.campaign_id
		WHERE sh.campaign_id=?
		ORDER BY st.history_order ASC, st.station_no ASC`, campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []CollaborativeShowcase
	for rows.Next() {
		var sh CollaborativeShowcase
		var gid, pubID sql.NullInt64
		var finale int
		if err := rows.Scan(&sh.ID, &sh.CampaignID, &sh.Scope, &gid, &sh.StationID,
			&sh.DraftTitle, &sh.DraftSummary, &sh.DraftProcess, &sh.DraftReflection, &sh.DraftCoverAssetID, &sh.DraftItemsJSON, &sh.DraftVersion, &pubID, &sh.UpdatedAt,
			&sh.StationNo, &sh.StationName, &sh.GroupNo, &sh.GroupName, &finale, &sh.GroupsOnly); err != nil {
			return nil, err
		}
		sh.GroupID = gid.Int64
		sh.PublishedVersionID = pubID.Int64
		sh.IsFinale = finale != 0
		list = append(list, sh)
	}
	return list, rows.Err()
}

func decodeCollaborativeDraftItems(raw string) []CollaborativeDraftItem {
	var items []CollaborativeDraftItem
	_ = json.Unmarshal([]byte(raw), &items)
	return items
}

var errCollaborativeOptimisticLock = errors.New("草稿已被其他老师更新，请刷新页面后重新确认")
var errCollaborativeAssetMissing = errors.New("所选素材已移除或不再属于本组，请刷新后核对草稿")

// A group can only use its current students' work. A camp showcase can
// intentionally collect personal work from any group in the same session.
const collaborativeDraftAssetSQL = collaborativeAssetLocationSQL + `
	JOIN session_showcases sh ON sh.id=? AND sh.campaign_id=a.campaign_id
	WHERE a.campaign_id=? AND a.deleted_by_student=0
		AND (a.student_id IS NULL OR sh.scope='camp' OR (sh.group_id=g.id AND sh.station_id=st.id))`

func collaborativePublishAsset(ctx context.Context, tx *sql.Tx, showcaseID, campaignID, assetID int64) (CollaborativeAsset, error) {
	var a CollaborativeAsset
	err := tx.QueryRowContext(ctx, `SELECT a.id,a.kind,a.title,a.body,a.filename,a.preview_filename,a.original_name,a.mime_type
		FROM group_assets a`+collaborativeDraftAssetSQL+` AND a.id=?`, showcaseID, campaignID, assetID).Scan(
		&a.ID, &a.Kind, &a.Title, &a.Body, &a.Filename, &a.PreviewFilename, &a.OriginalName, &a.MimeType)
	if errors.Is(err, sql.ErrNoRows) {
		return a, errCollaborativeAssetMissing
	}
	return a, err
}

func saveCollaborativeShowcaseDraft(ctx context.Context, db *sql.DB, showcase CollaborativeShowcase, expectedVersion int64, items []CollaborativeDraftItem, now time.Time) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := saveCollaborativeShowcaseDraftTx(ctx, tx, showcase, expectedVersion, items, now); err != nil {
		return err
	}
	return tx.Commit()
}

func saveCollaborativeShowcaseDraftTx(ctx context.Context, tx *sql.Tx, showcase CollaborativeShowcase, expectedVersion int64, items []CollaborativeDraftItem, now time.Time) error {
	seen := map[int64]bool{}
	cleaned := make([]CollaborativeDraftItem, 0, len(items))
	for _, it := range items {
		if it.AssetID <= 0 || seen[it.AssetID] {
			continue
		}
		seen[it.AssetID] = true
		cleaned = append(cleaned, CollaborativeDraftItem{
			AssetID: it.AssetID,
			Role:    validShowcaseRole(it.Role),
			Caption: truncate(it.Caption, 300),
		})
	}
	if showcase.DraftCoverAssetID > 0 && !seen[showcase.DraftCoverAssetID] {
		showcase.DraftCoverAssetID = 0
	}
	encoded, err := json.Marshal(cleaned)
	if err != nil {
		return err
	}
	itemsJSON := string(encoded)
	if len(cleaned) > 0 {
		var valid int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM json_each(?) item
			JOIN group_assets a ON a.id=json_extract(item.value,'$.asset_id')`+collaborativeDraftAssetSQL,
			itemsJSON, showcase.ID, showcase.CampaignID).Scan(&valid); err != nil {
			return err
		}
		if valid != len(cleaned) {
			return errCollaborativeAssetMissing
		}
	}
	res, err := tx.ExecContext(ctx, `UPDATE session_showcases SET
		draft_title=?, draft_summary=?, draft_process=?, draft_reflection=?, draft_cover_asset_id=?, draft_items_json=?, draft_version=draft_version+1, updated_at=?
		WHERE id=? AND campaign_id=? AND draft_version=? AND campaign_id IN (SELECT id FROM collaborative_sessions WHERE archived=0)`,
		truncate(showcase.DraftTitle, 120), showcase.DraftSummary, showcase.DraftProcess, showcase.DraftReflection,
		showcase.DraftCoverAssetID, itemsJSON, now.In(shanghai).Format(time.RFC3339),
		showcase.ID, showcase.CampaignID, expectedVersion)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return errCollaborativeOptimisticLock
	}
	return nil
}

func publishCollaborativeShowcase(ctx context.Context, db *sql.DB, camp CollaborativeCampaign, showcaseID, expectedVersion int64, now time.Time) (int64, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var title, summary, processNote, reflectionNote, itemsJSON string
	var coverAssetID, draftVer int64
	var scope string
	err = tx.QueryRowContext(ctx, `SELECT scope,draft_title,draft_summary,draft_process,draft_reflection,draft_cover_asset_id,draft_items_json,draft_version
		FROM session_showcases WHERE id=? AND campaign_id=?`, showcaseID, camp.ID).Scan(
		&scope, &title, &summary, &processNote, &reflectionNote, &coverAssetID, &itemsJSON, &draftVer)
	if err != nil {
		return 0, err
	}
	if expectedVersion > 0 && draftVer != expectedVersion {
		return 0, errCollaborativeOptimisticLock
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return 0, errors.New("发布前请先填写成果标题")
	}
	draftItems := decodeCollaborativeDraftItems(itemsJSON)
	type resolvedItem struct {
		draft CollaborativeDraftItem
		asset CollaborativeAsset
	}
	resolved := make([]resolvedItem, 0, len(draftItems))
	var imgCount, vidCount int
	for _, it := range draftItems {
		a, err := collaborativePublishAsset(ctx, tx, showcaseID, camp.ID, it.AssetID)
		if err != nil {
			return 0, err
		}
		if a.Kind == "image" {
			imgCount++
		} else if a.Kind == "video" {
			vidCount++
		}
		resolved = append(resolved, resolvedItem{it, a})
	}
	if scope == "group" {
		if imgCount > camp.MaxPublishImages || vidCount > camp.MaxPublishVideos {
			return 0, fmt.Errorf("小组公开精选最多包含 %d 张图片和 %d 段视频（当前 %d 图、%d 视频）",
				camp.MaxPublishImages, camp.MaxPublishVideos, imgCount, vidCount)
		}
	}
	hasText := strings.TrimSpace(summary) != "" || strings.TrimSpace(processNote) != "" || strings.TrimSpace(reflectionNote) != ""
	if !hasText && len(resolved) == 0 {
		return 0, errors.New("发布需要至少包含一段文字说明或一件素材")
	}
	var nextVer int
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(version_no),0)+1 FROM session_publish_versions WHERE showcase_id=?", showcaseID).Scan(&nextVer); err != nil {
		return 0, err
	}
	nowStr := now.In(shanghai).Format(time.RFC3339)
	vres, err := tx.ExecContext(ctx, `INSERT INTO session_publish_versions (campaign_id,showcase_id,version_no,title,summary,process_note,reflection_note,published_at)
		VALUES (?,?,?,?,?,?,?,?)`, camp.ID, showcaseID, nextVer, title, summary, processNote, reflectionNote, nowStr)
	if err != nil {
		return 0, err
	}
	verID, err := vres.LastInsertId()
	if err != nil {
		return 0, err
	}
	coverPublicID := ""
	for idx, item := range resolved {
		pubID := randomID()[:24]
		if item.asset.ID == coverAssetID && item.asset.Kind == "image" {
			coverPublicID = pubID
		}
		if coverPublicID == "" && item.asset.Kind == "image" {
			coverPublicID = pubID
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO session_publish_items (
			version_id,campaign_id,source_asset_id,public_id,role,kind,title,body,caption,filename,preview_filename,original_name,mime_type,sort_order
		) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			verID, camp.ID, item.asset.ID, pubID, validShowcaseRole(item.draft.Role), item.asset.Kind,
			item.asset.Title, item.asset.Body, item.draft.Caption, item.asset.Filename, item.asset.PreviewFilename, item.asset.OriginalName, item.asset.MimeType, idx); err != nil {
			return 0, err
		}
	}
	if coverPublicID != "" {
		if _, err := tx.ExecContext(ctx, "UPDATE session_publish_versions SET cover_public_id=? WHERE id=?", coverPublicID, verID); err != nil {
			return 0, err
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE session_showcases SET published_version_id=?, updated_at=? WHERE id=?", verID, nowStr, showcaseID); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return verID, nil
}

// saveAndPublishCollaborativeShowcase validates publish constraints BEFORE saving/bumping draft_version in a single atomic transaction.
func saveAndPublishCollaborativeShowcase(ctx context.Context, db *sql.DB, camp CollaborativeCampaign, showcase CollaborativeShowcase, expectedVersion int64, items []CollaborativeDraftItem, now time.Time) (int64, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	var scope string
	var curVer int64
	if err := tx.QueryRowContext(ctx, `SELECT scope,draft_version FROM session_showcases WHERE id=? AND campaign_id=?`, showcase.ID, camp.ID).Scan(&scope, &curVer); err != nil {
		return 0, err
	}
	if curVer != expectedVersion {
		return 0, errCollaborativeOptimisticLock
	}
	title := truncate(strings.TrimSpace(showcase.DraftTitle), 120)
	if title == "" {
		return 0, errors.New("发布前请先填写成果标题")
	}

	seen := map[int64]bool{}
	cleaned := make([]CollaborativeDraftItem, 0, len(items))
	type resolvedItem struct {
		draft CollaborativeDraftItem
		asset CollaborativeAsset
	}
	resolved := make([]resolvedItem, 0, len(items))
	var imgCount, vidCount int
	for _, it := range items {
		if it.AssetID <= 0 || seen[it.AssetID] {
			continue
		}
		a, err := collaborativePublishAsset(ctx, tx, showcase.ID, camp.ID, it.AssetID)
		if err != nil {
			return 0, err
		}
		seen[it.AssetID] = true
		cleanItem := CollaborativeDraftItem{
			AssetID: it.AssetID,
			Role:    validShowcaseRole(it.Role),
			Caption: truncate(it.Caption, 300),
		}
		cleaned = append(cleaned, cleanItem)
		if a.Kind == "image" {
			imgCount++
		} else if a.Kind == "video" {
			vidCount++
		}
		resolved = append(resolved, resolvedItem{cleanItem, a})
	}
	if scope == "group" {
		if imgCount > camp.MaxPublishImages || vidCount > camp.MaxPublishVideos {
			return 0, fmt.Errorf("小组公开精选最多包含 %d 张图片和 %d 段视频（当前 %d 图、%d 视频）",
				camp.MaxPublishImages, camp.MaxPublishVideos, imgCount, vidCount)
		}
	}
	hasText := strings.TrimSpace(showcase.DraftSummary) != "" || strings.TrimSpace(showcase.DraftProcess) != "" || strings.TrimSpace(showcase.DraftReflection) != ""
	if !hasText && len(resolved) == 0 {
		return 0, errors.New("发布需要至少包含一段文字说明或一件素材")
	}

	coverAssetID := showcase.DraftCoverAssetID
	if coverAssetID > 0 && !seen[coverAssetID] {
		coverAssetID = 0
	}
	encoded, err := json.Marshal(cleaned)
	if err != nil {
		return 0, err
	}
	nowStr := now.In(shanghai).Format(time.RFC3339)

	var nextVer int
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(version_no),0)+1 FROM session_publish_versions WHERE showcase_id=?", showcase.ID).Scan(&nextVer); err != nil {
		return 0, err
	}
	vres, err := tx.ExecContext(ctx, `INSERT INTO session_publish_versions (campaign_id,showcase_id,version_no,title,summary,process_note,reflection_note,published_at)
		VALUES (?,?,?,?,?,?,?,?)`, camp.ID, showcase.ID, nextVer, title, showcase.DraftSummary, showcase.DraftProcess, showcase.DraftReflection, nowStr)
	if err != nil {
		return 0, err
	}
	verID, err := vres.LastInsertId()
	if err != nil {
		return 0, err
	}
	coverPublicID := ""
	for idx, item := range resolved {
		pubID := randomID()[:24]
		if item.asset.ID == coverAssetID && item.asset.Kind == "image" {
			coverPublicID = pubID
		}
		if coverPublicID == "" && item.asset.Kind == "image" {
			coverPublicID = pubID
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO session_publish_items (
			version_id,campaign_id,source_asset_id,public_id,role,kind,title,body,caption,filename,preview_filename,original_name,mime_type,sort_order
		) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			verID, camp.ID, item.asset.ID, pubID, item.draft.Role, item.asset.Kind,
			item.asset.Title, item.asset.Body, item.draft.Caption, item.asset.Filename, item.asset.PreviewFilename, item.asset.OriginalName, item.asset.MimeType, idx); err != nil {
			return 0, err
		}
	}
	if coverPublicID != "" {
		if _, err := tx.ExecContext(ctx, "UPDATE session_publish_versions SET cover_public_id=? WHERE id=?", coverPublicID, verID); err != nil {
			return 0, err
		}
	}
	res, err := tx.ExecContext(ctx, `UPDATE session_showcases SET
		draft_title=?, draft_summary=?, draft_process=?, draft_reflection=?, draft_cover_asset_id=?, draft_items_json=?, draft_version=draft_version+1, published_version_id=?, updated_at=?
		WHERE id=? AND campaign_id=? AND draft_version=? AND campaign_id IN (SELECT id FROM collaborative_sessions WHERE archived=0)`,
		title, showcase.DraftSummary, showcase.DraftProcess, showcase.DraftReflection,
		coverAssetID, string(encoded), verID, nowStr, showcase.ID, camp.ID, expectedVersion)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, errCollaborativeOptimisticLock
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return verID, nil
}

func withdrawCollaborativeShowcase(ctx context.Context, db *sql.DB, campaignID, showcaseID, expectedPublishedID int64, now time.Time) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var pubID sql.NullInt64
	if err := tx.QueryRowContext(ctx, "SELECT published_version_id FROM session_showcases WHERE id=? AND campaign_id=?", showcaseID, campaignID).Scan(&pubID); err != nil {
		return err
	}
	nowStr := now.In(shanghai).Format(time.RFC3339)
	if !pubID.Valid || pubID.Int64 != expectedPublishedID {
		return errCollaborativeOptimisticLock
	}
	if _, err := tx.ExecContext(ctx, "UPDATE session_publish_versions SET withdrawn_at=? WHERE id=?", nowStr, pubID.Int64); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE session_showcases SET published_version_id=NULL, draft_version=draft_version+1, updated_at=? WHERE id=? AND campaign_id=?", nowStr, showcaseID, campaignID); err != nil {
		return err
	}
	return tx.Commit()
}

func loadCollaborativePublishedVersionsMap(ctx context.Context, db *sql.DB, campaignID int64, withItems bool) (map[int64]CollaborativePublishVersion, error) {
	out := map[int64]CollaborativePublishVersion{}
	rows, err := db.QueryContext(ctx, `SELECT pv.id,pv.campaign_id,pv.showcase_id,pv.version_no,pv.title,pv.summary,pv.process_note,pv.reflection_note,pv.cover_public_id,pv.published_at,pv.withdrawn_at
		FROM session_publish_versions pv
		JOIN session_showcases sh ON sh.published_version_id=pv.id
		WHERE sh.campaign_id=? AND pv.withdrawn_at=''`, campaignID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var v CollaborativePublishVersion
		if err := rows.Scan(&v.ID, &v.CampaignID, &v.ShowcaseID, &v.VersionNo, &v.Title, &v.Summary, &v.ProcessNote, &v.ReflectionNote, &v.CoverPublicID, &v.PublishedAt, &v.WithdrawnAt); err != nil {
			rows.Close()
			return nil, err
		}
		out[v.ID] = v
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	if !withItems || len(out) == 0 {
		return out, nil
	}
	itemRows, err := db.QueryContext(ctx, `SELECT pi.id,pi.version_id,pi.campaign_id,COALESCE(pi.source_asset_id,0),pi.public_id,pi.role,pi.kind,pi.title,pi.body,pi.caption,pi.filename,pi.preview_filename,pi.original_name,pi.mime_type,pi.sort_order
		FROM session_publish_items pi
		JOIN session_showcases sh ON sh.published_version_id=pi.version_id
		WHERE sh.campaign_id=? ORDER BY pi.version_id ASC, pi.sort_order ASC, pi.id ASC`, campaignID)
	if err != nil {
		return nil, err
	}
	defer itemRows.Close()
	for itemRows.Next() {
		var it CollaborativePublishItem
		if err := itemRows.Scan(&it.ID, &it.VersionID, &it.CampaignID, &it.SourceAssetID, &it.PublicID, &it.Role, &it.Kind,
			&it.Title, &it.Body, &it.Caption, &it.Filename, &it.PreviewFilename, &it.OriginalName, &it.MimeType, &it.SortOrder); err != nil {
			return nil, err
		}
		v := out[it.VersionID]
		v.Items = append(v.Items, it)
		out[it.VersionID] = v
	}
	return out, itemRows.Err()
}

func getCollaborativePublishedVersion(ctx context.Context, db *sql.DB, versionID int64) (CollaborativePublishVersion, error) {
	var v CollaborativePublishVersion
	err := db.QueryRowContext(ctx, `SELECT id,campaign_id,showcase_id,version_no,title,summary,process_note,reflection_note,cover_public_id,published_at,withdrawn_at
		FROM session_publish_versions WHERE id=?`, versionID).Scan(
		&v.ID, &v.CampaignID, &v.ShowcaseID, &v.VersionNo, &v.Title, &v.Summary, &v.ProcessNote, &v.ReflectionNote, &v.CoverPublicID, &v.PublishedAt, &v.WithdrawnAt)
	if err != nil {
		return v, err
	}
	rows, err := db.QueryContext(ctx, `SELECT id,version_id,campaign_id,COALESCE(source_asset_id,0),public_id,role,kind,title,body,caption,filename,preview_filename,original_name,mime_type,sort_order
		FROM session_publish_items WHERE version_id=? ORDER BY sort_order ASC, id ASC`, versionID)
	if err != nil {
		return v, err
	}
	defer rows.Close()
	for rows.Next() {
		var it CollaborativePublishItem
		if err := rows.Scan(&it.ID, &it.VersionID, &it.CampaignID, &it.SourceAssetID, &it.PublicID, &it.Role, &it.Kind,
			&it.Title, &it.Body, &it.Caption, &it.Filename, &it.PreviewFilename, &it.OriginalName, &it.MimeType, &it.SortOrder); err != nil {
			return v, err
		}
		v.Items = append(v.Items, it)
	}
	return v, rows.Err()
}

// getCollaborativePublishedItemByShare enforces 4-way isolation: share_token + active published_version_id + public_id + non-withdrawn.
func getCollaborativePublishedItemByShare(ctx context.Context, db *sql.DB, shareToken, publicID string) (CollaborativePublishItem, error) {
	var it CollaborativePublishItem
	err := db.QueryRowContext(ctx, `SELECT pi.id,pi.version_id,pi.campaign_id,COALESCE(pi.source_asset_id,0),pi.public_id,pi.role,pi.kind,pi.title,pi.body,pi.caption,pi.filename,pi.preview_filename,pi.original_name,pi.mime_type,pi.sort_order
		FROM session_publish_items pi
		JOIN session_publish_versions pv ON pv.id=pi.version_id
		JOIN session_showcases sh ON sh.published_version_id=pv.id
		JOIN collaborative_sessions c ON c.id=sh.campaign_id
		WHERE c.share_token=? AND pi.public_id=? AND pv.withdrawn_at=''`, shareToken, publicID).Scan(
		&it.ID, &it.VersionID, &it.CampaignID, &it.SourceAssetID, &it.PublicID, &it.Role, &it.Kind,
		&it.Title, &it.Body, &it.Caption, &it.Filename, &it.PreviewFilename, &it.OriginalName, &it.MimeType, &it.SortOrder)
	return it, err
}
