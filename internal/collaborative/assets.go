package collaborative

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"sweet-camp/internal/session"
)

// Upload locations stay immutable. Personal work follows the student's current
// group, including teacher uploads on their behalf. A failed same-session join
// must not silently fall back to the original group or its station.
const AssetLocationSQL = `
	LEFT JOIN session_students s ON s.id=a.student_id AND s.campaign_id=a.campaign_id
	LEFT JOIN session_groups g ON g.campaign_id=a.campaign_id
		AND g.id=CASE WHEN a.student_id IS NULL THEN a.group_id ELSE s.group_id END
	JOIN session_stations st ON st.campaign_id=a.campaign_id
		AND st.id=CASE WHEN a.student_id IS NULL THEN a.station_id ELSE g.station_id END`

// Count and list must agree on which assets are visible, including soft deletes.
func (f AssetFilter) Where() (string, []any) {
	where := " WHERE a.campaign_id=? AND a.deleted_by_student=0"
	args := []any{f.CampaignID}
	if f.StudentID > 0 {
		where += " AND a.student_id=?"
		args = append(args, f.StudentID)
	}
	if f.GroupID > 0 {
		where += " AND g.id=?"
		args = append(args, f.GroupID)
	}
	if f.StationID > 0 {
		where += " AND st.id=?"
		args = append(args, f.StationID)
	}
	if f.Kind != "" {
		where += " AND a.kind=?"
		args = append(args, f.Kind)
	}
	if f.Source != "" {
		where += " AND a.source=?"
		args = append(args, f.Source)
	}
	if f.Scope != "" {
		where += " AND a.scope=?"
		args = append(args, f.Scope)
	}
	return where, args
}

func FindAssetByRequestID(ctx context.Context, db *sql.DB, campaignID int64, scope string, studentID, groupID int64, requestID string) (Asset, error) {
	if requestID == "" {
		return Asset{}, sql.ErrNoRows
	}
	var a Asset
	var sid, gid sql.NullInt64
	var deleted int
	err := db.QueryRowContext(ctx, `SELECT id,campaign_id,scope,student_id,group_id,station_id,source,kind,title,body,filename,preview_filename,original_name,mime_type,size_bytes,batch_id,request_id,content_hash,deleted_by_student,created_at
		FROM group_assets WHERE campaign_id=? AND scope=? AND COALESCE(student_id,0)=? AND COALESCE(group_id,0)=? AND request_id=?`,
		campaignID, scope, studentID, groupID, requestID).Scan(
		&a.ID, &a.CampaignID, &a.Scope, &sid, &gid, &a.StationID, &a.Source, &a.Kind, &a.Title, &a.Body,
		&a.Filename, &a.PreviewFilename, &a.OriginalName, &a.MimeType, &a.SizeBytes, &a.BatchID, &a.RequestID, &a.ContentHash, &deleted, &a.CreatedAt)
	a.StudentID = sid.Int64
	a.GroupID = gid.Int64
	a.DeletedByStudent = deleted != 0
	return a, err
}

// Check the destination and remaining allowance inside the insertion transaction.
// A second request cannot spend the last slot while the first is committing.

type AssetFilter struct {
	CampaignID int64
	StudentID  int64
	GroupID    int64
	StationID  int64
	Kind       string
	Source     string
	Scope      string
	Limit      int
	Offset     int
}

const collaborativeAssetSQL = `SELECT a.id,a.campaign_id,a.scope,a.student_id,g.id,st.id,a.source,a.kind,a.title,a.body,
	a.filename,a.preview_filename,a.original_name,a.mime_type,a.size_bytes,a.batch_id,a.request_id,a.content_hash,a.deleted_by_student,a.created_at,
	COALESCE(s.name,''), COALESCE(s.class_name,''), COALESCE(s.student_code,''),
	COALESCE(g.group_no,0), COALESCE(g.name,''), st.station_no, st.name, st.history_order,
	EXISTS (SELECT 1 FROM session_publish_items pi JOIN session_showcases sh ON sh.published_version_id=pi.version_id
		WHERE pi.source_asset_id=a.id AND pi.campaign_id=a.campaign_id AND sh.campaign_id=a.campaign_id)
	FROM group_assets a` + AssetLocationSQL

