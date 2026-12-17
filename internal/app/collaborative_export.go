package app

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	qrcode "github.com/skip2/go-qrcode"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/export"
)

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

func collaborativeGroupFolder(groupsOnly bool, no int, group, station string) string {
	prefix := fmt.Sprintf("第%d组", no)
	if groupsOnly {
		if group == prefix {
			return prefix
		}
		return prefix + "-" + export.Component(group)
	}
	return prefix + "-" + export.Component(station)
}

func (v *collaborativeStationView) groupExportName() string {
	if v.Station.IsFinale {
		return "全营成果"
	}
	return collaborativeGroupFolder(true, v.Group.GroupNo, v.Group.Name, "")
}

func (a *App) writeCollaborativeExportItem(ctx context.Context, archive *zip.Writer, prefix workPrefix, path, kind, title, body, filename string, buf []byte) (string, error) {
	if kind == "note" {
		if err := writeZipBytes(archive, path, []byte(title+"\n\n"+body)); err != nil {
			return "", err
		}
		return "已导出", nil
	}
	return a.writeExportFile(ctx, archive, prefix, path, filename, buf)
}

func writeCollaborativeExportCSV(archive *zip.Writer, name string, w *csv.Writer, data *bytes.Buffer) error {
	w.Flush()
	if err := w.Error(); err != nil {
		return err
	}
	return writeZipBytes(archive, name, data.Bytes())
}

func (a *App) collaborativeAdminExport(w http.ResponseWriter, r *http.Request) {
	camp, ok := a.collaborativeAdminCampaignFromQuery(w, r)
	if !ok {
		return
	}
	if !a.collaborativeAdminRequireManage(w, r, camp.ID) {
		return
	}
	a.streamExport(w, r, "collaborative", camp.Title, func(dst io.Writer) error {
		return a.writeCollaborativeExport(r.Context(), dst, camp)
	})
}

