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
	_, err = dst.Write(data)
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

func (a *App) copyHLFileToZip(archive *zip.Writer, zipPath, filename string, buf []byte) string {
	if filename == "" || filepath.Base(filename) != filename || strings.HasPrefix(filename, ".") {
		return "文件缺失"
	}
	file, err := a.hlFiles.Open(filename)
	if err != nil {
		return "文件缺失"
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "文件缺失"
	}
	header := &zip.FileHeader{Name: zipPath, Method: zip.Store}
	header.SetModTime(info.ModTime())
	dst, err := archive.CreateHeader(header)
	if err != nil {
		return "写入中断"
	}
	if _, err := io.CopyBuffer(dst, file, buf); err != nil {
		return "读取失败"
	}
	return "已导出"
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

	publishedByAsset := map[int64]string{}
	for _, sv := range views {
		if !sv.Published {
			continue
		}
		for _, it := range sv.Version.Items {
			if it.SourceAssetID > 0 {
				publishedByAsset[it.SourceAssetID] = fmt.Sprintf("第%d站(%s)/v%d/%s", sv.Station.StationNo, sv.Station.Name, sv.Version.VersionNo, it.PublicID)
			}
		}
	}

	_ = http.NewResponseController(w).SetWriteDeadline(a.now().Add(a.cfg.UploadTimeout))
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{
		"filename": exportComponent(camp.Title) + "_全部成果_" + a.now().In(shanghai).Format("20060102_150405") + ".zip",
	}))
	archive := zip.NewWriter(pacedWriter{ResponseWriter: w, ctx: r.Context(), budget: a.downloadBudget})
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
	rw.Flush()
	if err := writeZipBytes(archive, "学生名单.csv", rosterBuf.Bytes()); err != nil {
		return
	}

	// 2. QR Codes (deduplicated)
	baseURL := strings.TrimRight(a.cfg.PublicBaseURL, "/")
	if sharePNG, err := qrcode.Encode(baseURL+"/c/"+url.PathEscape(camp.ShareToken), qrcode.Medium, 360); err == nil {
		if err := writeZipBytes(archive, "二维码/全班公开只读分享码.png", sharePNG); err != nil {
			return
		}
	}
	usedQR := map[string]bool{}
	for _, st := range students {
		if r.Context().Err() != nil {
			return
		}
		if png, err := qrcode.Encode(baseURL+"/m/"+url.PathEscape(st.Token), qrcode.Medium, 360); err == nil {
			base := fmt.Sprintf("二维码/第%d组-%s/%s-%s-%s", st.GroupNo, exportComponent(st.StationName), exportComponent(st.ClassName), exportComponent(st.StudentCode), exportComponent(st.Name))
			p := base + ".png"
			for n := 1; usedQR[p]; n++ {
				p = fmt.Sprintf("%s_%d.png", base, n)
			}
			usedQR[p] = true
			if err := writeZipBytes(archive, p, png); err != nil {
				return
			}
		}
	}

	// 3. Raw assets + manifest
	var manifestBuf bytes.Buffer
	manifestBuf.WriteString("\xef\xbb\xbf")
	mw := csv.NewWriter(&manifestBuf)
	_ = mw.Write([]string{"素材ID", "归属范围", "上传来源", "类型", "标题", "班级", "学号或编号", "姓名", "小组", "站点", "原始文件名", "导出路径", "导出状态", "已发布引用"})
	for _, ast := range assetsList {
		if r.Context().Err() != nil {
			return
		}
		folder := fmt.Sprintf("原始素材/第%d组-%s", ast.GroupNo, exportComponent(ast.StationName))
		if ast.Scope == "camp" {
			folder = "原始素材/全营共同终点-永坪"
		} else if ast.StudentID > 0 {
			folder += "/" + exportComponent(ast.StudentCode+"_"+ast.NameFallback())
		} else {
			folder += "/小组直传"
		}
		var zipPath, status string
		if ast.Kind == "note" {
			zipPath = fmt.Sprintf("%s/%d_%s.txt", folder, ast.ID, exportComponent(ast.Title))
			if err := writeZipBytes(archive, zipPath, []byte(ast.Title+"\n\n"+ast.Body)); err == nil {
				status = "已导出"
			} else {
				status = "写入中断"
			}
		} else {
			zipPath = fmt.Sprintf("%s/%d_%s", folder, ast.ID, exportComponent(ast.OriginalName))
			status = a.copyHLFileToZip(archive, zipPath, ast.Filename, buf)
		}
		if r.Context().Err() != nil {
			return
		}
		_ = mw.Write([]string{
			fmt.Sprintf("%d", ast.ID), csvCell(ast.Scope), csvCell(ast.SourceLabel()), csvCell(ast.KindLabel()),
			csvCell(ast.Title), csvCell(ast.ClassName), csvCell(ast.StudentCode), csvCell(ast.StudentName),
			csvCell(ast.GroupName), fmt.Sprintf("第%d站 %s", ast.StationNo, ast.StationName),
			csvCell(ast.OriginalName), csvCell(zipPath), status, csvCell(publishedByAsset[ast.ID]),
		})
	}
	mw.Flush()
	if err := writeZipBytes(archive, "素材与成果关联清单.csv", manifestBuf.Bytes()); err != nil {
		return
	}

	// 4. Published snapshots
	for _, sv := range views {
		if !sv.Published {
			continue
		}
		if r.Context().Err() != nil {
			return
		}
		dir := fmt.Sprintf("已发布成果/史%02d_第%02d站_%s", sv.Station.HistoryOrder, sv.Station.StationNo, exportComponent(sv.Station.Name))
		summaryText := fmt.Sprintf("标题：%s\n版本：v%d\n发布时间：%s\n\n简短介绍：\n%s\n\n过程/收尾记录：\n%s\n\n感想记录：\n%s\n",
			sv.Version.Title, sv.Version.VersionNo, sv.Version.PublishedAt, sv.Version.Summary, sv.Version.ProcessNote, sv.Version.ReflectionNote)
		if err := writeZipBytes(archive, dir+"/成果说明.txt", []byte(summaryText)); err != nil {
			return
		}
		for idx, it := range sv.Version.Items {
			if r.Context().Err() != nil {
				return
			}
			if it.Kind == "note" {
				p := fmt.Sprintf("%s/%02d_%s_%s.txt", dir, idx+1, it.PublicID[:8], exportComponent(it.Title))
				if err := writeZipBytes(archive, p, []byte(it.Title+"\n\n"+it.Body)); err != nil {
					return
				}
			} else {
				p := fmt.Sprintf("%s/%02d_%s_%s", dir, idx+1, it.PublicID[:8], exportComponent(it.OriginalName))
				if status := a.copyHLFileToZip(archive, p, it.Filename, buf); status == "写入中断" {
					return
				}
			}
		}
	}

	if err := archive.Close(); err != nil {
		a.logger.Warn("hl export close failed", "error", err)
	}
}

func (a HLAsset) NameFallback() string {
	if a.StudentName != "" {
		return a.StudentName
	}
	return "未命名"
}
