package main

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"

	qrcode "github.com/skip2/go-qrcode"
)

func (a *App) hlAdminQRShare(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.hlAdminCampaignFromQuery(w, r)
	if !ok {
		return
	}
	a.serveHLShareQR(w, r, camp)
}

func (a *App) hlBookQR(w http.ResponseWriter, r *http.Request) {
	if camp, ok := a.hlCampaignFromPath(w, r); ok {
		a.serveHLShareQR(w, r, camp)
	}
}

func (a *App) serveHLShareQR(w http.ResponseWriter, r *http.Request, camp HLCampaign) {
	target := strings.TrimRight(a.cfg.PublicBaseURL, "/") + "/c/" + url.PathEscape(camp.ShareToken)
	png, err := qrcode.Encode(target, qrcode.Medium, 360)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(png)
}

func (a *App) hlAdminQRStudent(w http.ResponseWriter, r *http.Request) {
	student, err := getHLStudentByToken(r.Context(), a.db, r.PathValue("token"))
	if errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, 404, "学生空间不存在")
		return
	}
	if err != nil {
		a.internal(w, r, err)
		return
	}
	if !a.hlAdminRequireManage(w, r, student.CampaignID) {
		return
	}
	target := strings.TrimRight(a.cfg.PublicBaseURL, "/") + "/m/" + url.PathEscape(student.Token)
	png, err := qrcode.Encode(target, qrcode.Medium, 360)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(png)
}

func writeZipBytes(archive *zip.Writer, name string, data []byte) error {
	header := &zip.FileHeader{Name: name, Method: zip.Store}
	dst, err := archive.CreateHeader(header)
	if err != nil {
		return err
	}
	n, err := dst.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}

func (a *App) hlAdminQRZip(w http.ResponseWriter, r *http.Request) {
	select {
	case a.qrExportSlots <- struct{}{}:
		defer func() { <-a.qrExportSlots }()
	default:
		a.fail(w, r, 429, "正在打包二维码，请稍候几秒再试")
		return
	}
	camp, ok := a.hlAdminCampaignFromQuery(w, r)
	if !ok {
		return
	}
	if !a.hlAdminRequireManage(w, r, camp.ID) {
		return
	}
	students, err := listHLStudents(r.Context(), a.db, camp.ID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(a.now().Add(a.cfg.UploadTimeout))
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{
		"filename": exportComponent(camp.Title) + "_二维码_" + a.now().In(shanghai).Format("20060102_150405") + ".zip",
	}))
	archive := zip.NewWriter(pacedWriter{ResponseWriter: w, ctx: r.Context(), budget: a.downloadBudget})
	sharePNG, err := qrcode.Encode(strings.TrimRight(a.cfg.PublicBaseURL, "/")+"/c/"+url.PathEscape(camp.ShareToken), qrcode.Medium, 360)
	if err == nil {
		if err := writeZipBytes(archive, "全班公开只读分享码.png", sharePNG); err != nil {
			a.logger.Warn("qr zip interrupted", "error", err)
			return
		}
	}
	used := map[string]bool{}
	for _, st := range students {
		if r.Context().Err() != nil {
			return
		}
		png, err := qrcode.Encode(strings.TrimRight(a.cfg.PublicBaseURL, "/")+"/m/"+url.PathEscape(st.Token), qrcode.Medium, 360)
		if err != nil {
			continue
		}
		dir := fmt.Sprintf("第%d组-%s", st.GroupNo, exportComponent(st.StationName))
		base := fmt.Sprintf("%s/%s-%s-%s", dir, exportComponent(st.ClassName), exportComponent(st.StudentCode), exportComponent(st.Name))
		entry := base + ".png"
		for n := 1; used[entry]; n++ {
			entry = fmt.Sprintf("%s_%d.png", base, n)
		}
		used[entry] = true
		if err := writeZipBytes(archive, entry, png); err != nil {
			a.logger.Warn("qr zip interrupted", "error", err)
			return
		}
	}
	if err := archive.Close(); err != nil {
		a.logger.Warn("qr zip close failed", "error", err)
	}
}