func (a *App) writeCollaborativeExport(ctx context.Context, dst io.Writer, camp collaborative.Campaign) error {
	// Preload all metadata and close SQLite rows before streaming the ZIP.
	prefix, err := a.workPrefix(ctx, "collaborative", camp.ID)
	if err != nil {
		return err
	}
	// Keep group assignments consistent between the roster and original work.
	// Release the snapshot before any ZIP writes.
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	students, err := collaborative.ListStudents(ctx, tx, camp.ID)
	if err != nil {
		return err
	}
	assetsList, err := collaborative.ListAssets(ctx, tx, collaborative.AssetFilter{CampaignID: camp.ID})
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	views, _, _, _, err := a.loadCollaborativeRouteBundle(ctx, camp, true)
	if err != nil {
		return err
	}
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
		var label string
		if camp.GroupsOnly {
			label = sv.groupExportName()
		} else {
			label = fmt.Sprintf("第%d站(%s)", sv.Station.HistoryOrder, sv.Station.Name)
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
			ref := fmt.Sprintf("%s/v%d/%s", label, sv.Version.VersionNo, it.PublicID)
			links.refs = append(links.refs, ref)
		}
	}

	archive := zip.NewWriter(dst)
	buf := make([]byte, 64<<10)

	// 1. Roster CSV
	var rosterBuf bytes.Buffer
	rosterBuf.WriteString("\xef\xbb\xbf")
	rw := csv.NewWriter(&rosterBuf)
	columns := []string{"班级", "学号或编号", "姓名", "小组号", "小组名称", "对应站号", "对应站点", "已提交素材数", "个人访问路径"}
	if camp.Historical {
		columns = columns[:7]
	} else if camp.GroupsOnly {
		columns = append(columns[:5], columns[7:]...)
	}
	_ = rw.Write(columns)
	row := make([]string, len(columns))
	for _, st := range students {
		row[0], row[1], row[2] = export.Cell(st.ClassName), export.Cell(st.StudentCode), export.Cell(st.Name)
		row[3], row[4] = fmt.Sprint(st.GroupNo), export.Cell(st.GroupName)
		if !camp.GroupsOnly {
			row[5], row[6] = fmt.Sprint(st.HistoryOrder), export.Cell(st.StationName)
		}
		if !camp.Historical {
			row[len(row)-2], row[len(row)-1] = fmt.Sprint(st.AssetCount), "/m/"+st.Token
		}
		_ = rw.Write(row)
	}
	if err := writeCollaborativeExportCSV(archive, "学生名单.csv", rw, &rosterBuf); err != nil {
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
	if !camp.Historical {
		usedQR := map[string]bool{}
		for _, st := range students {
			if err := ctx.Err(); err != nil {
				return err
			}
			png, err := qrcode.Encode(baseURL+"/m/"+url.PathEscape(st.Token), qrcode.Medium, 360)
			if err != nil {
				return err
			}
			dir := collaborativeGroupFolder(camp.GroupsOnly, st.GroupNo, st.GroupName, st.StationName)
			base := fmt.Sprintf("二维码/%s/%s-%s-%s", dir, export.Component(st.ClassName), export.Component(st.StudentCode), export.Component(st.Name))
			p := base + ".png"
			for n := 1; usedQR[p]; n++ {
				p = fmt.Sprintf("%s_%d.png", base, n)
			}
			usedQR[p] = true
			if err := writeZipBytes(archive, p, png); err != nil {
				return err
			}
		}
	}

	// 3. Raw assets + manifest
	var manifestBuf bytes.Buffer
	manifestBuf.WriteString("\xef\xbb\xbf")
	mw := csv.NewWriter(&manifestBuf)
	locationColumn := "站点"
	if camp.GroupsOnly {
		locationColumn = "小组号"
	}
	_ = mw.Write([]string{"素材ID", "归属范围", "上传来源", "类型", "标题", "班级", "学号或编号", "姓名", "小组", locationColumn, "原始文件名", "导出路径", "导出状态", "已发布引用"})
	for _, ast := range assetsList {
		if err := ctx.Err(); err != nil {
			return err
		}
		var folder, location string
		if !camp.GroupsOnly {
			location = fmt.Sprintf("第%d站 %s", ast.HistoryOrder, ast.StationName)
		} else if ast.GroupNo > 0 {
			location = fmt.Sprint(ast.GroupNo)
		}
		if ast.Scope == "camp" {
			if camp.GroupsOnly {
				folder = "原始素材/全营成果"
			} else {
				folder = "原始素材/全营共同终点-" + export.Component(ast.StationName)
			}
		} else {
			folder = "原始素材/" + collaborativeGroupFolder(camp.GroupsOnly, ast.GroupNo, ast.GroupName, ast.StationName)
			if ast.StudentID > 0 {
				folder += "/" + export.Component(ast.StudentCode+"_"+ast.NameFallback())
			} else {
				folder += "/小组直传"
			}
		}
		name := export.Component(ast.OriginalName)
		if ast.Kind == "note" {
			name = export.Component(ast.Title) + ".txt"
		}
		zipPath := fmt.Sprintf("%s/%d_%s", folder, ast.ID, name)
		status, err := a.writeCollaborativeExportItem(ctx, archive, prefix, zipPath, ast.Kind, ast.Title, ast.Body, ast.Filename, buf)
		if err != nil {
			return err
		}
		var refs string
		if links := publishedByAsset[ast.ID]; links != nil {
			links.active = true
			refs = strings.Join(links.refs, "；")
		}
		_ = mw.Write([]string{
			fmt.Sprint(ast.ID), export.Cell(ast.Scope), export.Cell(ast.SourceLabel()), export.Cell(ast.KindLabel()),
			export.Cell(ast.Title), export.Cell(ast.ClassName), export.Cell(ast.StudentCode), export.Cell(ast.StudentName),
			export.Cell(ast.GroupName), location,
			export.Cell(ast.OriginalName), export.Cell(zipPath), status, export.Cell(refs),
		})
	}
	// Keep only the ID and public links for removed originals. Never fetch
	// their private metadata or copy their files into 原始素材.
	for _, id := range sourceIDs {
		links := publishedByAsset[id]
		if !links.active {
			_ = mw.Write([]string{fmt.Sprint(id), "", "", "", "", "", "", "", "", "", "", "", "已移除（仍公开）", export.Cell(strings.Join(links.refs, "；"))})
		}
	}
	if err := writeCollaborativeExportCSV(archive, "素材与成果关联清单.csv", mw, &manifestBuf); err != nil {
		return err
	}

	// 4. Published snapshots
	var itemsBuf bytes.Buffer
	itemsBuf.WriteString("\xef\xbb\xbf")
	iw := csv.NewWriter(&itemsBuf)
	numberColumn, nameColumn := "站号", "站点"
	if camp.GroupsOnly {
		numberColumn, nameColumn = "小组号", "成果归属"
	}
	_ = iw.Write([]string{numberColumn, nameColumn, "版本", "公开ID", "顺序", "排序值", "类型", "标题", "说明", "角色", "是否封面", "来源素材ID", "来源状态", "原始文件名", "导出路径", "导出状态"})
	for _, sv := range views {
		if !sv.Published {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		var dir, number string
		if camp.GroupsOnly {
			dir = "已发布成果/" + sv.groupExportName()
			if sv.Group != nil {
				number = fmt.Sprint(sv.Group.GroupNo)
			}
		} else {
			dir = fmt.Sprintf("已发布成果/第%02d站_%s", sv.Station.HistoryOrder, export.Component(sv.Station.Name))
			number = fmt.Sprint(sv.Station.HistoryOrder)
		}
		summaryText := fmt.Sprintf("标题：%s\n版本：v%d\n发布时间：%s\n\n简短介绍：\n%s\n\n过程/收尾记录：\n%s\n\n感想记录：\n%s\n",
			sv.Version.Title, sv.Version.VersionNo, sv.Version.PublishedAt, sv.Version.Summary, sv.Version.ProcessNote, sv.Version.ReflectionNote)
		if err := writeZipBytes(archive, dir+"/成果说明.txt", []byte(summaryText)); err != nil {
			return err
		}
		for idx, it := range sv.Version.Items {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := export.Component(it.OriginalName)
			if it.Kind == "note" {
				name = export.Component(it.Title) + ".txt"
			}
			path := fmt.Sprintf("%s/%02d_%.8s_%s", dir, idx+1, export.Component(it.PublicID), name)
			status, err := a.writeCollaborativeExportItem(ctx, archive, prefix, path, it.Kind, it.Title, it.Body, it.Filename, buf)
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
				number, export.Cell(sv.Station.Name), fmt.Sprintf("v%d", sv.Version.VersionNo), export.Cell(it.PublicID),
				fmt.Sprint(idx + 1), fmt.Sprint(it.SortOrder), export.Cell(it.Kind), export.Cell(it.Title), export.Cell(it.Caption),
				export.Cell(it.Role), cover, source, sourceStatus, export.Cell(it.OriginalName), export.Cell(path), status,
			})
		}
	}
	if err := writeCollaborativeExportCSV(archive, "发布条目清单.csv", iw, &itemsBuf); err != nil {
		return err
	}
	return archive.Close()
}
