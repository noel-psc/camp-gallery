package main

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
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
	station, err := getCollaborativeStationByNo(t.Context(), s.app.db, camp.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	show, err := getCollaborativeShowcaseByStation(t.Context(), s.app.db, camp.ID, station.ID)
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
	manifest := func(name string) []map[string]string {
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
	assets := manifest("素材与成果关联清单.csv")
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
	items := manifest("发布条目清单.csv")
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
