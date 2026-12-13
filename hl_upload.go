package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

type hlUploadTarget struct {
	Campaign               HLCampaign
	Scope                  string // student | group | camp
	StudentID              int64
	StudentToken           string
	GroupID                int64
	StationID              int64
	Source                 string // student | teacher_for_student | teacher_group | teacher_camp
	IsTeacher              bool
	RequireBackfillConfirm bool
	RedirectURL            string
	AllowAutoDraft         bool
}

func (a *App) resolveHLUploadTarget(ctx context.Context, target *hlUploadTarget, getField func(string) string) (int, string) {
	if target.RequireBackfillConfirm && getField("backfill_confirm") != "1" {
		return 403, "本期活动已归档，请刷新教师代传页，勾选“确认补录到本期活动”后再提交。"
	}
	if !target.IsTeacher {
		return 0, ""
	}
	switch target.Scope {
	case "student":
		if target.StudentID == 0 {
			sid, err := parseID(getField("student_id"))
			if err != nil {
				return 400, "请选择要代传的学生"
			}
			st, err := getHLStudentByID(ctx, a.db, target.Campaign.ID, sid)
			if err != nil {
				return 404, "所选学生不存在"
			}
			grp, err := getHLGroupByNo(ctx, a.db, target.Campaign.ID, st.GroupNo)
			if err != nil {
				return 404, "所选学生小组不存在"
			}
			target.StudentID = st.ID
			target.GroupID = grp.ID
			target.StationID = grp.StationID
		}
	case "group":
		if target.GroupID == 0 {
			gid, err := parseID(getField("group_id"))
			if err != nil {
				return 400, "请选择目标小组"
			}
			var stationID int64
			err = a.db.QueryRowContext(ctx, "SELECT station_id FROM hl_groups WHERE campaign_id=? AND id=?", target.Campaign.ID, gid).Scan(&stationID)
			if err != nil {
				return 404, "所选小组不存在"
			}
			target.GroupID = gid
			target.StationID = stationID
		}
	case "camp":
		if target.StationID == 0 {
			st, err := getHLStationByNo(ctx, a.db, target.Campaign.ID, 10)
			if err != nil {
				return 404, "永坪全营站点不存在"
			}
			target.StationID = st.ID
		}
	}
	return 0, ""
}

type hlStagedUpload struct {
	Kind         string
	OriginalName string
	Filename     string
	ThumbName    string
	MimeType     string
	SizeBytes    int64
	Hash         string
	StagePath    string
	ThumbPath    string
	RequestID    string
}

const hlMaxDocMB = 20

// Both upload pages use the same extension mapping and limits as the receiver.
type hlUploadLimits struct {
	Accept, Formats                  string
	MaxImageMB, MaxVideoMB, MaxDocMB int64
	MaxFiles                         int
}

func (c HLCampaign) maxUploadFiles() int {
	return c.MaxSubmitImages + c.MaxSubmitVideos + 2
}

var hlUploadAccept, hlUploadFormats = func() (string, string) {
	formats := make(map[string]string, len(hlMimeByExt))
	exts := make([]string, 0, len(hlMimeByExt))
	for ext := range hlMimeByExt {
		formats[ext] = hlExtensionKind(ext)
		exts = append(exts, ext)
	}
	slices.Sort(exts)
	encoded, _ := json.Marshal(formats)
	return strings.Join(exts, ","), string(encoded)
}()

func (p hlPage) UploadLimits() hlUploadLimits {
	return hlUploadLimits{
		Accept:     hlUploadAccept,
		Formats:    hlUploadFormats,
		MaxImageMB: min(p.Campaign.MaxImageMB, p.MaxUploadMB),
		MaxVideoMB: min(p.Campaign.MaxVideoMB, p.MaxUploadMB),
		MaxDocMB:   min(hlMaxDocMB, p.MaxUploadMB),
		MaxFiles:   p.Campaign.maxUploadFiles(),
	}
}

func (a *App) hlUploadError(w http.ResponseWriter, r *http.Request, status int, msg, field string) {
	if wantsJSON(r) {
		writeAPIError(w, status, msg, field)
		return
	}
	a.hlFail(w, r, "", status, msg)
}

