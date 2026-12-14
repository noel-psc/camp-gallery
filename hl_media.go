package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	hlMaxDecodePixels = 16_000_000
	hlMaxDecodeSide   = 12000
)

var hlMimeByExt = map[string]string{
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".png":  "image/png",
	".webp": "image/webp",
	".mp4":  "video/mp4",
	".mov":  "video/quicktime",
	".webm": "video/webm",
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
}

func hlAllowedExtension(ext string) bool {
	_, ok := hlMimeByExt[ext]
	return ok
}

func hlExtensionKind(ext string) string {
	switch ext {
	case ".jpg", ".jpeg", ".png", ".webp":
		return "image"
	case ".mp4", ".mov", ".webm":
		return "video"
	case ".docx":
		return "doc"
	default:
		return ""
	}
}

// readJPEGExifOrientation parses TIFF Orientation tag 0x0112 from JPEG APP1.
func readJPEGExifOrientation(r io.ReadSeeker) int {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return 1
	}
	var soi [2]byte
	if _, err := io.ReadFull(r, soi[:]); err != nil || soi[0] != 0xFF || soi[1] != 0xD8 {
		return 1
	}
	for segments := 0; segments < 32; segments++ {
		var marker [2]byte
		if _, err := io.ReadFull(r, marker[:]); err != nil {
			return 1
		}
		for marker[0] == 0xFF && marker[1] == 0xFF {
			if _, err := io.ReadFull(r, marker[1:]); err != nil {
				return 1
			}
		}
		if marker[0] != 0xFF || marker[1] == 0xDA || marker[1] == 0xD9 {
			return 1
		}
		var lenBuf [2]byte
		if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
			return 1
		}
		segLen := int(binary.BigEndian.Uint16(lenBuf[:])) - 2
		if segLen <= 0 || segLen > 65535 {
			return 1
		}
		if marker[1] == 0xE1 {
			data := make([]byte, segLen)
			if _, err := io.ReadFull(r, data); err != nil {
				return 1
			}
			if orient := parseExifAPP1Orientation(data); orient > 0 {
				return orient
			}
			continue
		}
		if _, err := r.Seek(int64(segLen), io.SeekCurrent); err != nil {
			return 1
		}
	}
	return 1
}

func parseExifAPP1Orientation(data []byte) int {
	if len(data) < 14 || !bytes.Equal(data[:6], []byte("Exif\x00\x00")) {
		return 0
	}
	tiff := data[6:]
	var order binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 0
	}
	if order.Uint16(tiff[2:4]) != 42 {
		return 0
	}
	ifdOffset := int(order.Uint32(tiff[4:8]))
	if ifdOffset < 8 || ifdOffset+2 > len(tiff) {
		return 0
	}
	count := int(order.Uint16(tiff[ifdOffset : ifdOffset+2]))
	for i := 0; i < count; i++ {
		entryOffset := ifdOffset + 2 + i*12
		if entryOffset+12 > len(tiff) {
			break
		}
		tag := order.Uint16(tiff[entryOffset : entryOffset+2])
		if tag == 0x0112 {
			typ := order.Uint16(tiff[entryOffset+2 : entryOffset+4])
			cnt := order.Uint32(tiff[entryOffset+4 : entryOffset+8])
			if typ == 3 && cnt == 1 {
				val := int(order.Uint16(tiff[entryOffset+8 : entryOffset+10]))
				if val >= 1 && val <= 8 {
					return val
				}
			}
			return 1
		}
	}
	return 1
}

func hlPreviewLargeName(small string) string {
	if strings.HasSuffix(small, "-small.jpg") {
		return strings.TrimSuffix(small, "-small.jpg") + "-large.jpg"
	}
	return ""
}

func hlPreviewNames(stored string) []string {
	if !validPreviewName(stored) {
		return nil
	}
	large := hlPreviewLargeName(stored)
	if large == "" {
		return []string{stored}
	}
	return []string{stored, large}
}

