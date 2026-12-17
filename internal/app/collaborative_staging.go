package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"

	"sweet-camp/internal/collaborative"
)

func (item collaborativeStagedUpload) matches(existing collaborative.Asset, title string) bool {
	return !existing.DeletedByStudent && existing.Kind == item.Kind && existing.ContentHash == item.Hash &&
		existing.OriginalName == item.OriginalName && existing.Title == title
}

func collaborativeFileLimit(camp collaborative.Campaign, serverMax int64, kind string) (int64, string) {
	var maxMB int64 = collaborativeMaxDocMB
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

type collaborativeBatchQuota struct {
	files, images, videos int
	bytes                 int64
}

func (q *collaborativeBatchQuota) add(c collaborative.Campaign, kind string, size int64) error {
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
	case q.files > collaborativeMaxFiles:
		return &uploadError{400, fmt.Sprintf("每次最多提交 %d 个文件", collaborativeMaxFiles)}
	case q.bytes > c.MaxSubmitMB<<20:
		return &uploadError{400, fmt.Sprintf("单次提交总大小不能超过 %d MB", c.MaxSubmitMB)}
	}
	return nil
}

var errCollaborativeDuplicateHashMismatch = errors.New("上传标识与已提交内容不一致，请重新选择后再试")
var errCollaborativeBatchTarget = errors.New("本批作品的提交对象已变更，请恢复原来的选择后重试")

func (a *App) publishCollaborativeStagedFile(ctx context.Context, stage string, target collaborativeUploadTarget, item collaborativeStagedUpload, assetTitle, batchID, created string, prefix workPrefix) (collaborative.Asset, error) {
	journal := uploadJournal{target.Campaign.ID, []string{item.Filename}}
	if err := journal.save(stage); err != nil {
		return collaborative.Asset{}, err
	}
	if err := a.publishStagedWork(ctx, prefix, item.Filename, item.StagePath); err != nil {
		return collaborative.Asset{}, err
	}
	asset := collaborative.Asset{
		CampaignID:   target.Campaign.ID,
		Scope:        target.Scope,
		StudentID:    target.StudentID,
		GroupID:      target.GroupID,
		StationID:    target.StationID,
		Source:       target.Source,
		Kind:         item.Kind,
		Title:        assetTitle,
		Filename:     item.Filename,
		OriginalName: item.OriginalName,
		MimeType:     item.MimeType,
		SizeBytes:    item.SizeBytes,
		BatchID:      batchID,
		RequestID:    item.RequestID,
		ContentHash:  item.Hash,
		CreatedAt:    created,
	}
	if err := insertCollaborativeAssetForTarget(ctx, a.db, target, &asset, a.now()); err != nil {
		a.removeWorkFilesIfUnreferenced("collaborative", target.Campaign.ID, [2]string{item.Filename, ""})
		if errors.Is(err, errCollaborativeUploadClosed) {
			return collaborative.Asset{}, err
		}
		existing, lookupErr := collaborative.FindAssetByRequestID(ctx, a.db, target.Campaign.ID, target.Scope, target.StudentID, target.GroupID, item.RequestID)
		if lookupErr == nil {
			if item.matches(existing, assetTitle) {
				return existing, nil
			}
			return collaborative.Asset{}, errCollaborativeDuplicateHashMismatch
		}
		return collaborative.Asset{}, err
	}
	if asset.Kind == "image" {
		a.worker.Wake()
	}
	return asset, nil
}

func (a *App) saveCollaborativeNoteAsset(ctx context.Context, target collaborativeUploadTarget, title, body, batchID, requestID, created string) (collaborative.Asset, error) {
	sum := sha256.Sum256([]byte(title + "\x00" + body))
	hash := hex.EncodeToString(sum[:])
	if existing, err := collaborative.FindAssetByRequestID(ctx, a.db, target.Campaign.ID, target.Scope, target.StudentID, target.GroupID, requestID); err == nil {
		if existing.Kind == "note" && existing.ContentHash == hash && !existing.DeletedByStudent {
			return existing, nil
		}
		return collaborative.Asset{}, errCollaborativeDuplicateHashMismatch
	} else if !errors.Is(err, sql.ErrNoRows) {
		return collaborative.Asset{}, err
	}
	if title == "" {
		switch {
		case target.Campaign.Historical && target.Scope == "group":
			title = "站点记录"
		case target.Campaign.Historical && target.Scope == "camp":
			title = "全营记录"
		default:
			title = "我的感想记录"
		}
	}
	asset := collaborative.Asset{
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
	if err := insertCollaborativeAssetForTarget(ctx, a.db, target, &asset, a.now()); err != nil {
		if errors.Is(err, errCollaborativeUploadClosed) {
			return collaborative.Asset{}, err
		}
		existing, lookupErr := collaborative.FindAssetByRequestID(ctx, a.db, target.Campaign.ID, target.Scope, target.StudentID, target.GroupID, requestID)
		if lookupErr == nil {
			if existing.Kind == "note" && existing.ContentHash == hash && !existing.DeletedByStudent {
				return existing, nil
			}
			return collaborative.Asset{}, errCollaborativeDuplicateHashMismatch
		}
		return collaborative.Asset{}, err
	}
	return asset, nil
}