func (a *App) handleHLUpload(w http.ResponseWriter, r *http.Request, target hlUploadTarget) {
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
			a.hlUploadError(w, r, 400, "文字内容过大或格式不正确", "body")
			return
		}
		a.saveHLSubmission(w, r, target, started, r.PostForm.Get, "", nil)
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
	}{pacedReader{ctx: ctx, reader: r.Body, budget: a.uploadBudget}, r.Body}

	reader, err := r.MultipartReader()
	if err != nil {
		a.fail(w, r, 400, "请选择照片、视频或填写感想后再上传")
		return
	}
	stage, err := os.MkdirTemp(filepath.Join(a.cfg.DataDir, "uploads", "hl", ".staging"), "upload-")
	if err != nil {
		a.internal(w, r, err)
		return
	}
	defer os.RemoveAll(stage)

	fields := map[string]string{}
	var staged []hlStagedUpload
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
	maxFilesPerReq := target.Campaign.maxUploadFiles()
	for parts := 0; ; parts++ {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			failRead(err)
			return
		}
		if parts >= maxFilesPerReq+12 {
			part.Close()
			a.hlUploadError(w, r, 400, "单次提交文件数量过多，请分批上传", "files")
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
				a.hlUploadError(w, r, 400, fmt.Sprintf("感想或说明文字不能超过 %d 字", target.Campaign.MaxTextChars), "body")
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
		if (part.FormName() != "files" && part.FormName() != "file") || len(staged) >= maxFilesPerReq {
			part.Close()
			a.hlUploadError(w, r, 400, "上传字段无效或文件数量超出限制", "files")
			return
		}
		origName := truncate(filepath.Base(strings.ReplaceAll(part.FileName(), "\\", "/")), 255)
		ext := extension(origName)
		if !hlAllowedExtension(ext) {
			part.Close()
			a.hlUploadError(w, r, 400, "支持 JPG/JPEG、PNG、WebP 图片，MP4/MOV/WebM 视频及 DOCX 文档", "files")
			return
		}
		kind := hlExtensionKind(ext)
		maxFileBytes, limitMsg := hlFileLimit(target.Campaign, a.cfg.MaxUploadBytes, kind)
		filename := randomID() + ext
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
			a.hlUploadError(w, r, 400, "文件内容与扩展名不匹配，请选择有效的原始图片、视频或 DOCX", "files")
			return
		}
		if int64(n) > maxFileBytes {
			file.Close()
			part.Close()
			a.hlUploadError(w, r, 413, limitMsg, "files")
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
			a.hlUploadError(w, r, 413, limitMsg, "files")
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
			if err := validateDOCX(stagePath); err != nil {
				a.hlUploadError(w, r, 400, err.Error(), "files")
				return
			}
		}
		staged = append(staged, hlStagedUpload{
			Kind:         kind,
			OriginalName: origName,
			Filename:     filename,
			MimeType:     hlMimeByExt[ext],
			SizeBytes:    written,
			Hash:         hex.EncodeToString(hash.Sum(nil)),
			StagePath:    stagePath,
		})
	}

	a.saveHLSubmission(w, r, target, started, func(k string) string { return fields[k] }, stage, staged)
}