func ListAssets(ctx context.Context, db collaborativeReader, f AssetFilter) ([]Asset, error) {
	where, args := f.Where()
	query := collaborativeAssetSQL + where + " ORDER BY a.id DESC"
	if f.Limit > 0 {
		query += " LIMIT ? OFFSET ?"
		args = append(args, f.Limit, f.Offset)
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Asset
	for rows.Next() {
		a, err := scanCollaborativeAsset(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, a)
	}
	return list, rows.Err()
}

func GetAsset(ctx context.Context, db *sql.DB, campaignID, assetID int64) (Asset, error) {
	return scanCollaborativeAsset(db.QueryRowContext(ctx, collaborativeAssetSQL+`
		WHERE a.campaign_id=? AND a.id=? AND a.deleted_by_student=0`, campaignID, assetID))
}

func scanCollaborativeAsset(row interface{ Scan(...any) error }) (Asset, error) {
	var a Asset
	var sid, gid sql.NullInt64
	var deleted, pub int
	err := row.Scan(
		&a.ID, &a.CampaignID, &a.Scope, &sid, &gid, &a.StationID, &a.Source, &a.Kind, &a.Title, &a.Body,
		&a.Filename, &a.PreviewFilename, &a.OriginalName, &a.MimeType, &a.SizeBytes, &a.BatchID, &a.RequestID, &a.ContentHash, &deleted, &a.CreatedAt,
		&a.StudentName, &a.ClassName, &a.StudentCode, &a.GroupNo, &a.GroupName, &a.StationNo, &a.StationName, &a.HistoryOrder, &pub)
	a.StudentID = sid.Int64
	a.GroupID = gid.Int64
	a.DeletedByStudent = deleted != 0
	a.IsPublished = pub != 0
	return a, err
}

// UpdateStudentAsset invalidates every review of the changed work, including
// selections in other groups and the camp finale. Published items are snapshots.
func UpdateStudentAsset(ctx context.Context, db *sql.DB, student Student, original Asset, title, body string, now time.Time) error {
	if original.Title == title && original.Body == body {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE group_assets SET title=?, body=?
		WHERE id=? AND student_id=? AND campaign_id=? AND deleted_by_student=0
		AND filename=? AND title=? AND body=?
		AND EXISTS (SELECT 1 FROM session_students WHERE id=? AND token=?)`,
		title, body, original.ID, student.ID, student.CampaignID, original.Filename, original.Title, original.Body, student.ID, student.Token)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	if _, err := tx.ExecContext(ctx, `UPDATE session_showcases SET draft_version=draft_version+1, updated_at=?
		WHERE campaign_id=? AND (draft_cover_asset_id=? OR EXISTS (
			SELECT 1 FROM json_each(session_showcases.draft_items_json) item WHERE json_extract(item.value,'$.asset_id')=?
		))`, now.In(session.Shanghai).Format(time.RFC3339), student.CampaignID, original.ID, original.ID); err != nil {
		return err
	}
	return tx.Commit()
}

func DeleteStudentAsset(ctx context.Context, db *sql.DB, student Student, assetID int64, versionFilename string) (softDeleted bool, removedFiles []string, err error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, nil, err
	}
	defer tx.Rollback()
	var filename, previewFilename, kind string
	err = tx.QueryRowContext(ctx, `SELECT a.filename,a.preview_filename,a.kind FROM group_assets a
		JOIN session_students s ON s.id=a.student_id
		WHERE a.id=? AND a.student_id=? AND a.campaign_id=? AND a.deleted_by_student=0 AND s.token=?`,
		assetID, student.ID, student.CampaignID, student.Token).Scan(&filename, &previewFilename, &kind)
	if err != nil {
		return false, nil, err
	}
	if kind != "note" && filename != versionFilename {
		return false, nil, errors.New("stale_version")
	}
	var refs int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM session_publish_items WHERE source_asset_id=?", assetID).Scan(&refs); err != nil {
		return false, nil, err
	}
	if refs > 0 {
		if _, err := tx.ExecContext(ctx, "UPDATE group_assets SET deleted_by_student=1 WHERE id=? AND student_id=?", assetID, student.ID); err != nil {
			return false, nil, err
		}
		if err := tx.Commit(); err != nil {
			return false, nil, err
		}
		return true, nil, nil
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM group_assets WHERE id=? AND student_id=?", assetID, student.ID); err != nil {
		return false, nil, err
	}
	if err := tx.Commit(); err != nil {
		return false, nil, err
	}
	if filename != "" {
		removedFiles = append(removedFiles, filename)
	}
	if previewFilename != "" {
		removedFiles = append(removedFiles, previewFilename)
	}
	return false, removedFiles, nil
}
