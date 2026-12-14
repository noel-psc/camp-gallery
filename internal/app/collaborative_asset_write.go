package app

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/jobs"
)

func checkCollaborativeBatch(ctx context.Context, tx *sql.Tx, target collaborativeUploadTarget, a *collaborative.Asset) error {
	rows, err := tx.QueryContext(ctx, `SELECT COALESCE(student_id,0), COALESCE(group_id,0), kind, size_bytes, batch_id, deleted_by_student
		FROM group_assets WHERE campaign_id=? AND scope=? AND (batch_id=? OR request_id=?)`,
		target.Campaign.ID, target.Scope, a.BatchID, a.RequestID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var quota collaborativeBatchQuota
	for rows.Next() {
		var studentID, groupID, size int64
		var kind, batchID string
		var deleted bool
		if err := rows.Scan(&studentID, &groupID, &kind, &size, &batchID, &deleted); err != nil {
			return err
		}
		if studentID != target.StudentID || groupID != target.GroupID {
			return errCollaborativeBatchTarget
		}
		if !deleted && batchID == a.BatchID {
			if err := quota.add(target.Campaign, kind, size); err != nil {
				return err
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return quota.add(target.Campaign, a.Kind, a.SizeBytes)
}

var errCollaborativeUploadClosed = errors.New("上传已截止或个人访问码已失效，未能保存")

func insertCollaborativeAssetForTarget(ctx context.Context, db *sql.DB, target collaborativeUploadTarget, a *collaborative.Asset, now time.Time) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var deadline string
	var archived int
	err = tx.QueryRowContext(ctx, `SELECT deadline,archived FROM collaborative_sessions WHERE id=?`, target.Campaign.ID).Scan(&deadline, &archived)
	if err != nil {
		return err
	}
	if target.IsTeacher {
		if archived != 0 && !target.RequireBackfillConfirm {
			return errCollaborativeUploadClosed
		}
	} else {
		freshCamp := collaborative.Campaign{Deadline: deadline, Archived: archived != 0}
		var ok int
		err = tx.QueryRowContext(ctx, `SELECT count(*) FROM session_students WHERE id=? AND token=? AND campaign_id=? AND group_id=?`,
			target.StudentID, target.StudentToken, target.Campaign.ID, target.GroupID).Scan(&ok)
		if err != nil {
			return err
		}
		if ok == 0 || !freshCamp.Editable(now) {
			return errCollaborativeUploadClosed
		}
	}
	if a.BatchID != "" {
		if err := checkCollaborativeBatch(ctx, tx, target, a); err != nil {
			return err
		}
	}
	var id int64
	if err := tx.QueryRowContext(ctx, `UPDATE group_asset_sequence SET last_id=last_id+1 WHERE singleton=1 RETURNING last_id`).Scan(&id); err != nil {
		return err
	}
	var sid, gid sql.NullInt64
	if a.StudentID > 0 {
		sid = sql.NullInt64{Int64: a.StudentID, Valid: true}
	}
	if a.GroupID > 0 {
		gid = sql.NullInt64{Int64: a.GroupID, Valid: true}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO group_assets (
		id,campaign_id,scope,student_id,group_id,station_id,source,kind,title,body,filename,preview_filename,original_name,mime_type,size_bytes,batch_id,request_id,content_hash,created_at
	) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, a.CampaignID, a.Scope, sid, gid, a.StationID, a.Source, a.Kind, a.Title, a.Body,
		a.Filename, a.PreviewFilename, a.OriginalName, a.MimeType, a.SizeBytes, a.BatchID, a.RequestID, a.ContentHash, a.CreatedAt)
	if err != nil {
		return err
	}
	if a.Kind == "image" && a.Filename != "" && a.PreviewFilename == "" {
		if _, err := jobs.Enqueue(ctx, tx, jobs.Job{Kind: "preview", Scope: "collaborative", ActivityID: a.CampaignID, ResourceID: id}); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	a.ID = id
	return nil
}