func (a *App) saveHLSubmission(w http.ResponseWriter, r *http.Request, target hlUploadTarget, started time.Time, field func(string) string, stage string, staged []hlStagedUpload) {
	ctx := r.Context()
	if !a.validCSRF(r, field("csrf")) {
		a.hlUploadError(w, r, 403, "页面已过期，请刷新后重试", "csrf")
		return
	}
	if code, msg := a.resolveHLUploadTarget(ctx, &target, field); code != 0 {
		name := target.Scope + "_id"
		if code == 403 {
			name = "backfill_confirm"
		}
		a.hlUploadError(w, r, code, msg, name)
		return
	}
	title := truncate(field("title"), 100)
	bodyText := strings.TrimSpace(strings.ReplaceAll(field("body"), "\r\n", "\n"))
	if !utf8.ValidString(bodyText) || utf8.RuneCountInString(bodyText) > target.Campaign.MaxTextChars {
		a.hlUploadError(w, r, 400, fmt.Sprintf("文字感想或说明最多 %d 字", target.Campaign.MaxTextChars), "body")
		return
	}
	if len(staged) == 0 && bodyText == "" {
		a.hlUploadError(w, r, 400, "请先选择文件或填写感想文字", "body")
		return
	}
	requestID := field("request_id")
	if !requestPattern.MatchString(requestID) {
		a.hlUploadError(w, r, 400, "上传标识无效，请刷新页面后重试", "request_id")
		return
	}
	if hdr := r.Header.Get("X-Upload-ID"); hdr != "" && hdr != requestID {
		a.hlUploadError(w, r, 400, "上传标识不一致，请刷新页面", "request_id")
		return
	}
	batchID := field("batch_id")
	if batchID == "" {
		batchID = requestID // Native multipart forms send one request for the whole batch.
	} else if !requestPattern.MatchString(batchID) {
		a.hlUploadError(w, r, 400, "批次标识无效，请刷新页面后重试", "batch_id")
		return
	}

	var quota hlBatchQuota
	for i := range staged {
		if err := quota.add(target.Campaign, staged[i].Kind, staged[i].SizeBytes); err != nil {
			a.hlUploadError(w, r, 400, err.Error(), "files")
			return
		}
		if i == 0 {
			staged[i].RequestID = requestID
		} else {
			staged[i].RequestID = requestID + "-" + strconv.Itoa(i)
		}
	}

	created := started.In(shanghai).Format(time.RFC3339Nano)
	var saved []HLAsset

	// Avoid thumbnailing or publishing a file twice when a response was lost.
	for i := range staged {
		item := &staged[i]
		assetTitle := title
		if assetTitle == "" {
			assetTitle = truncate(item.OriginalName, 100)
		}
		existing, err := findHLAssetByRequestID(ctx, a.db, target.Campaign.ID, target.Scope, target.StudentID, target.GroupID, item.RequestID)
		if err == nil {
			if item.matches(existing, assetTitle) {
				saved = append(saved, existing)
				continue
			}
			a.hlUploadError(w, r, 409, errHLDuplicateHashMismatch.Error(), "request_id")
			return
		}
		if !errors.Is(err, sql.ErrNoRows) {
			a.internal(w, r, err)
			return
		}

		if item.Kind == "image" {
			thumbName, thumbErr := a.generateHLThumbnail(ctx, item.StagePath, extension(item.Filename), stage)
			if thumbErr != nil {
				a.logger.Warn("hl thumbnail skipped", "file", item.Filename, "error", thumbErr)
			} else if thumbName != "" {
				item.ThumbName = thumbName
				item.ThumbPath = filepath.Join(stage, thumbName)
			}
		}

		published, err := a.publishHLStagedFile(ctx, stage, target, *item, assetTitle, batchID, created)
		if err != nil {
			a.hlSaveError(w, r, err)
			return
		}
		saved = append(saved, published)
	}

	if bodyText != "" {
		noteReqID := requestID
		if len(staged) > 0 {
			noteReqID = requestID + "-note"
		}
		noteAsset, err := a.saveHLNoteAsset(ctx, target, title, bodyText, batchID, noteReqID, created)
		if err != nil {
			a.hlSaveError(w, r, err)
			return
		}
		saved = append(saved, noteAsset)
	}

	a.finishHLUpload(w, r, target, saved, field("auto_draft") == "1")
}

func (a *App) hlSaveError(w http.ResponseWriter, r *http.Request, err error) {
	var quotaErr *uploadError
	switch {
	case errors.Is(err, errHLDuplicateHashMismatch):
		a.hlUploadError(w, r, 409, err.Error(), "request_id")
	case errors.Is(err, errHLBatchTarget):
		a.hlUploadError(w, r, 409, err.Error(), "batch_id")
	case errors.Is(err, errHLUploadClosed):
		a.fail(w, r, 403, err.Error())
	case errors.As(err, &quotaErr):
		a.hlUploadError(w, r, quotaErr.Code, quotaErr.Message, "files")
	default:
		a.internal(w, r, err)
	}
}

func (item hlStagedUpload) matches(existing HLAsset, title string) bool {
	return !existing.DeletedByStudent && existing.Kind == item.Kind && existing.ContentHash == item.Hash &&
		existing.OriginalName == item.OriginalName && existing.Title == title
}

