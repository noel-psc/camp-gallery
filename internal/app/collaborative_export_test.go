package app

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/identity"
)

func TestCollaborativeExportPublicationLinks(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	exec := func(query string, args ...any) int64 {
		t.Helper()
		res, err := s.app.db.Exec(query, args...)
		if err != nil {
			t.Fatal(err)
		}
		id, err := res.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	station, err := collaborative.GetStationByNo(t.Context(), s.app.db, camp.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	show, err := collaborative.GetShowcaseByStation(t.Context(), s.app.db, camp.ID, station.ID)
	if err != nil {
		t.Fatal(err)
	}
	asset := func(title string, deleted int) int64 {
		return exec(`INSERT INTO group_assets(campaign_id,station_id,scope,source,kind,title,body,deleted_by_student,created_at)
			VALUES(?,?,'group','student','note',?,'原稿正文',?,'2026-01-01')`, camp.ID, station.ID, title, deleted)
	}
	active := asset("编辑后的标题", 0)
	removed := asset("已删私稿", 1)
	asset("已删未发布", 1)
	version := exec(`INSERT INTO session_publish_versions(campaign_id,showcase_id,version_no,title,cover_public_id,published_at)
		VALUES(?,?,3,'成果','missing-photo','2026-01-02')`, camp.ID, show.ID)
	exec(`UPDATE session_showcases SET published_version_id=? WHERE id=?`, version, show.ID)
	item := func(source any, publicID, kind string, order int) {
		exec(`INSERT INTO session_publish_items(version_id,campaign_id,source_asset_id,public_id,role,kind,title,body,caption,filename,original_name,sort_order)
			VALUES(?,?,?,?,'big_map',?,'=快照','公开正文',?,'missing.png','原图.png',?)`,
			version, camp.ID, source, publicID, kind, "@说明,\n第二行", order)
	}
	item(active, "missing-photo", "image", 7)
	item(removed, "removed-note", "note", 8)
	item(active, "first-note", "note", 2)
	item(nil, "x", "note", 9)

	resp, err := s.client.Get(fmt.Sprintf("%s/admin/collaborative/export?campaign=%d", s.server.URL, camp.ID))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("export: status %d, err %v", resp.StatusCode, err)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	rawCount := 0
	for _, entry := range zr.File {
		f, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(entry.Name, "原始素材/") {
			rawCount++
		}
		if strings.Contains(entry.Name, "已删") || bytes.Contains(content, []byte("已删")) {
			t.Fatalf("deleted private metadata leaked into %q", entry.Name)
		}
		files[entry.Name] = string(content)
	}
	assets := collaborativeExportManifest(t, files, "素材与成果关联清单.csv")
	if rawCount != 1 || len(assets) != 2 || files[assets[0]["导出路径"]] != "编辑后的标题\n\n原稿正文" {
		t.Fatalf("wrong raw export: %d files, %v", rawCount, assets)
	}
	prefix := fmt.Sprintf("第1站(%s)/v3/", station.Name)
	if assets[0]["已发布引用"] != prefix+"first-note；"+prefix+"missing-photo" {
		t.Fatalf("lost or misordered references: %v", assets[0])
	}
	if assets[1]["素材ID"] != fmt.Sprint(removed) || assets[1]["已发布引用"] != prefix+"removed-note" ||
		assets[1]["导出路径"] != "" || !strings.Contains(assets[1]["导出状态"], "已移除") {
		t.Fatalf("wrong removed link: %v", assets[1])
	}
	items := collaborativeExportManifest(t, files, "发布条目清单.csv")
	if len(items) != 4 {
		t.Fatalf("published items: %v", items)
	}
	first := items[0]
	if first["公开ID"] != "first-note" || first["标题"] != "'=快照" || first["说明"] != "'@说明,\n第二行" ||
		first["是否封面"] != "否" || first["角色"] != "big_map" || first["顺序"] != "1" || first["排序值"] != "2" || first["来源素材ID"] != fmt.Sprint(active) {
		t.Fatalf("wrong snapshot metadata: %v", first)
	}
	photo := items[1]
	if _, exists := files[photo["导出路径"]]; exists || photo["导出状态"] != "文件缺失" || photo["是否封面"] != "是" || !strings.HasSuffix(photo["导出路径"], "/02_missing-_原图.png") {
		t.Fatalf("missing cover incorrectly exported: %v", photo)
	}
	if !strings.Contains(items[2]["来源状态"], "已移除") || items[2]["来源素材ID"] != fmt.Sprint(removed) || items[3]["来源素材ID"] != "" {
		t.Fatalf("incorrect source links: %v", items)
	}
	for _, row := range []map[string]string{first, items[2], items[3]} {
		path := row["导出路径"]
		if row["导出状态"] != "已导出" || !strings.HasPrefix(path, "已发布成果/") || files[path] != "=快照\n\n公开正文" {
			t.Fatalf("incorrect public snapshot: %v", row)
		}
	}
}

func collaborativeExportManifest(t *testing.T, files map[string]string, name string) []map[string]string {
	t.Helper()
	text, ok := strings.CutPrefix(files[name], "\ufeff")
	if !ok {
		t.Fatalf("missing CSV or BOM: %s", name)
	}
	records, err := csv.NewReader(strings.NewReader(text)).ReadAll()
	if err != nil || len(records) == 0 {
		t.Fatalf("invalid %s: %v", name, err)
	}
	var rows []map[string]string
	for _, record := range records[1:] {
		row := map[string]string{}
		for i, key := range records[0] {
			row[key] = record[i]
		}
		rows = append(rows, row)
	}
	return rows
}

func TestCollaborativeExportRouteOrder(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	camp := seedFlexibleCourse(t, s, collaborative.Course{Historical: true}, 0)
	ctx := t.Context()
	if _, _, _, err := collaborative.CommitRoster(ctx, s.app.db, camp.ID, "一班,005,小林,5\n一班,006,小周,6", false); err != nil {
		t.Fatal(err)
	}
	students, err := collaborative.ListStudents(ctx, s.app.db, camp.ID)
	if err != nil || len(students) != 2 {
		t.Fatalf("students: %d, err: %v", len(students), err)
	}
	for _, student := range students {
		s.post(t, fmt.Sprintf("/admin/collaborative/upload?campaign=%d&mode=group", camp.ID), url.Values{
			"group_id": {fmt.Sprint(student.GroupID)}, "request_id": {identity.Token()},
			"title": {student.GroupName}, "body": {student.GroupName + "的记录"},
		}, 303)
		assets, err := collaborative.ListAssets(ctx, s.app.db, collaborative.AssetFilter{CampaignID: camp.ID, GroupID: student.GroupID, Scope: "group"})
		if err != nil || len(assets) != 1 {
			t.Fatalf("%s assets: %d, err: %v", student.GroupName, len(assets), err)
		}
		sh := selectStudentAsset(t, s, camp.ID, assets[0].StationID, fmt.Sprint(assets[0].ID))
		s.post(t, fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d", camp.ID, assets[0].StationID), url.Values{
			"action": {"publish"}, "draft_title": {student.GroupName + "成果"}, "draft_version": {fmt.Sprint(sh.DraftVersion)}, "item_asset_id": {fmt.Sprint(assets[0].ID)},
		}, 303)
	}
	data := s.get(t, fmt.Sprintf("/admin/collaborative/export?campaign=%d", camp.ID), 200)
	files := exportContents(t, strings.NewReader(data), int64(len(data)))
	roster := collaborativeExportManifest(t, files, "学生名单.csv")
	assets := collaborativeExportManifest(t, files, "素材与成果关联清单.csv")
	items := collaborativeExportManifest(t, files, "发布条目清单.csv")
	if len(roster) != 2 || len(assets) != 2 || len(items) != 2 {
		t.Fatalf("exported students, assets, items: %d, %d, %d", len(roster), len(assets), len(items))
	}
	const shareQR = "二维码/全班公开只读分享码.png"
	if files[shareQR] != s.get(t, "/c/"+camp.ShareToken+"/book/share.png", 200) {
		t.Fatal("missing or incorrect class share code")
	}
	for name := range files {
		if strings.HasPrefix(name, "二维码/") && name != shareQR {
			t.Fatalf("unexpected personal QR in station export: %s", name)
		}
	}
	if csv := files["学生名单.csv"]; strings.Contains(csv, "个人访问路径") || strings.Contains(csv, "/m/") || strings.Contains(csv, "已提交素材数") {
		t.Fatal("station roster includes personal links or per-student progress")
	}
	byGroup := map[string]map[string]string{}
	for _, asset := range assets {
		byGroup[asset["小组"]] = asset
	}
	for i, station := range []string{"静宁", "六盘山"} {
		no := fmt.Sprint(i + 5)
		group := "第" + no + "组"
		student, asset, item := roster[i], byGroup[group], items[i]
		if student["小组号"] != no || student["对应站号"] != no || student["对应站点"] != station || student["姓名"] != students[i].Name {
			t.Errorf("%s roster: wrong station or member", group)
		}
		if asset["站点"] != "第"+no+"站 "+station || !strings.HasPrefix(asset["导出路径"], "原始素材/"+group+"-"+station+"/") ||
			asset["已发布引用"] != "第"+no+"站("+station+")/v1/"+item["公开ID"] {
			t.Errorf("%s asset: %v", group, asset)
		}
		if item["站号"] != no || item["站点"] != station || !strings.HasPrefix(item["导出路径"], "已发布成果/第0"+no+"站_"+station+"/") ||
			files[item["导出路径"]] != group+"\n\n"+group+"的记录" {
			t.Errorf("%s publication: %v", group, item)
		}
	}
}

func TestCollaborativeExportAfterRosterTransfer(t *testing.T) {
	s := newStudentSubmissionSite(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	students := collaborativeSeedRoster(t, s, camp.ID, 2)
	first, second := students[0], students[1]
	s.post(t, "/m/"+first.Token+"/upload", url.Values{"title": {"个人记录"}, "body": {"个人正文"}, "request_id": {identity.Token()}}, 303)
	assets, err := collaborative.ListAssets(t.Context(), s.app.db, collaborative.AssetFilter{CampaignID: camp.ID, StudentID: first.ID})
	if err != nil || len(assets) != 1 {
		t.Fatal(assets, err)
	}
	sh := selectStudentAsset(t, s, camp.ID, assets[0].StationID, fmt.Sprint(assets[0].ID))
	s.post(t, fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d", camp.ID, assets[0].StationID), url.Values{
		"action": {"publish"}, "draft_title": {"原组成果"}, "draft_version": {fmt.Sprint(sh.DraftVersion)}, "item_asset_id": {fmt.Sprint(assets[0].ID)},
	}, 303)
	for _, mode := range []string{"group", "camp"} {
		s.post(t, fmt.Sprintf("/admin/collaborative/upload?campaign=%d&mode=%s", camp.ID, mode), url.Values{
			"group_id": {fmt.Sprint(first.GroupID)}, "request_id": {identity.Token()}, "title": {mode}, "body": {"共同记录"},
		}, 303)
	}
	roster := fmt.Sprintf("%s,%s,%s,%d", first.ClassName, first.StudentCode, first.Name, second.GroupNo)
	if _, updated, _, err := collaborative.CommitRoster(t.Context(), s.app.db, camp.ID, roster, true); err != nil || updated != 1 {
		t.Fatal(updated, err)
	}
	var data bytes.Buffer
	if err := s.app.writeCollaborativeExport(t.Context(), &data, camp); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(data.Bytes()), int64(data.Len()))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, entry := range zr.File {
		if !strings.HasSuffix(entry.Name, ".csv") && !strings.HasPrefix(entry.Name, "原始素材/") {
			continue
		}
		file, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(file)
		file.Close()
		if err != nil {
			t.Fatal(err)
		}
		files[entry.Name] = string(body)
	}
	rows := collaborativeExportManifest(t, files, "素材与成果关联清单.csv")
	byScope := make(map[string]map[string]string)
	for _, row := range rows {
		byScope[row["归属范围"]] = row
		if _, ok := files[row["导出路径"]]; !ok {
			t.Fatalf("manifest points to a missing original: %v", row)
		}
	}
	personal, shared, all := byScope["student"], byScope["group"], byScope["camp"]
	if len(rows) != 3 || personal["小组"] != second.GroupName || personal["站点"] != fmt.Sprintf("第%d站 %s", second.HistoryOrder, second.StationName) ||
		!strings.HasPrefix(personal["导出路径"], fmt.Sprintf("原始素材/第%d组-%s/%s_%s/", second.GroupNo, second.StationName, first.StudentCode, first.Name)) ||
		!strings.HasPrefix(personal["已发布引用"], fmt.Sprintf("第%d站(%s)/v1/", first.HistoryOrder, first.StationName)) {
		t.Fatalf("personal work must follow the current group but link to the original publication: %v", personal)
	}
	if shared["小组"] != first.GroupName || !strings.HasPrefix(shared["导出路径"], fmt.Sprintf("原始素材/第%d组-%s/小组直传/", first.GroupNo, first.StationName)) ||
		all["小组"] != "" || !strings.HasPrefix(all["导出路径"], "原始素材/全营共同终点-") {
		t.Fatalf("group and camp uploads moved with the student: %v", byScope)
	}
}

type collaborativeFailingExportWriter struct{}

func (collaborativeFailingExportWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestCollaborativeExportWriteFailure(t *testing.T) {
	app := newTestSite(t).app
	archive := zip.NewWriter(collaborativeFailingExportWriter{})
	status, err := app.writeCollaborativeExportItem(t.Context(), archive, "", "note.txt", "note", "标题", strings.Repeat("x", 65536), "", nil)
	if !errors.Is(err, io.ErrClosedPipe) || status == "已导出" {
		t.Fatalf("failed write reported as %q, err=%v", status, err)
	}
	if err := app.writeCollaborativeExport(t.Context(), collaborativeFailingExportWriter{}, collaborativeDefaultCampaign(t, app)); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("archive write failure not propagated: %v", err)
	}
}
