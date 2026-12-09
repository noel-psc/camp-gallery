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
		return 403, "当前活动已归档，请先勾选“归档期补录确认”后再提交"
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

	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "application/x-www-form-urlencoded") {
		a.handleHLNoteForm(w, r, target, started)
		return
	}

	select {
	case a.uploadQueue <- struct{}{}:
		defer func() { <-a.uploadQueue }()
	default:
		w.Header().Set("Retry-After", "5")
		a.fail(w, r, 429, "当前上传人数较多，请稍候再试，已选文件会保留")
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
	maxFilesPerReq := target.Campaign.MaxSubmitImages + target.Campaign.MaxSubmitVideos + 2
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
			a.fail(w, r, 400, "单次提交文件数量过多，请分批上传")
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
				a.fail(w, r, 400, fmt.Sprintf("感想或说明文字不能超过 %d 字", target.Campaign.MaxTextChars))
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
			a.fail(w, r, 400, "上传字段无效或文件数量超出限制")
			return
		}
		origName := truncate(filepath.Base(strings.ReplaceAll(part.FileName(), "\\", "/")), 255)
		ext := extension(origName)
		if !hlAllowedExtension(ext) {
			part.Close()
			a.fail(w, r, 400, "支持 JPG/JPEG、PNG、WebP 图片，MP4/MOV/WebM 视频及 DOCX 文档")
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
			a.fail(w, r, 400, "文件内容与扩展名不匹配，请选择有效的原始图片、视频或 DOCX")
			return
		}
		if int64(n) > maxFileBytes {
			file.Close()
			part.Close()
			a.fail(w, r, 413, limitMsg)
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
			a.fail(w, r, 413, limitMsg)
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
				a.fail(w, r, 400, err.Error())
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

	if !a.validCSRF(r, fields["csrf"]) {
		a.fail(w, r, 403, "页面已过期，请刷新后重试")
		return
	}
	if code, msg := a.resolveHLUploadTarget(ctx, &target, func(k string) string { return fields[k] }); code != 0 {
		a.fail(w, r, code, msg)
		return
	}
	title := truncate(fields["title"], 100)
	bodyText := strings.TrimSpace(strings.ReplaceAll(fields["body"], "\r\n", "\n"))
	if bodyText != "" {
		if !utf8.ValidString(bodyText) || utf8.RuneCountInString(bodyText) > target.Campaign.MaxTextChars {
			a.fail(w, r, 400, fmt.Sprintf("文字感想或说明最多 %d 字", target.Campaign.MaxTextChars))
			return
		}
	}
	if len(staged) == 0 && bodyText == "" {
		a.fail(w, r, 400, "请先选择图片/视频，或填写感想文字")
		return
	}
	requestID := fields["request_id"]
	if !requestPattern.MatchString(requestID) {
		a.fail(w, r, 400, "上传标识无效，请刷新页面后重试")
		return
	}
	if hdr := r.Header.Get("X-Upload-ID"); hdr != "" && hdr != requestID {
		a.fail(w, r, 400, "上传标识不一致，请刷新页面")
		return
	}
	batchID := fields["batch_id"]
	if batchID != "" && !requestPattern.MatchString(batchID) {
		batchID = ""
	}

	for i := range staged {
		if i == 0 {
			staged[i].RequestID = requestID
		} else {
			staged[i].RequestID = requestID + "-" + strconv.Itoa(i)
		}
	}

	created := started.In(shanghai).Format(time.RFC3339Nano)
	var saved []HLAsset

	// Process files outside DB transactions: idempotency, batch limit check, thumbnailing, publish move.
	for i := range staged {
		item := &staged[i]
		existing, err := findHLAssetByRequestID(ctx, a.db, target.Campaign.ID, target.Scope, target.StudentID, target.GroupID, item.RequestID)
		if err == nil {
			if existing.ContentHash == item.Hash && !existing.DeletedByStudent {
				saved = append(saved, existing)
				continue
			}
			a.fail(w, r, 409, "此文件上传标识与已提交内容不一致，请重新选择后重试")
			return
		}
		if !errors.Is(err, sql.ErrNoRows) {
			a.internal(w, r, err)
			return
		}

		if err := a.checkHLBatchQuota(ctx, target, batchID, item.Kind, item.SizeBytes); err != nil {
			a.fail(w, r, 400, err.Error())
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

		assetTitle := title
		if assetTitle == "" {
			assetTitle = truncate(item.OriginalName, 100)
		}
		published, err := a.publishHLStagedFile(ctx, stage, target, *item, assetTitle, batchID, created)
		if err != nil {
			if errors.Is(err, errHLDuplicateHashMismatch) {
				a.fail(w, r, 409, err.Error())
				return
			}
			if errors.Is(err, errHLUploadClosed) {
				a.fail(w, r, 403, err.Error())
				return
			}
			a.internal(w, r, err)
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
			if errors.Is(err, errHLDuplicateHashMismatch) {
				a.fail(w, r, 409, err.Error())
				return
			}
			if errors.Is(err, errHLUploadClosed) {
				a.fail(w, r, 403, err.Error())
				return
			}
			a.internal(w, r, err)
			return
		}
		saved = append(saved, noteAsset)
	}

	if target.AllowAutoDraft && fields["auto_draft"] == "1" && len(saved) > 0 {
		if err := a.appendAssetsToDraft(ctx, target.Campaign.ID, target.StationID, saved, a.now()); err != nil {
			a.logger.Warn("auto append draft failed", "station_id", target.StationID, "error", err)
		}
	}

	if wantsJSON(r) {
		writeJSON(w, 200, map[string]any{
			"ok":       true,
			"count":    len(saved),
			"assets":   saved,
			"redirect": target.RedirectURL,
		})
		return
	}
	http.Redirect(w, r, target.RedirectURL, 303)
}

func hlFileLimit(camp HLCampaign, serverMax int64, kind string) (int64, string) {
	var maxMB int64 = 20
	var label string
	switch kind {
	case "image":
		maxMB = camp.MaxImageMB
		label = fmt.Sprintf("单张图片不能超过 %d MB", maxMB)
	case "video":
		maxMB = camp.MaxVideoMB
		label = fmt.Sprintf("单段视频不能超过 %d MB", maxMB)
	default:
		label = "单个文档不能超过 20 MB"
	}
	limit := maxMB << 20
	if limit > serverMax {
		limit = serverMax
	}
	return limit, label
}

func (a *App) checkHLBatchQuota(ctx context.Context, target hlUploadTarget, batchID, kind string, addBytes int64) error {
	if batchID == "" {
		return nil
	}
	imgs, vids, totalBytes, err := batchHLStats(ctx, a.db, target.Campaign.ID, target.Scope, target.StudentID, target.GroupID, batchID)
	if err != nil {
		return err
	}
	if kind == "image" && imgs+1 > target.Campaign.MaxSubmitImages {
		return fmt.Errorf("每次最多提交 %d 张图片", target.Campaign.MaxSubmitImages)
	}
	if kind == "video" && vids+1 > target.Campaign.MaxSubmitVideos {
		return fmt.Errorf("每次最多提交 %d 段视频", target.Campaign.MaxSubmitVideos)
	}
	if totalBytes+addBytes > target.Campaign.MaxSubmitMB<<20 {
		return fmt.Errorf("单次提交总大小不能超过 %d MB", target.Campaign.MaxSubmitMB)
	}
	return nil
}

var errHLDuplicateHashMismatch = errors.New("上传标识已占用，请重新选择后再试")

func (a *App) publishHLStagedFile(ctx context.Context, stage string, target hlUploadTarget, item hlStagedUpload, title, batchID, created string) (HLAsset, error) {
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
		Title:           title,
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
			if existing.ContentHash == item.Hash && !existing.DeletedByStudent {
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
		if existing.ContentHash == hash && !existing.DeletedByStudent {
			return existing, nil
		}
		return HLAsset{}, errHLDuplicateHashMismatch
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
		if lookupErr == nil && existing.ContentHash == hash && !existing.DeletedByStudent {
			return existing, nil
		}
		return HLAsset{}, err
	}
	return asset, nil
}

func (a *App) handleHLNoteForm(w http.ResponseWriter, r *http.Request, target hlUploadTarget, started time.Time) {
	r.Body = http.MaxBytesReader(w, r.Body, int64(target.Campaign.MaxTextChars*4+32768))
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(30 * time.Second))
	if err := r.ParseForm(); err != nil {
		a.fail(w, r, 400, "文字内容过大或格式不正确")
		return
	}
	if !a.validCSRF(r, r.FormValue("csrf")) {
		a.fail(w, r, 403, "页面已过期，请刷新后重试")
		return
	}
	if code, msg := a.resolveHLUploadTarget(r.Context(), &target, r.FormValue); code != 0 {
		a.fail(w, r, code, msg)
		return
	}
	title := truncate(r.FormValue("title"), 100)
	body := strings.TrimSpace(strings.ReplaceAll(r.FormValue("body"), "\r\n", "\n"))
	if body == "" {
		a.fail(w, r, 400, "请填写感想或记录内容")
		return
	}
	if !utf8.ValidString(body) || utf8.RuneCountInString(body) > target.Campaign.MaxTextChars {
		a.fail(w, r, 400, fmt.Sprintf("文字感想或说明最多 %d 字", target.Campaign.MaxTextChars))
		return
	}
	reqID := r.FormValue("request_id")
	if !requestPattern.MatchString(reqID) {
		reqID = randomID()
	}
	batchID := r.FormValue("batch_id")
	if batchID != "" && !requestPattern.MatchString(batchID) {
		batchID = ""
	}
	asset, err := a.saveHLNoteAsset(r.Context(), target, title, body, batchID, reqID, started.In(shanghai).Format(time.RFC3339Nano))
	if err != nil {
		if errors.Is(err, errHLDuplicateHashMismatch) {
			a.fail(w, r, 409, err.Error())
			return
		}
		if errors.Is(err, errHLUploadClosed) {
			a.fail(w, r, 403, err.Error())
			return
		}
		a.internal(w, r, err)
		return
	}
	if target.AllowAutoDraft && r.FormValue("auto_draft") == "1" {
		if err := a.appendAssetsToDraft(r.Context(), target.Campaign.ID, target.StationID, []HLAsset{asset}, a.now()); err != nil {
			a.logger.Warn("auto append note draft failed", "station_id", target.StationID, "error", err)
		}
	}
	if wantsJSON(r) {
		writeJSON(w, 200, map[string]any{"ok": true, "count": 1, "assets": []HLAsset{asset}, "redirect": target.RedirectURL})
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
	for _, ast := range assets {
		items = append(items, HLDraftItem{AssetID: ast.ID, Role: "gallery"})
		if sh.DraftCoverAssetID == 0 && ast.Kind == "image" {
			sh.DraftCoverAssetID = ast.ID
		}
	}
	if sh.DraftTitle == "" {
		if sh.GroupName != "" {
			sh.DraftTitle = sh.GroupName + " · " + sh.StationName + "成果"
		} else {
			sh.DraftTitle = sh.StationName + "全营成果"
		}
	}
	return saveHLShowcaseDraft(ctx, a.db, sh, sh.DraftVersion, items, now)
}