func hlFileLimit(camp HLCampaign, serverMax int64, kind string) (int64, string) {
	var maxMB int64 = hlMaxDocMB
	var label string
	switch kind {
	case "image":
		maxMB = camp.MaxImageMB
		label = fmt.Sprintf("单张图片不能超过 %d MB", maxMB)
	case "video":
		maxMB = camp.MaxVideoMB
		label = fmt.Sprintf("单段视频不能超过 %d MB", maxMB)
	default:
		label = fmt.Sprintf("单个文档不能超过 %d MB", maxMB)
	}
	limit := maxMB << 20
	if limit > serverMax {
		limit = serverMax
	}
	return limit, label
}

type hlBatchQuota struct {
	files, images, videos int
	bytes                 int64
}

func (q *hlBatchQuota) add(c HLCampaign, kind string, size int64) error {
	if kind == "note" {
		return nil
	}
	q.files++
	q.bytes += size
	switch kind {
	case "image":
		q.images++
	case "video":
		q.videos++
	}
	switch {
	case q.images > c.MaxSubmitImages:
		return &uploadError{400, fmt.Sprintf("每次最多提交 %d 张图片", c.MaxSubmitImages)}
	case q.videos > c.MaxSubmitVideos:
		return &uploadError{400, fmt.Sprintf("每次最多提交 %d 段视频", c.MaxSubmitVideos)}
	case q.files > c.maxUploadFiles():
		return &uploadError{400, fmt.Sprintf("每次最多提交 %d 个文件", c.maxUploadFiles())}
	case q.bytes > c.MaxSubmitMB<<20:
		return &uploadError{400, fmt.Sprintf("单次提交总大小不能超过 %d MB", c.MaxSubmitMB)}
	}
	return nil
}

var errHLDuplicateHashMismatch = errors.New("上传标识与已提交内容不一致，请重新选择后再试")
var errHLBatchTarget = errors.New("本批作品的提交对象已变更，请切回原来的学生或小组后重试")

func (a *App) publishHLStagedFile(ctx context.Context, stage string, target hlUploadTarget, item hlStagedUpload, assetTitle, batchID, created string) (HLAsset, error) {
	journal := []string{item.Filename}
	if item.ThumbName != "" {
		journal = append(journal, item.ThumbName)
	}
	encoded, err := json.Marshal(journal)
	if err != nil {
		return HLAsset{}, err
	}
	if err := os.WriteFile(filepath.Join(stage, "manifest.json"), encoded, 0600); err != nil {
		return HLAsset{}, err
	}
	dstDir := filepath.Join(a.cfg.DataDir, "uploads", "hl")
	if err := os.Rename(item.StagePath, filepath.Join(dstDir, item.Filename)); err != nil {
		return HLAsset{}, err
	}
	if item.ThumbPath != "" {
		if err := os.Rename(item.ThumbPath, filepath.Join(dstDir, item.ThumbName)); err != nil {
			_ = os.Remove(filepath.Join(dstDir, item.Filename))
			return HLAsset{}, err
		}
	}
	asset := HLAsset{
		CampaignID:      target.Campaign.ID,
		Scope:           target.Scope,
		StudentID:       target.StudentID,
		GroupID:         target.GroupID,
		StationID:       target.StationID,
		Source:          target.Source,
		Kind:            item.Kind,
		Title:           assetTitle,
		Filename:        item.Filename,
		PreviewFilename: item.ThumbName,
		OriginalName:    item.OriginalName,
		MimeType:        item.MimeType,
		SizeBytes:       item.SizeBytes,
		BatchID:         batchID,
		RequestID:       item.RequestID,
		ContentHash:     item.Hash,
		CreatedAt:       created,
	}
	if err := insertHLAssetForTarget(ctx, a.db, target, &asset, a.now()); err != nil {
		a.removeHLFileIfUnreferenced(item.Filename, item.ThumbName)
		if errors.Is(err, errHLUploadClosed) {
			return HLAsset{}, err
		}
		existing, lookupErr := findHLAssetByRequestID(ctx, a.db, target.Campaign.ID, target.Scope, target.StudentID, target.GroupID, item.RequestID)
		if lookupErr == nil {
			if item.matches(existing, assetTitle) {
				return existing, nil
			}
			return HLAsset{}, errHLDuplicateHashMismatch
		}
		return HLAsset{}, err
	}
	return asset, nil
}

