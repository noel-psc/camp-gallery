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
)

const (
	collaborativeMaxDecodePixels = 16_000_000
	collaborativeMaxDecodeSide   = 12000
)

var collaborativeMimeByExt = map[string]string{
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".png":  "image/png",
	".webp": "image/webp",
	".mp4":  "video/mp4",
	".mov":  "video/quicktime",
	".webm": "video/webm",
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
}

func collaborativeAllowedExtension(ext string) bool {
	_, ok := collaborativeMimeByExt[ext]
	return ok
}

func collaborativeExtensionKind(ext string) string {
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

func collaborativePreviewLargeName(small string) string {
	if strings.HasSuffix(small, "-small.jpg") {
		return strings.TrimSuffix(small, "-small.jpg") + "-large.jpg"
	}
	return ""
}

func collaborativePreviewNames(stored string) []string {
	if !validPreviewName(stored) {
		return nil
	}
	large := collaborativePreviewLargeName(stored)
	if large == "" {
		return []string{stored}
	}
	return []string{stored, large}
}

func (a *App) generatePreviewVariants(ctx context.Context, prefix workPrefix, filename string) (string, string, error) {
	ext := extension(filename)
	if ext != ".jpg" && ext != ".jpeg" && ext != ".png" {
		return "", "", nil
	}
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	file, err := a.files.Open(prefix.key(workFile{name: filename}))
	if os.IsNotExist(err) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	defer file.Close()
	cfg, _, err := image.DecodeConfig(file)
	if err != nil {
		return "", "", err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > collaborativeMaxDecodeSide || cfg.Height > collaborativeMaxDecodeSide || int64(cfg.Width)*int64(cfg.Height) > collaborativeMaxDecodePixels {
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
	if err := a.files.MkdirAll(prefix.key(workFile{preview: true}), 0700); err != nil {
		return "", "", err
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
		path := prefix.key(workFile{name, true})
		out, err := a.files.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		encodeErr := jpeg.Encode(out, oriented, &jpeg.Options{Quality: 82})
		if encodeErr == nil {
			encodeErr = out.Sync()
		}
		closeErr := out.Close()
		if encodeErr != nil {
			_ = a.files.Remove(path)
			return encodeErr
		}
		if closeErr != nil {
			_ = a.files.Remove(path)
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
			_ = a.files.Remove(prefix.key(workFile{name, true}))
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
	if j.ActivityID <= 0 || j.ResourceID <= 0 {
		return fmt.Errorf("invalid preview job")
	}
	var lookup, update string
	switch j.Scope {
	case "individual":
		lookup = `SELECT w.filename,w.preview_filename FROM works w JOIN students s ON s.id=w.student_id
			WHERE w.id=? AND s.activity_id=?`
		update = `UPDATE works SET preview_filename=? WHERE id=? AND filename=? AND preview_filename=?
			AND student_id IN (SELECT id FROM students WHERE activity_id=?)`
	case "collaborative":
		lookup = `SELECT filename,preview_filename FROM group_assets WHERE id=? AND campaign_id=?`
		update = `UPDATE group_assets SET preview_filename=? WHERE id=? AND filename=? AND preview_filename=? AND campaign_id=?`
	default:
		return fmt.Errorf("unsupported preview scope %q", j.Scope)
	}
	var filename, oldPreview string
	err := a.db.QueryRowContext(ctx, lookup, j.ResourceID, j.ActivityID).Scan(&filename, &oldPreview)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !validPreviewName(filename) || collaborativeExtensionKind(extension(filename)) != "image" {
		return nil
	}
	prefix, err := a.workPrefix(ctx, j.Scope, j.ActivityID)
	if err != nil {
		return err
	}
	const syncPublished = `UPDATE session_publish_items SET preview_filename=?
		WHERE campaign_id=? AND source_asset_id=? AND filename=? AND preview_filename<>?`
	if validPreviewName(oldPreview) && a.previewFileExists(prefix, collaborativePreviewLargeName(oldPreview)) && a.previewFileExists(prefix, oldPreview) {
		if j.Scope == "collaborative" {
			_, err = a.db.ExecContext(ctx, syncPublished, oldPreview, j.ActivityID, j.ResourceID, filename, oldPreview)
		}
		return err
	}
	small, large, err := a.generatePreviewVariants(ctx, prefix, filename)
	if err != nil || small == "" {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			a.removeWorkFilesIfUnreferenced(j.Scope, j.ActivityID, [2]string{"", small})
		}
	}()
	for _, name := range []string{small, large} {
		if err := a.mirrorWork(ctx, prefix.key(workFile{name, true})); err != nil {
			return err
		}
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, update, small, j.ResourceID, filename, oldPreview, j.ActivityID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	if j.Scope == "collaborative" {
		if _, err := tx.ExecContext(ctx, syncPublished, small, j.ActivityID, j.ResourceID, filename, small); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	if oldPreview != "" && oldPreview != small {
		a.removeWorkFilesIfUnreferenced(j.Scope, j.ActivityID, [2]string{"", oldPreview})
	}
	return nil
}

func validPreviewName(name string) bool {
	return name != "" && filepath.Base(name) == name && !strings.HasPrefix(name, ".") && !strings.ContainsAny(name, "\\\x00")
}

func (a *App) previewFileExists(prefix workPrefix, name string) bool {
	if name == "" {
		return false
	}
	info, err := a.files.Stat(prefix.key(workFile{name, true}))
	return err == nil && info.Mode().IsRegular()
}

func (a *App) selectWorkFile(prefix workPrefix, original, stored, size string, download bool) (workFile, string) {
	if !download && validPreviewName(stored) && (size == "preview" || size == "medium") {
		// OSS variants are persisted before the preview name is published.
		if size == "medium" {
			if large := collaborativePreviewLargeName(stored); large != "" && (a.objects != nil || a.previewFileExists(prefix, large)) {
				return workFile{large, true}, "-m"
			}
		}
		if a.objects != nil || a.previewFileExists(prefix, stored) {
			return workFile{stored, true}, "-p"
		}
	}
	return workFile{name: original}, ""
}

// Originals and previews occupy separate namespaces. Check a whole batch in
// one query, then release the SQLite connection before touching any objects.
func (a *App) unreferencedWorkFiles(scope string, id int64, files [][2]string) (map[workFile]struct{}, error) {
	pending := make(map[workFile]struct{})
	var names []string
	for _, pair := range files {
		for _, file := range workFiles(pair[0], pair[1]) {
			if validPreviewName(file.name) {
				pending[file] = struct{}{}
				names = append(names, file.name)
				if file.preview && strings.HasSuffix(file.name, "-large.jpg") {
					names = append(names, strings.TrimSuffix(file.name, "-large.jpg")+"-small.jpg")
				}
			}
		}
	}
	if len(pending) == 0 {
		return nil, nil
	}
	encoded, err := json.Marshal(names)
	if err != nil {
		return nil, err
	}
	refs := `SELECT w.filename,w.preview_filename FROM works w JOIN students s ON s.id=w.student_id WHERE s.activity_id=?2`
	if scope == "collaborative" {
		refs = `SELECT filename,preview_filename FROM group_assets WHERE campaign_id=?2
			UNION ALL SELECT filename,preview_filename FROM session_publish_items WHERE campaign_id=?2`
	}
	rows, err := a.db.Query(`WITH names AS (SELECT value FROM json_each(?1))
		SELECT filename,preview_filename FROM (`+refs+`)
		WHERE filename IN (SELECT value FROM names) OR preview_filename IN (SELECT value FROM names)`, string(encoded), id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var original, preview string
		if err := rows.Scan(&original, &preview); err != nil {
			return nil, err
		}
		for _, file := range workFiles(original, preview) {
			delete(pending, file)
		}
	}
	return pending, rows.Err()
}

func (a *App) removeWorkFilesIfUnreferenced(scope string, id int64, files ...[2]string) bool {
	pending, err := a.unreferencedWorkFiles(scope, id, files)
	if err != nil {
		a.logger.Warn("work cleanup reference check failed", "error", err)
		return false
	}
	if len(pending) == 0 {
		return true
	}
	prefix, err := a.workPrefix(context.Background(), scope, id)
	if err != nil {
		a.logger.Warn("work cleanup session lookup failed", "error", err)
		return false
	}
	complete := true
	for file := range pending {
		if !a.discardWork(prefix.key(file)) {
			complete = false
		}
	}
	return complete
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

func (a *App) serveCollaborativeFile(w http.ResponseWriter, r *http.Request, id int64, original, preview, originalName, mimeType, etag string, versioned bool) {
	if !validPreviewName(original) {
		a.fail(w, r, 404, "文件不存在")
		return
	}
	prefix, ok := a.mediaPrefix(w, r, "collaborative", id)
	if !ok {
		return
	}
	query := r.URL.Query()
	download := query.Get("download") == "1"
	target, suffix := a.selectWorkFile(prefix, original, preview, query.Get("size"), download)
	cacheHeader := "private, no-cache"
	if versioned && query.Get("v") == original && (query.Get("size") == "" || target.preview) {
		cacheHeader = "private, max-age=3600"
	}
	ext := extension(target.name)
	contentType := collaborativeMimeByExt[ext]
	if contentType == "" {
		contentType = mimeType
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	download = download || ext == ".docx"
	if a.objects != nil {
		a.redirectSignedObject(a.objects, w, r, prefix.key(target), originalName, contentType, download, workMediaTTL)
		return
	}
	file, err := a.files.Open(prefix.key(target))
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
	w.Header().Set("ETag", `"`+etag+suffix+`"`)
	w.Header().Set("Cache-Control", cacheHeader)
	http.ServeContent(pacedWriter{ResponseWriter: w, ctx: r.Context(), budget: a.downloadBudget}, r, originalName, info.ModTime(), file)
}
