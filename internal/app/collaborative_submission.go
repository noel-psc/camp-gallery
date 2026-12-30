package app

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/session"
	"sweet-camp/internal/textutil"
)

func (a *App) saveCollaborativeSubmission(w http.ResponseWriter, r *http.Request, target collaborativeUploadTarget, started time.Time, field func(string) string, stage string, staged []collaborativeStagedUpload) {
	ctx := r.Context()
	if !a.validCSRF(r, field("csrf")) {
		a.collaborativeUploadError(w, r, 403, "页面已过期，请刷新后重试", "csrf")
		return
	}
	if code, msg := a.resolveCollaborativeUploadTarget(ctx, &target, field); code != 0 {
		name := target.Scope + "_id"
		if code == 403 {
			name = "backfill_confirm"
		}
		a.collaborativeUploadError(w, r, code, msg, name)
		return
	}
	title := textutil.Truncate(field("title"), 100)
	bodyText := strings.TrimSpace(strings.ReplaceAll(field("body"), "\r\n", "\n"))
	if !utf8.ValidString(bodyText) || utf8.RuneCountInString(bodyText) > target.Campaign.MaxTextChars {
		a.collaborativeUploadError(w, r, 400, fmt.Sprintf("文字感想或说明最多 %d 字", target.Campaign.MaxTextChars), "body")
		return
	}
	if len(staged) == 0 && bodyText == "" {
		a.collaborativeUploadError(w, r, 400, "请先选择文件或填写感想文字", "body")
		return
	}
	requestID := field("request_id")
	if !requestPattern.MatchString(requestID) {
		a.collaborativeUploadError(w, r, 400, "上传标识无效，请刷新页面后重试", "request_id")
		return
	}
	if hdr := r.Header.Get("X-Upload-ID"); hdr != "" && hdr != requestID {
		a.collaborativeUploadError(w, r, 400, "上传标识不一致，请刷新页面", "request_id")
		return
	}
	batchID := field("batch_id")
	if batchID == "" {
		batchID = requestID // Native multipart forms send one request for the whole batch.
	} else if !requestPattern.MatchString(batchID) {
		a.collaborativeUploadError(w, r, 400, "批次标识无效，请刷新页面后重试", "batch_id")
		return
	}

	var quota collaborativeBatchQuota
	for i := range staged {
		if err := quota.add(target.Campaign, staged[i].Kind, staged[i].SizeBytes); err != nil {
			a.collaborativeUploadError(w, r, 400, err.Error(), "files")
			return
		}
		if i == 0 {
			staged[i].RequestID = requestID
		} else {
			staged[i].RequestID = requestID + "-" + strconv.Itoa(i)
		}
	}

	created := started.In(session.Shanghai).Format(time.RFC3339Nano)
	var saved []collaborative.Asset
	var prefix workPrefix

	// Avoid thumbnailing or publishing a file twice when a response was lost.
	for i := range staged {
		item := &staged[i]
		assetTitle := title
		if assetTitle == "" {
			assetTitle = textutil.Truncate(item.OriginalName, 100)
		}
		existing, err := collaborative.FindAssetByRequestID(ctx, a.db, target.Campaign.ID, target.Scope, target.StudentID, target.GroupID, item.RequestID)
		if err == nil {
			if item.matches(existing, assetTitle) {
				saved = append(saved, existing)
				continue
			}
			a.collaborativeUploadError(w, r, 409, errCollaborativeDuplicateHashMismatch.Error(), "request_id")
			return
		}
		if !errors.Is(err, sql.ErrNoRows) {
			a.internal(w, r, err)
			return
		}

		if prefix == "" {
			prefix, err = a.workPrefix(ctx, "collaborative", target.Campaign.ID)
			if err == nil && a.objects == nil {
				err = a.files.MkdirAll(prefix.key(workFile{}), 0700)
			}
			if err != nil {
				a.internal(w, r, err)
				return
			}
		}
		published, err := a.publishCollaborativeStagedFile(ctx, stage, target, *item, assetTitle, batchID, created, prefix)
		if err != nil {
			a.collaborativeSaveError(w, r, err)
			return
		}
		saved = append(saved, published)
	}

	if bodyText != "" {
		noteReqID := requestID
		if len(staged) > 0 {
			noteReqID = requestID + "-note"
		}
		noteAsset, err := a.saveCollaborativeNoteAsset(ctx, target, title, bodyText, batchID, noteReqID, created)
		if err != nil {
			a.collaborativeSaveError(w, r, err)
			return
		}
		saved = append(saved, noteAsset)
	}

	a.finishCollaborativeUpload(w, r, target, saved, field("auto_draft") == "1")
}

func (a *App) collaborativeSaveError(w http.ResponseWriter, r *http.Request, err error) {
	var quotaErr *uploadError
	switch {
	case errors.Is(err, errCollaborativeDuplicateHashMismatch):
		a.collaborativeUploadError(w, r, 409, err.Error(), "request_id")
	case errors.Is(err, errCollaborativeBatchTarget):
		a.collaborativeUploadError(w, r, 409, err.Error(), "batch_id")
	case errors.Is(err, errCollaborativeUploadClosed):
		a.fail(w, r, 403, err.Error())
	case errors.As(err, &quotaErr):
		a.collaborativeUploadError(w, r, quotaErr.Code, quotaErr.Message, "files")
	default:
		a.internal(w, r, err)
	}
}
