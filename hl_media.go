package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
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
	hlThumbMaxSide    = 960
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

func (a *App) generateHLThumbnail(ctx context.Context, srcPath, ext, dstDir string) (string, error) {
	if ext != ".jpg" && ext != ".jpeg" && ext != ".png" {
		// WebP skips server-side thumbnailing to preserve zero external deps and low memory.
		return "", nil
	}
	select {
	case a.thumbSlots <- struct{}{}:
		defer func() { <-a.thumbSlots }()
	case <-ctx.Done():
		return "", ctx.Err()
	}

	file, err := os.Open(srcPath)
	if err != nil {
		return "", err
	}
	defer file.Close()

	cfg, _, err := image.DecodeConfig(file)
	if err != nil {
		return "", err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > hlMaxDecodeSide || cfg.Height > hlMaxDecodeSide || int64(cfg.Width)*int64(cfg.Height) > hlMaxDecodePixels {
		return "", errors.New("image dimensions exceed thumbnail decode safety limit")
	}
	orient := 1
	if ext == ".jpg" || ext == ".jpeg" {
		orient = readJPEGExifOrientation(file)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	src, _, err := image.Decode(file)
	if err != nil {
		return "", err
	}

	bounds := src.Bounds()
	srcW, srcH := bounds.Dx(), bounds.Dy()
	if srcW <= 0 || srcH <= 0 {
		return "", errors.New("empty decoded image")
	}
	dstW, dstH := srcW, srcH
	if srcW > hlThumbMaxSide || srcH > hlThumbMaxSide {
		if srcW >= srcH {
			dstW = hlThumbMaxSide
			dstH = max(1, srcH*hlThumbMaxSide/srcW)
		} else {
			dstH = hlThumbMaxSide
			dstW = max(1, srcW*hlThumbMaxSide/srcH)
		}
	}

	scaled := downscaleNRGBA(src, dstW, dstH)
	oriented := applyExifOrientation(scaled, orient)

	thumbName := randomID() + ".jpg"
	thumbPath := filepath.Join(dstDir, thumbName)
	out, err := os.OpenFile(thumbPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	encodeErr := jpeg.Encode(out, oriented, &jpeg.Options{Quality: 82})
	if encodeErr == nil {
		encodeErr = out.Sync()
	}
	closeErr := out.Close()
	if encodeErr != nil {
		_ = os.Remove(thumbPath)
		return "", encodeErr
	}
	if closeErr != nil {
		_ = os.Remove(thumbPath)
		return "", closeErr
	}
	return thumbName, nil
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

func (a *App) hlFileReferenced(ctx context.Context, name string) (bool, error) {
	if name == "" {
		return false, nil
	}
	var count int
	if err := a.db.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM hl_assets WHERE filename=? OR preview_filename=?) +
		(SELECT count(*) FROM hl_publish_items WHERE filename=? OR preview_filename=?)`,
		name, name, name, name).Scan(&count); err != nil {
		return true, err
	}
	return count > 0, nil
}

func (a *App) removeHLFileIfUnreferenced(names ...string) {
	for _, name := range names {
		if name == "" || filepath.Base(name) != name || strings.HasPrefix(name, ".") {
			continue
		}
		ref, err := a.hlFileReferenced(context.Background(), name)
		if err != nil || ref {
			continue
		}
		if err := a.hlFiles.Remove(name); err != nil && !os.IsNotExist(err) {
			a.logger.Warn("hl orphan cleanup failed", "file", name, "error", err)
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
		var names []string
		if data, err := os.ReadFile(filepath.Join(folder, "manifest.json")); err == nil && json.Unmarshal(data, &names) == nil {
			for _, name := range names {
				if filepath.Base(name) != name || len(strings.TrimSuffix(name, extension(name))) != 48 || !hlAllowedExtension(extension(name)) {
					continue
				}
				a.removeHLFileIfUnreferenced(name)
			}
		}
		if err := os.RemoveAll(folder); err != nil {
			a.logger.Warn("hl staging cleanup failed", "error", err)
		}
	}
}

func (a *App) serveHLFile(w http.ResponseWriter, r *http.Request, filename, originalName, mimeType string, download bool, cacheHeader, etag string) {
	if filepath.Base(filename) != filename || strings.HasPrefix(filename, ".") {
		a.fail(w, r, 404, "文件不存在")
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
	ext := extension(filename)
	contentType := hlMimeByExt[ext]
	if contentType == "" {
		contentType = mimeType
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	disposition := "inline"
	if download || ext == ".docx" {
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