func (a *App) generateHLPreviewVariants(ctx context.Context, srcPath, ext, dstDir string) (string, string, error) {
	if ext != ".jpg" && ext != ".jpeg" && ext != ".png" {
		return "", "", nil
	}
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	file, err := os.Open(srcPath)
	if err != nil {
		return "", "", err
	}
	defer file.Close()
	cfg, _, err := image.DecodeConfig(file)
	if err != nil {
		return "", "", err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > hlMaxDecodeSide || cfg.Height > hlMaxDecodeSide || int64(cfg.Width)*int64(cfg.Height) > hlMaxDecodePixels {
		return "", "", errors.New("image dimensions exceed thumbnail decode safety limit")
	}
	orient := 1
	if ext == ".jpg" || ext == ".jpeg" {
		orient = readJPEGExifOrientation(file)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return "", "", err
	}
	src, _, err := image.Decode(file)
	if err != nil {
		return "", "", err
	}
	bounds := src.Bounds()
	srcW, srcH := bounds.Dx(), bounds.Dy()
	if srcW <= 0 || srcH <= 0 {
		return "", "", errors.New("empty decoded image")
	}
	base := randomID()
	var names []string
	write := func(side int, suffix string) error {
		dstW, dstH := srcW, srcH
		if dstW > side || dstH > side {
			if dstW >= dstH {
				dstW = side
				dstH = max(1, srcH*side/srcW)
			} else {
				dstH = side
				dstW = max(1, srcW*side/srcH)
			}
		}
		oriented := applyExifOrientation(downscaleNRGBA(src, dstW, dstH), orient)
		name := base + suffix + ".jpg"
		path := filepath.Join(dstDir, name)
		out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		encodeErr := jpeg.Encode(out, oriented, &jpeg.Options{Quality: 82})
		if encodeErr == nil {
			encodeErr = out.Sync()
		}
		closeErr := out.Close()
		if encodeErr != nil {
			_ = os.Remove(path)
			return encodeErr
		}
		if closeErr != nil {
			_ = os.Remove(path)
			return closeErr
		}
		names = append(names, name)
		return nil
	}
	if err := write(480, "-small"); err != nil {
		return "", "", err
	}
	if err := write(1280, "-large"); err != nil {
		for _, name := range names {
			_ = os.Remove(filepath.Join(dstDir, name))
		}
		return "", "", err
	}
	return names[0], names[1], nil
}

// processPreview creates a compressed JPEG derivative without touching the original.
// A missing or deleted resource is a successful no-op so stale jobs are harmless.
func (a *App) processPreview(ctx context.Context, j backgroundJob) error {
	if j.Kind != "preview" {
		return fmt.Errorf("unsupported media job kind %q", j.Kind)
	}
	switch j.Scope {
	case "heart":
		return a.processHeartPreview(ctx, j)
	case "hl":
		return a.processHLPreview(ctx, j)
	default:
		return fmt.Errorf("unsupported preview scope %q", j.Scope)
	}
}

func validPreviewName(name string) bool {
	return name != "" && filepath.Base(name) == name && !strings.HasPrefix(name, ".")
}

func (a *App) previewFileExists(root *os.Root, name string) bool {
	if !validPreviewName(name) {
		return false
	}
	file, err := root.Open(name)
	if err != nil {
		return false
	}
	defer file.Close()
	info, err := file.Stat()
	return err == nil && info.Mode().IsRegular()
}

func (a *App) previewSetComplete(root *os.Root, stored string) bool {
	names := hlPreviewNames(stored)
	if len(names) != 2 {
		return false
	}
	for _, name := range names {
		if !a.previewFileExists(root, name) {
			return false
		}
	}
	return true
}

func (a *App) selectHLPreview(root *os.Root, stored, size string, download bool) (string, string, bool) {
	if download || !validPreviewName(stored) {
		return "", "", false
	}
	if size == "medium" {
		// OSS variants are persisted before the preview name is published.
		if large := hlPreviewLargeName(stored); large != "" && (a.objects != nil || a.previewFileExists(root, large)) {
			return large, "-m", true
		}
	}
	if size == "preview" || size == "medium" {
		if a.objects != nil || a.previewFileExists(root, stored) {
			return stored, "-p", true
		}
	}
	return "", "", false
}

func (a *App) heartPreviewPath(name string) string {
	return filepath.Join(a.cfg.DataDir, "uploads", name)
}

func (a *App) hlPreviewPath(name string) string {
	return filepath.Join(a.cfg.DataDir, "uploads", "hl", name)
}

func (a *App) processHeartPreview(ctx context.Context, j backgroundJob) error {
	if j.ActivityID <= 0 || j.ResourceID <= 0 {
		return fmt.Errorf("invalid heart preview job")
	}
	var filename, oldPreview string
	err := a.db.QueryRowContext(ctx, `SELECT w.filename,w.preview_filename
		FROM works w JOIN students s ON s.id=w.student_id
		WHERE w.id=? AND s.activity_id=?`, j.ResourceID, j.ActivityID).Scan(&filename, &oldPreview)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	ext := extension(filename)
	if hlExtensionKind(ext) != "image" || !validPreviewName(filename) {
		return nil
	}
	if a.previewSetComplete(a.files, oldPreview) {
		return nil
	}
	if !a.previewFileExists(a.files, filename) {
		return nil
	}
	small, large, err := a.generateHLPreviewVariants(ctx, a.heartPreviewPath(filename), ext, filepath.Join(a.cfg.DataDir, "uploads"))
	if err != nil {
		return err
	}
	if small == "" || large == "" {
		return nil
	}
	committed := false
	defer func() {
		if !committed {
			a.removeHeartFilesIfUnreferenced(j.ActivityID, [2]string{"", small})
		}
	}()
	if err := a.mirrorPreviews(ctx, "heart", j.ActivityID, small, large); err != nil {
		return err
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE works SET preview_filename=?
		WHERE id=? AND filename=? AND preview_filename=?`, small, j.ResourceID, filename, oldPreview)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	if oldPreview != "" && oldPreview != small {
		a.removeHeartFilesIfUnreferenced(j.ActivityID, [2]string{"", oldPreview})
	}
	return nil
}

func (a *App) processHLPreview(ctx context.Context, j backgroundJob) error {
	if j.ActivityID <= 0 || j.ResourceID <= 0 {
		return fmt.Errorf("invalid hl preview job")
	}
	var filename, oldPreview string
	err := a.db.QueryRowContext(ctx, `SELECT filename,preview_filename
		FROM hl_assets WHERE id=? AND campaign_id=?`, j.ResourceID, j.ActivityID).Scan(&filename, &oldPreview)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	ext := extension(filename)
	if hlExtensionKind(ext) != "image" || !validPreviewName(filename) {
		return nil
	}
	if a.previewSetComplete(a.hlFiles, oldPreview) {
		return a.syncHLPublishedPreview(ctx, j.ActivityID, j.ResourceID, oldPreview)
	}
	if !a.previewFileExists(a.hlFiles, filename) {
		return nil
	}
	small, large, err := a.generateHLPreviewVariants(ctx, a.hlPreviewPath(filename), ext, filepath.Join(a.cfg.DataDir, "uploads", "hl"))
	if err != nil {
		return err
	}
	if small == "" || large == "" {
		return nil
	}
	committed := false
	defer func() {
		if !committed {
			a.removeHLFileIfUnreferenced(j.ActivityID, "", small)
		}
	}()
	if err := a.mirrorPreviews(ctx, "hl", j.ActivityID, small, large); err != nil {
		return err
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE hl_assets SET preview_filename=?
		WHERE id=? AND campaign_id=? AND filename=? AND preview_filename=?`, small, j.ResourceID, j.ActivityID, filename, oldPreview)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE hl_publish_items SET preview_filename=?
		WHERE campaign_id=? AND source_asset_id=?`, small, j.ActivityID, j.ResourceID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	if oldPreview != "" && oldPreview != small {
		a.removeHLFileIfUnreferenced(j.ActivityID, "", oldPreview)
	}
	return nil
}

func (a *App) syncHLPublishedPreview(ctx context.Context, campaignID, assetID int64, preview string) error {
	_, err := a.db.ExecContext(ctx, `UPDATE hl_publish_items SET preview_filename=?
		WHERE campaign_id=? AND source_asset_id=? AND preview_filename<>?`, preview, campaignID, assetID, preview)
	return err
}

// Local uploads share one directory, but another session's reference must not
// keep this session's OSS object alive. Scan once even for a whole student.
func (a *App) heartFileReferences(id int64, files [][2]string) (map[string]bool, error) {
	encoded, err := json.Marshal(files)
	if err != nil {
		return nil, err
	}
	rows, err := a.db.Query(`WITH names AS (
 SELECT n.value FROM json_each(?) pair,json_each(pair.value) n WHERE n.value<>'')
 SELECT s.activity_id,w.filename,w.preview_filename FROM works w JOIN students s ON s.id=w.student_id
 WHERE w.filename IN (SELECT value FROM names) OR w.preview_filename IN (SELECT value FROM names)`, string(encoded))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	refs := make(map[string]bool)
	for rows.Next() {
		var activity int64
		var original, preview string
		if err := rows.Scan(&activity, &original, &preview); err != nil {
			return nil, err
		}
		for _, file := range workFiles(original, preview) {
			if file.name != "" {
				refs[file.name] = refs[file.name] || activity == id
			}
		}
	}
	return refs, rows.Err()
}

func (a *App) removeHeartFilesIfUnreferenced(id int64, files ...[2]string) {
	if len(files) == 0 {
		return
	}
	refs, err := a.heartFileReferences(id, files)
	if err != nil {
		a.logger.Warn("work cleanup reference check failed", "error", err)
		return
	}
	prefix := a.cleanupWorkPrefix("heart", id)
	for _, pair := range files {
		for _, file := range workFiles(pair[0], pair[1]) {
			current, local := refs[file.name]
			if current || !validPreviewName(file.name) {
				continue
			}
			a.discardWork(prefix, file)
			if !local {
				if err := a.files.Remove(file.name); err != nil && !os.IsNotExist(err) {
					a.logger.Warn("orphan work cleanup failed", "file", file.name, "error", err)
				}
			}
		}
	}
}

func sampleNRGBAPixel(src image.Image, x, y int) color.NRGBA {
	switch img := src.(type) {
	case *image.NRGBA:
		off := img.PixOffset(x, y)
		return color.NRGBA{R: img.Pix[off], G: img.Pix[off+1], B: img.Pix[off+2], A: img.Pix[off+3]}
	case *image.RGBA:
		c := img.RGBAAt(x, y)
		if c.A == 255 {
			return color.NRGBA{R: c.R, G: c.G, B: c.B, A: 255}
		}
		if c.A == 0 {
			return color.NRGBA{}
		}
		return color.NRGBA{
			R: uint8(min(255, int(c.R)*255/int(c.A))),
			G: uint8(min(255, int(c.G)*255/int(c.A))),
			B: uint8(min(255, int(c.B)*255/int(c.A))),
			A: c.A,
		}
	case *image.YCbCr:
		yi := img.YOffset(x, y)
		ci := img.COffset(x, y)
		r, g, b := color.YCbCrToRGB(img.Y[yi], img.Cb[ci], img.Cr[ci])
		return color.NRGBA{R: r, G: g, B: b, A: 255}
	default:
		return color.NRGBAModel.Convert(src.At(x, y)).(color.NRGBA)
	}
}

func downscaleNRGBA(src image.Image, dstW, dstH int) *image.NRGBA {
	b := src.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	for y := 0; y < dstH; y++ {
		sy := (float64(y)+0.5)*float64(srcH)/float64(dstH) - 0.5
		if sy < 0 {
			sy = 0
		}
		y0 := int(sy)
		y1 := min(y0+1, srcH-1)
		fy := sy - float64(y0)
		for x := 0; x < dstW; x++ {
			sx := (float64(x)+0.5)*float64(srcW)/float64(dstW) - 0.5
			if sx < 0 {
				sx = 0
			}
			x0 := int(sx)
			x1 := min(x0+1, srcW-1)
			fx := sx - float64(x0)

			c00 := sampleNRGBAPixel(src, b.Min.X+x0, b.Min.Y+y0)
			c10 := sampleNRGBAPixel(src, b.Min.X+x1, b.Min.Y+y0)
			c01 := sampleNRGBAPixel(src, b.Min.X+x0, b.Min.Y+y1)
			c11 := sampleNRGBAPixel(src, b.Min.X+x1, b.Min.Y+y1)

			w00 := (1 - fx) * (1 - fy)
			w10 := fx * (1 - fy)
			w01 := (1 - fx) * fy
			w11 := fx * fy

			dst.SetNRGBA(x, y, color.NRGBA{
				R: uint8(float64(c00.R)*w00 + float64(c10.R)*w10 + float64(c01.R)*w01 + float64(c11.R)*w11 + 0.5),
				G: uint8(float64(c00.G)*w00 + float64(c10.G)*w10 + float64(c01.G)*w01 + float64(c11.G)*w11 + 0.5),
				B: uint8(float64(c00.B)*w00 + float64(c10.B)*w10 + float64(c01.B)*w01 + float64(c11.B)*w11 + 0.5),
				A: uint8(float64(c00.A)*w00 + float64(c10.A)*w10 + float64(c01.A)*w01 + float64(c11.A)*w11 + 0.5),
			})
		}
	}
	return dst
}

func applyExifOrientation(img *image.NRGBA, orient int) *image.NRGBA {
	if orient <= 1 || orient > 8 {
		return img
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	dstW, dstH := w, h
	if orient >= 5 {
		dstW, dstH = h, w
	}
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var dx, dy int
			switch orient {
			case 2:
				dx, dy = w-1-x, y
			case 3:
				dx, dy = w-1-x, h-1-y
			case 4:
				dx, dy = x, h-1-y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = h-1-y, x
			case 7:
				dx, dy = h-1-y, w-1-x
			case 8:
				dx, dy = y, w-1-x
			}
			dst.SetNRGBA(dx, dy, img.NRGBAAt(x, y))
		}
	}
	return dst
}

func (a *App) removeHLFileIfUnreferenced(id int64, original string, previews ...string) {
	prefix := a.cleanupWorkPrefix("hl", id)
	remove := func(file workFile, stored string) {
		var local, current bool
		err := a.db.QueryRow(`SELECT count(*)>0,coalesce(max(campaign_id=?),0) FROM (
 SELECT campaign_id FROM hl_assets WHERE filename IN (?,?) OR preview_filename IN (?,?)
 UNION ALL SELECT campaign_id FROM hl_publish_items WHERE filename IN (?,?) OR preview_filename IN (?,?))`,
			id, file.name, stored, file.name, stored, file.name, stored, file.name, stored).Scan(&local, &current)
		if err != nil || current {
			return
		}
		a.discardWork(prefix, file)
		if !local {
			if err := a.hlFiles.Remove(file.name); err != nil && !os.IsNotExist(err) {
				a.logger.Warn("hl orphan cleanup failed", "file", file.name, "error", err)
			}
		}
	}
	if validPreviewName(original) {
		remove(workFile{name: original}, original)
	}
	for _, preview := range previews {
		for _, name := range hlPreviewNames(preview) {
			remove(workFile{name, true}, preview)
		}
	}
}

func (a *App) cleanHLStaging() {
	root := filepath.Join(a.cfg.DataDir, "uploads", "hl", ".staging")
	entries, err := os.ReadDir(root)
	if err != nil {
		a.logger.Warn("hl staging cleanup unavailable", "error", err)
		return
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "upload-") || !entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.ModTime().Before(a.now().Add(-24*time.Hour)) {
			continue
		}
		folder := filepath.Join(root, entry.Name())
		var journal uploadJournal
		if data, err := os.ReadFile(filepath.Join(folder, "manifest.json")); err == nil && journal.decode(data) {
			for _, name := range journal.Files {
				if filepath.Base(name) != name || len(strings.TrimSuffix(name, extension(name))) != 48 || !hlAllowedExtension(extension(name)) {
					continue
				}
				a.removeHLFileIfUnreferenced(journal.ActivityID, name)
			}
		}
		if err := os.RemoveAll(folder); err != nil {
			a.logger.Warn("hl staging cleanup failed", "error", err)
		}
	}
}

func (a *App) serveHLFile(w http.ResponseWriter, r *http.Request, id int64, target workFile, originalName, mimeType string, download bool, cacheHeader, etag string) {
	filename := target.name
	if filepath.Base(filename) != filename || strings.HasPrefix(filename, ".") {
		a.fail(w, r, 404, "文件不存在")
		return
	}
	ext := extension(filename)
	contentType := hlMimeByExt[ext]
	if contentType == "" {
		contentType = mimeType
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	download = download || ext == ".docx"
	if a.objects != nil {
		a.redirectWorkMedia(w, r, "hl", id, target, originalName, contentType, download)
		return
	}
	file, err := a.hlFiles.Open(filename)
	if err != nil {
		a.fail(w, r, 404, "文件暂时不可用，请联系老师")
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		a.fail(w, r, 404, "文件不存在")
		return
	}
	w.Header().Set("Content-Type", contentType)
	disposition := "inline"
	if download {
		disposition = "attachment"
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": originalName}))
	if etag != "" {
		w.Header().Set("ETag", `"`+etag+`"`)
	}
	if cacheHeader != "" {
		w.Header().Set("Cache-Control", cacheHeader)
	}
	http.ServeContent(pacedWriter{ResponseWriter: w, ctx: r.Context(), budget: a.downloadBudget}, r, originalName, info.ModTime(), file)
}
