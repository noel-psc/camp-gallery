package database

import (
	"context"
	"database/sql"

	"sweet-camp/internal/jobs"
	"sweet-camp/internal/media"
)

func enqueuePreviewMigrationJob(ctx context.Context, tx *sql.Tx, scope string, activityID, resourceID int64) error {
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM jobs
		WHERE kind='preview' AND scope=? AND activity_id=? AND resource_id=?`, scope, activityID, resourceID).Scan(&exists); err != nil {
		return err
	}
	if exists > 0 {
		return nil
	}
	_, err := jobs.Enqueue(ctx, tx, jobs.Job{Kind: "preview", Scope: scope, ActivityID: activityID, ResourceID: resourceID})
	return err
}

// migratePreviews adds derivative columns and queues every historical image.
// It is safe to rerun: columns are checked and jobs are deduplicated by target.
func migratePreviews(tx *sql.Tx) error {
	ctx := context.Background()
	for _, table := range []string{"works", "group_assets", "session_publish_items"} {
		if err := EnsureColumn(tx, table, "preview_filename", "TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	}

	rows, err := tx.QueryContext(ctx, `SELECT w.id,s.activity_id,w.filename
		FROM works w JOIN students s ON s.id=w.student_id
		WHERE w.filename<>'' AND w.preview_filename=''`)
	if err != nil {
		return err
	}
	type individualPreview struct {
		id, activityID int64
		filename       string
	}
	var individual []individualPreview
	for rows.Next() {
		var p individualPreview
		if err := rows.Scan(&p.id, &p.activityID, &p.filename); err != nil {
			rows.Close()
			return err
		}
		if media.Kind(media.Extension(p.filename)) == "image" {
			individual = append(individual, p)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, p := range individual {
		if err := enqueuePreviewMigrationJob(ctx, tx, "individual", p.activityID, p.id); err != nil {
			return err
		}
	}

	rows, err = tx.QueryContext(ctx, `SELECT id,campaign_id,filename,preview_filename
		FROM group_assets WHERE filename<>'' AND (preview_filename='' OR preview_filename NOT LIKE '%-small.jpg')`)
	if err != nil {
		return err
	}
	type collaborativePreview struct {
		id, campaignID    int64
		filename, preview string
	}
	var collaborative []collaborativePreview
	for rows.Next() {
		var p collaborativePreview
		if err := rows.Scan(&p.id, &p.campaignID, &p.filename, &p.preview); err != nil {
			rows.Close()
			return err
		}
		if media.Kind(media.Extension(p.filename)) == "image" {
			collaborative = append(collaborative, p)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, p := range collaborative {
		if err := enqueuePreviewMigrationJob(ctx, tx, "collaborative", p.campaignID, p.id); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE session_publish_items
		SET preview_filename=(SELECT a.preview_filename FROM group_assets a WHERE a.id=session_publish_items.source_asset_id)
		WHERE source_asset_id IS NOT NULL AND preview_filename='' AND EXISTS (
			SELECT 1 FROM group_assets a WHERE a.id=session_publish_items.source_asset_id AND a.preview_filename<>''
		)`)
	return err
}