// Missing input is a manifest entry. Once a ZIP entry has been started, a
// failed write or incomplete read must abort the archive, not finalize it.
func (a *App) writeHLExportItem(archive *zip.Writer, path, kind, title, body, filename string, buf []byte) (string, error) {
	if kind == "note" {
		if err := writeZipBytes(archive, path, []byte(title+"\n\n"+body)); err != nil {
			return "", err
		}
		return "已导出", nil
	}
	if filename == "" || filepath.Base(filename) != filename || strings.HasPrefix(filename, ".") {
		return "文件缺失", nil
	}
	file, err := a.hlFiles.Open(filename)
	if err != nil {
		return "文件缺失", nil
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "文件缺失", nil
	}
	header := &zip.FileHeader{Name: path, Method: zip.Store}
	header.SetModTime(info.ModTime())
	dst, err := archive.CreateHeader(header)
	if err != nil {
		return "", err
	}
	n, err := io.CopyBuffer(dst, file, buf)
	if err != nil {
		return "", err
	}
	if n != info.Size() {
		return "", io.ErrUnexpectedEOF
	}
	return "已导出", nil
}

func writeHLExportCSV(archive *zip.Writer, name string, w *csv.Writer, data *bytes.Buffer) error {
	w.Flush()
	if err := w.Error(); err != nil {
		return err
	}
	return writeZipBytes(archive, name, data.Bytes())
}

type hlExportStream struct {
	pacedWriter
	started bool
}

func (s *hlExportStream) Write(p []byte) (int, error) {
	n, err := s.pacedWriter.Write(p)
	if n > 0 {
		s.started = true
	}
	return n, err
}

func (a *App) hlAdminExport(w http.ResponseWriter, r *http.Request) {
	select {
	case a.exportSlots <- struct{}{}:
		defer func() { <-a.exportSlots }()
	default:
		a.fail(w, r, 429, "已有作品正在导出，请稍后再试")
		return
	}
	camp, ok := a.hlAdminCampaignFromQuery(w, r)
	if !ok {
		return
	}
	if !a.hlAdminRequireManage(w, r, camp.ID) {
		return
	}
	// Preload all metadata and close SQLite rows before streaming the ZIP.
	students, err := listHLStudents(r.Context(), a.db, camp.ID)
	if err != nil {
		a.internal(w, r, err)
		return
	}
	assetsList, err := listHLAssets(r.Context(), a.db, HLAssetFilter{CampaignID: camp.ID})
	if err != nil {
		a.internal(w, r, err)
		return
	}
	views, _, _, _, err := a.loadHLRouteBundle(r.Context(), camp, true)
	if err != nil {
		a.internal(w, r, err)
		return
	}

	_ = http.NewResponseController(w).SetWriteDeadline(a.now().Add(a.cfg.UploadTimeout))
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{
		"filename": exportComponent(camp.Title) + "_全部成果_" + a.now().In(shanghai).Format("20060102_150405") + ".zip",
	}))
	dst := &hlExportStream{pacedWriter: pacedWriter{ResponseWriter: w, ctx: r.Context(), budget: a.downloadBudget}}
	if err := a.writeHLExport(dst, r, camp, students, assetsList, views); err != nil {
		if !dst.started && r.Context().Err() == nil {
			w.Header().Del("Content-Disposition")
			w.Header().Del("Content-Type")
			a.internal(w, r, err)
			return
		}
		// The HTTP status is committed. Leave the ZIP incomplete rather than
		// appending an error page or a directory for a partial archive.
		a.logger.Warn("hl export interrupted", "error", err)
	}
}