func (a *App) saveHLNoteAsset(ctx context.Context, target hlUploadTarget, title, body, batchID, requestID, created string) (HLAsset, error) {
	sum := sha256.Sum256([]byte(title + "\x00" + body))
	hash := hex.EncodeToString(sum[:])
	if existing, err := findHLAssetByRequestID(ctx, a.db, target.Campaign.ID, target.Scope, target.StudentID, target.GroupID, requestID); err == nil {
		if existing.Kind == "note" && existing.ContentHash == hash && !existing.DeletedByStudent {
			return existing, nil
		}
		return HLAsset{}, errHLDuplicateHashMismatch
	} else if !errors.Is(err, sql.ErrNoRows) {
		return HLAsset{}, err
	}
	if title == "" {
		title = "我的感想记录"
	}
	asset := HLAsset{
		CampaignID:  target.Campaign.ID,
		Scope:       target.Scope,
		StudentID:   target.StudentID,
		GroupID:     target.GroupID,
		StationID:   target.StationID,
		Source:      target.Source,
		Kind:        "note",
		Title:       title,
		Body:        body,
		BatchID:     batchID,
		RequestID:   requestID,
		ContentHash: hash,
		CreatedAt:   created,
	}
	if err := insertHLAssetForTarget(ctx, a.db, target, &asset, a.now()); err != nil {
		if errors.Is(err, errHLUploadClosed) {
			return HLAsset{}, err
		}
		existing, lookupErr := findHLAssetByRequestID(ctx, a.db, target.Campaign.ID, target.Scope, target.StudentID, target.GroupID, requestID)
		if lookupErr == nil {
			if existing.Kind == "note" && existing.ContentHash == hash && !existing.DeletedByStudent {
				return existing, nil
			}
			return HLAsset{}, errHLDuplicateHashMismatch
		}
		return HLAsset{}, err
	}
	return asset, nil
}

func (a *App) finishHLUpload(w http.ResponseWriter, r *http.Request, target hlUploadTarget, saved []HLAsset, autoDraft bool) {
	warning := ""
	if target.AllowAutoDraft && autoDraft {
		if err := a.appendAssetsToDraft(r.Context(), target.Campaign.ID, target.StationID, saved, a.now()); err != nil {
			a.logger.Warn("auto append draft failed", "station_id", target.StationID, "error", err)
			warning = "请到素材收集箱核对并补选，作品无需重新上传。"
		}
	}
	if wantsJSON(r) {
		ids := make([]struct{ ID int64 }, len(saved))
		for i := range saved {
			ids[i].ID = saved[i].ID
		}
		writeJSON(w, 200, map[string]any{"ok": true, "count": len(saved), "assets": ids, "redirect": target.RedirectURL, "draft_warning": warning})
		return
	}
	if warning != "" {
		a.hlFail(w, r, "", 409, "素材已保存，但未加入草稿。"+warning)
		return
	}
	http.Redirect(w, r, target.RedirectURL, 303)
}

func (a *App) appendAssetsToDraft(ctx context.Context, campaignID, stationID int64, assets []HLAsset, now time.Time) error {
	sh, err := getHLShowcaseByStation(ctx, a.db, campaignID, stationID)
	if err != nil {
		return err
	}
	items := decodeHLDraftItems(sh.DraftItemsJSON)
	before := len(items)
	for _, ast := range assets {
		if slices.ContainsFunc(items, func(item HLDraftItem) bool { return item.AssetID == ast.ID }) {
			continue
		}
		items = append(items, HLDraftItem{AssetID: ast.ID, Role: "gallery"})
		if sh.DraftCoverAssetID == 0 && ast.Kind == "image" {
			sh.DraftCoverAssetID = ast.ID
		}
	}
	if len(items) == before {
		return nil
	}
	ensureHLDraftTitle(&sh)
	return saveHLShowcaseDraft(ctx, a.db, sh, sh.DraftVersion, items, now)
}

func ensureHLDraftTitle(sh *HLShowcase) {
	if sh.DraftTitle == "" {
		if sh.GroupName != "" {
			sh.DraftTitle = sh.GroupName + " · " + sh.StationName + "成果"
		} else {
			sh.DraftTitle = sh.StationName + "全营成果"
		}
	}
}
