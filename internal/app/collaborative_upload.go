package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"sweet-camp/internal/identity"
	"sweet-camp/internal/media"
	"sweet-camp/internal/storage"
	"sweet-camp/internal/textutil"
)

func (a *App) handleCollaborativeUpload(w http.ResponseWriter, r *http.Request, target collaborativeUploadTarget) {
	started := a.now()
	if r.ContentLength > a.cfg.MaxUploadBytes {
		a.fail(w, r, 413, "本次上传大小超过服务器上限，请压缩或分批上传")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), a.cfg.UploadTimeout)
	defer cancel()
	r = r.WithContext(ctx)
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Now().Add(a.cfg.UploadTimeout))
	_ = controller.SetWriteDeadline(time.Now().Add(a.cfg.UploadTimeout + time.Minute))

	select {
	case a.uploadQueue <- struct{}{}:
		defer func() { <-a.uploadQueue }()
	default:
		w.Header().Set("Retry-After", "5")
		a.fail(w, r, 429, "当前上传人数较多，请稍候再试，已选文件会保留")
		return
	}

	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/x-www-form-urlencoded") {
		// Each UTF-8 byte can occupy three bytes in a percent-encoded form.
		r.Body = http.MaxBytesReader(w, r.Body, int64(target.Campaign.MaxTextChars*12+32768))
		if err := r.ParseForm(); err != nil {
			a.collaborativeUploadError(w, r, 400, "文字内容过大或格式不正确", "body")
			return
		}
		a.saveCollaborativeSubmission(w, r, target, started, r.PostForm.Get, "", nil)
		return
	}

	isLarge := r.ContentLength > 15<<20
	if isLarge {
		select {
		case a.largeUploadSlots <- struct{}{}:
			defer func() { <-a.largeUploadSlots }()
		case <-ctx.Done():
			a.fail(w, r, 408, "等待上传超时，请稍后重试")
			return
		}
	}

	select {
	case a.uploadSlots <- struct{}{}:
		defer func() { <-a.uploadSlots }()
	case <-ctx.Done():
		a.fail(w, r, 408, "等待上传超时，请稍后重试")
		return
	}

	a.activeUploads.Add(1)
	defer a.activeUploads.Add(-1)

	reserve := r.ContentLength
	if reserve <= 0 {
		reserve = a.cfg.MaxUploadBytes
	}
	release, err := a.reserveDisk(reserve)
	if err != nil {
		a.fail(w, r, 507, err.Error())
		return
	}
	defer release()

	r.Body = http.MaxBytesReader(w, r.Body, a.cfg.MaxUploadBytes)
	r.Body = struct {
		io.Reader
		io.Closer
	}{pacedReader{ctx: ctx, reader: r.Body, budget: a.requestUploadBudget(r)}, r.Body}

	reader, err := r.MultipartReader()
	if err != nil {
		a.fail(w, r, 400, "请选择照片、视频或填写感想后再上传")
		return
	}
	stage, err := os.MkdirTemp(filepath.Join(a.cfg.DataDir, "uploads", "collaborative", ".staging"), "upload-")
	if err != nil {
		a.internal(w, r, err)
		return
	}
	defer os.RemoveAll(stage)

	fields := map[string]string{}
	var staged []collaborativeStagedUpload
	var totalFields int64
	failRead := func(err error) {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			a.fail(w, r, 413, fmt.Sprintf("本次上传超过上限（%d MB），请分批上传", target.Campaign.MaxSubmitMB))
		} else if ctx.Err() != nil {
			a.fail(w, r, 408, "上传等待超时，请检查网络后重试")
		} else {
			a.fail(w, r, 400, "文件传输未完成，请检查网络后重试")
		}
	}

	maxTextBytes := int64(target.Campaign.MaxTextChars*4 + 1024)
	for parts := 0; ; parts++ {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			failRead(err)
			return
		}
		if parts >= collaborativeMaxFiles+12 {
			part.Close()
			a.collaborativeUploadError(w, r, 400, "单次提交文件数量过多，请分批上传", "files")
			return
		}
		if part.FileName() == "" {
			limit := int64(8192)
			if part.FormName() == "body" || part.FormName() == "article" {
				limit = maxTextBytes
			}
			value, err := io.ReadAll(io.LimitReader(part, limit+1))
			part.Close()
			if err != nil {
				failRead(err)
				return
			}
			totalFields += int64(len(value))
			if int64(len(value)) > limit || totalFields > maxTextBytes+32768 {
				a.collaborativeUploadError(w, r, 400, fmt.Sprintf("感想或说明文字不能超过 %d 字", target.Campaign.MaxTextChars), "body")
				return
			}
			fields[part.FormName()] = string(value)
			continue
		}
		if !a.validCSRF(r, fields["csrf"]) {
			part.Close()
			a.fail(w, r, 403, "页面已过期，请刷新后重新上传")
			return
		}
		if (part.FormName() != "files" && part.FormName() != "file") || len(staged) >= collaborativeMaxFiles {
			part.Close()
			a.collaborativeUploadError(w, r, 400, "上传字段无效或文件数量超出限制", "files")
			return
		}
		origName := textutil.Truncate(filepath.Base(strings.ReplaceAll(part.FileName(), "\\", "/")), 255)
		ext := media.Extension(origName)
		if !collaborativeAllowedExtension(ext) {
			part.Close()
			a.collaborativeUploadError(w, r, 400, "支持 JPG/JPEG、PNG、WebP 图片，MP4/MOV/WebM 视频及 DOCX 文档", "files")
			return
		}
		kind := media.Kind(ext)
		maxFileBytes, limitMsg := collaborativeFileLimit(target.Campaign, a.cfg.MaxUploadBytes, kind)
		filename := identity.Token() + ext
		stagePath := filepath.Join(stage, filename)
		file, err := os.OpenFile(stagePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			part.Close()
			a.internal(w, r, err)
			return
		}

		header := make([]byte, 512)
		n, readErr := io.ReadFull(part, header)
		if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
			file.Close()
			part.Close()
			failRead(readErr)
			return
		}
		if n == 0 || !acceptedHeader(ext, header[:n]) {
			file.Close()
			part.Close()
			a.collaborativeUploadError(w, r, 400, "文件内容与扩展名不匹配，请选择有效的原始图片、视频或 DOCX", "files")
			return
		}
		if int64(n) > maxFileBytes {
			file.Close()
			part.Close()
			a.collaborativeUploadError(w, r, 413, limitMsg, "files")
			return
		}

		hash := sha256.New()
		var first bytes.Buffer
		first.Write(header[:n])
		limited := io.LimitReader(part, maxFileBytes-int64(n)+1)
		written, copyErr := io.CopyBuffer(io.MultiWriter(file, hash), io.MultiReader(&first, limited), make([]byte, 64<<10))
		if copyErr == nil && written > maxFileBytes {
			file.Close()
			part.Close()
			a.collaborativeUploadError(w, r, 413, limitMsg, "files")
			return
		}
		if copyErr == nil {
			copyErr = file.Sync()
		}
		closeErr := file.Close()
		part.Close()
		if copyErr == nil {
			copyErr = closeErr
		}
		if copyErr != nil {
			if errors.Is(copyErr, syscall.ENOSPC) {
				a.fail(w, r, 507, "存储空间已满，请联系老师")
			} else {
				failRead(copyErr)
			}
			return
		}
		if ext == ".docx" {
			if err := media.ValidateDOCX(stagePath); err != nil {
				a.collaborativeUploadError(w, r, 400, err.Error(), "files")
				return
			}
		}
		staged = append(staged, collaborativeStagedUpload{
			Kind:         kind,
			OriginalName: origName,
			Filename:     filename,
			MimeType:     storage.MediaType(ext),
			SizeBytes:    written,
			Hash:         hex.EncodeToString(hash.Sum(nil)),
			StagePath:    stagePath,
		})
	}

	a.saveCollaborativeSubmission(w, r, target, started, func(k string) string { return fields[k] }, stage, staged)
}