func (a *App) writeHLExport(dst io.Writer, r *http.Request, camp HLCampaign, students []HLStudent, assetsList []HLAsset, views []hlStationView) error {
	type publicationLinks struct {
		refs   []string
		active bool
	}
	publishedByAsset := map[int64]*publicationLinks{}
	var sourceIDs []int64
	for _, sv := range views {
		if !sv.Published {
			continue
		}
		for _, it := range sv.Version.Items {
			id := it.SourceAssetID
			if id <= 0 {
				continue
			}
			links := publishedByAsset[id]
			if links == nil {
				links = &publicationLinks{}
				publishedByAsset[id] = links
				sourceIDs = append(sourceIDs, id)
			}
			ref := fmt.Sprintf("第%d站(%s)/v%d/%s", sv.Station.StationNo, sv.Station.Name, sv.Version.VersionNo, it.PublicID)
			links.refs = append(links.refs, ref)
		}
	}

	archive := zip.NewWriter(dst)
	buf := make([]byte, 64<<10)

	// 1. Roster CSV
	var rosterBuf bytes.Buffer
	rosterBuf.WriteString("\xef\xbb\xbf")
	rw := csv.NewWriter(&rosterBuf)
	_ = rw.Write([]string{"班级", "学号或编号", "姓名", "小组号", "小组名称", "对应站号", "对应站点", "已提交素材数", "个人访问路径"})
	for _, st := range students {
		_ = rw.Write([]string{
			csvCell(st.ClassName), csvCell(st.StudentCode), csvCell(st.Name),
			fmt.Sprintf("%d", st.GroupNo), csvCell(st.GroupName),
			fmt.Sprintf("%d", st.StationNo), csvCell(st.StationName),
			fmt.Sprintf("%d", st.AssetCount), "/m/" + st.Token,
		})
	}
	if err := writeHLExportCSV(archive, "学生名单.csv", rw, &rosterBuf); err != nil {
		return err
	}

	// 2. QR Codes (deduplicated)
	baseURL := strings.TrimRight(a.cfg.PublicBaseURL, "/")
	sharePNG, err := qrcode.Encode(baseURL+"/c/"+url.PathEscape(camp.ShareToken), qrcode.Medium, 360)
	if err != nil {
		return err
	}
	if err := writeZipBytes(archive, "二维码/全班公开只读分享码.png", sharePNG); err != nil {
		return err
	}
	usedQR := map[string]bool{}
	for _, st := range students {
		if err := r.Context().Err(); err != nil {
			return err
		}
		png, err := qrcode.Encode(baseURL+"/m/"+url.PathEscape(st.Token), qrcode.Medium, 360)
		if err != nil {
			return err
		}
		base := fmt.Sprintf("二维码/第%d组-%s/%s-%s-%s", st.GroupNo, exportComponent(st.StationName), exportComponent(st.ClassName), exportComponent(st.StudentCode), exportComponent(st.Name))
		p := base + ".png"
		for n := 1; usedQR[p]; n++ {
			p = fmt.Sprintf("%s_%d.png", base, n)
		}
		usedQR[p] = true
		if err := writeZipBytes(archive, p, png); err != nil {
			return err
		}
	}

	// 3. Raw assets + manifest
	var manifestBuf bytes.Buffer
	manifestBuf.WriteString("\xef\xbb\xbf")
	mw := csv.NewWriter(&manifestBuf)
	_ = mw.Write([]string{"素材ID", "归属范围", "上传来源", "类型", "标题", "班级", "学号或编号", "姓名", "小组", "站点", "原始文件名", "导出路径", "导出状态", "已发布引用"})
	for _, ast := range assetsList {
		if err := r.Context().Err(); err != nil {
			return err
		}
		folder := fmt.Sprintf("原始素材/第%d组-%s", ast.GroupNo, exportComponent(ast.StationName))
		if ast.Scope == "camp" {
			folder = "原始素材/全营共同终点-永坪"
		} else if ast.StudentID > 0 {
			folder += "/" + exportComponent(ast.StudentCode+"_"+ast.NameFallback())
		} else {
			folder += "/小组直传"
		}
		name := exportComponent(ast.OriginalName)
		if ast.Kind == "note" {
			name = exportComponent(ast.Title) + ".txt"
		}
		zipPath := fmt.Sprintf("%s/%d_%s", folder, ast.ID, name)
		status, err := a.writeHLExportItem(archive, zipPath, ast.Kind, ast.Title, ast.Body, ast.Filename, buf)
		if err != nil {
			return err
		}
		var refs string
		if links := publishedByAsset[ast.ID]; links != nil {
			links.active = true
			refs = strings.Join(links.refs, "；")
		}
		_ = mw.Write([]string{
			fmt.Sprint(ast.ID), csvCell(ast.Scope), csvCell(ast.SourceLabel()), csvCell(ast.KindLabel()),
			csvCell(ast.Title), csvCell(ast.ClassName), csvCell(ast.StudentCode), csvCell(ast.StudentName),
			csvCell(ast.GroupName), fmt.Sprintf("第%d站 %s", ast.StationNo, ast.StationName),
			csvCell(ast.OriginalName), csvCell(zipPath), status, csvCell(refs),
		})
	}
	// Keep only the ID and public links for removed originals. Never fetch
	// their private metadata or copy their files into 原始素材.
	for _, id := range sourceIDs {
		links := publishedByAsset[id]
		if !links.active {
			_ = mw.Write([]string{fmt.Sprint(id), "", "", "", "", "", "", "", "", "", "", "", "已移除（仍公开）", csvCell(strings.Join(links.refs, "；"))})
		}
	}
	if err := writeHLExportCSV(archive, "素材与成果关联清单.csv", mw, &manifestBuf); err != nil {
		return err
	}

	// 4. Published snapshots
	var itemsBuf bytes.Buffer
	itemsBuf.WriteString("\xef\xbb\xbf")
	iw := csv.NewWriter(&itemsBuf)
	_ = iw.Write([]string{"站号", "站点", "版本", "公开ID", "顺序", "排序值", "类型", "标题", "说明", "角色", "是否封面", "来源素材ID", "来源状态", "原始文件名", "导出路径", "导出状态"})
	for _, sv := range views {
		if !sv.Published {
			continue
		}
		if err := r.Context().Err(); err != nil {
			return err
		}
		dir := fmt.Sprintf("已发布成果/史%02d_第%02d站_%s", sv.Station.HistoryOrder, sv.Station.StationNo, exportComponent(sv.Station.Name))
		summaryText := fmt.Sprintf("标题：%s\n版本：v%d\n发布时间：%s\n\n简短介绍：\n%s\n\n过程/收尾记录：\n%s\n\n感想记录：\n%s\n",
			sv.Version.Title, sv.Version.VersionNo, sv.Version.PublishedAt, sv.Version.Summary, sv.Version.ProcessNote, sv.Version.ReflectionNote)
		if err := writeZipBytes(archive, dir+"/成果说明.txt", []byte(summaryText)); err != nil {
			return err
		}
		for idx, it := range sv.Version.Items {
			if err := r.Context().Err(); err != nil {
				return err
			}
			name := exportComponent(it.OriginalName)
			if it.Kind == "note" {
				name = exportComponent(it.Title) + ".txt"
			}
			path := fmt.Sprintf("%s/%02d_%.8s_%s", dir, idx+1, exportComponent(it.PublicID), name)
			status, err := a.writeHLExportItem(archive, path, it.Kind, it.Title, it.Body, it.Filename, buf)
			if err != nil {
				return err
			}
			cover := "否"
			if it.PublicID != "" && it.PublicID == sv.Version.CoverPublicID {
				cover = "是"
			}
			source, sourceStatus := "", "无来源"
			if links := publishedByAsset[it.SourceAssetID]; links != nil {
				source = fmt.Sprint(it.SourceAssetID)
				sourceStatus = "正常"
				if !links.active {
					sourceStatus = "已移除（仍公开）"
				}
			}
			_ = iw.Write([]string{
				fmt.Sprint(sv.Station.StationNo), csvCell(sv.Station.Name), fmt.Sprintf("v%d", sv.Version.VersionNo), csvCell(it.PublicID),
				fmt.Sprint(idx + 1), fmt.Sprint(it.SortOrder), csvCell(it.Kind), csvCell(it.Title), csvCell(it.Caption),
				csvCell(it.Role), cover, source, sourceStatus, csvCell(it.OriginalName), csvCell(path), status,
			})
		}
	}
	if err := writeHLExportCSV(archive, "发布条目清单.csv", iw, &itemsBuf); err != nil {
		return err
	}
	return archive.Close()
}

func (a HLAsset) NameFallback() string {
	if a.StudentName != "" {
		return a.StudentName
	}
	return "未命名"
}
