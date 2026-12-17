package collaborative

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"sweet-camp/internal/identity"
	"sweet-camp/internal/session"
	"sweet-camp/internal/textutil"
)

func cleanSelection(items []DraftItem, cover int64) ([]DraftItem, int64) {
	seen := map[int64]bool{}
	cleaned := make([]DraftItem, 0, len(items))
	for _, it := range items {
		if it.AssetID <= 0 || seen[it.AssetID] {
			continue
		}
		seen[it.AssetID] = true
		cleaned = append(cleaned, DraftItem{
			AssetID: it.AssetID,
			Role:    ValidShowcaseRole(it.Role),
			Caption: textutil.Truncate(it.Caption, 300),
		})
	}
	if cover > 0 && !seen[cover] {
		cover = 0
	}
	return cleaned, cover
}

var ErrOptimisticLock = errors.New("草稿或所选素材已更新，请刷新页面后重新核对")
var ErrAssetMissing = errors.New("所选素材已移除或不再属于本组，请刷新后核对草稿")
var ErrAssetNotReviewed = errors.New("请先将新选的学生作品加入草稿并保存，核对内容后再发布")

// A March group uses only its own station. The shared finale can collect
// work across stations. Ordinary courses can still share teacher materials.
const collaborativeDraftAssetSQL = AssetLocationSQL + `
	JOIN session_showcases sh ON sh.id=? AND sh.campaign_id=a.campaign_id
	WHERE a.campaign_id=? AND a.deleted_by_student=0
		AND (sh.scope='camp'
			OR (sh.station_id=st.id AND (sh.group_id=g.id OR (a.scope='group' AND a.group_id IS NULL AND a.student_id IS NULL)))
			OR (a.student_id IS NULL AND NOT EXISTS (
				SELECT 1 FROM collaborative_sessions c WHERE c.id=a.campaign_id AND c.historical=1)))`

func collaborativePublishAsset(ctx context.Context, tx *sql.Tx, showcaseID, campaignID, assetID int64) (Asset, error) {
	var a Asset
	err := tx.QueryRowContext(ctx, `SELECT a.id,COALESCE(a.student_id,0),a.kind,a.title,a.body,a.filename,a.preview_filename,a.original_name,a.mime_type
		FROM group_assets a`+collaborativeDraftAssetSQL+` AND a.id=?`, showcaseID, campaignID, assetID).Scan(
		&a.ID, &a.StudentID, &a.Kind, &a.Title, &a.Body, &a.Filename, &a.PreviewFilename, &a.OriginalName, &a.MimeType)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrAssetMissing
	}
	return a, err
}

func SaveShowcaseDraft(ctx context.Context, db *sql.DB, showcase Showcase, expectedVersion int64, items []DraftItem, now time.Time) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := SaveShowcaseDraftTx(ctx, tx, showcase, expectedVersion, items, now); err != nil {
		return err
	}
	return tx.Commit()
}

func SaveShowcaseDraftTx(ctx context.Context, tx *sql.Tx, showcase Showcase, expectedVersion int64, items []DraftItem, now time.Time) error {
	cleaned, cover := cleanSelection(items, showcase.DraftCoverAssetID)
	encoded, err := json.Marshal(cleaned)
	if err != nil {
		return err
	}
	itemsJSON := string(encoded)
	if len(cleaned) > 0 {
		var valid int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM json_each(?) item
			JOIN group_assets a ON a.id=json_extract(item.value,'$.asset_id')`+collaborativeDraftAssetSQL,
			itemsJSON, showcase.ID, showcase.CampaignID).Scan(&valid); err != nil {
			return err
		}
		if valid != len(cleaned) {
			return ErrAssetMissing
		}
	}
	res, err := tx.ExecContext(ctx, `UPDATE session_showcases SET
		draft_title=?, draft_summary=?, draft_process=?, draft_reflection=?, draft_cover_asset_id=?, draft_items_json=?, draft_version=draft_version+1, updated_at=?
		WHERE id=? AND campaign_id=? AND draft_version=? AND campaign_id IN (SELECT id FROM collaborative_sessions WHERE archived=0)`,
		textutil.Truncate(showcase.DraftTitle, 120), showcase.DraftSummary, showcase.DraftProcess, showcase.DraftReflection,
		cover, itemsJSON, now.In(session.Shanghai).Format(time.RFC3339),
		showcase.ID, showcase.CampaignID, expectedVersion)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrOptimisticLock
	}
	return nil
}

// SaveAndPublishShowcase validates the reviewed selection and writes the draft and public snapshot atomically.
func SaveAndPublishShowcase(ctx context.Context, db *sql.DB, camp Campaign, showcase Showcase, expectedVersion int64, items []DraftItem, now time.Time) (int64, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	var scope, savedItems string
	var curVer int64
	if err := tx.QueryRowContext(ctx, `SELECT scope,draft_version,draft_items_json FROM session_showcases WHERE id=? AND campaign_id=?`, showcase.ID, camp.ID).Scan(&scope, &curVer, &savedItems); err != nil {
		return 0, err
	}
	if curVer != expectedVersion {
		return 0, ErrOptimisticLock
	}
	title := textutil.Truncate(strings.TrimSpace(showcase.DraftTitle), 120)
	if title == "" {
		return 0, errors.New("发布前请先填写成果标题")
	}

	cleaned, coverAssetID := cleanSelection(items, showcase.DraftCoverAssetID)
	type resolvedItem struct {
		draft DraftItem
		asset Asset
	}
	resolved := make([]resolvedItem, 0, len(cleaned))
	var imgCount, vidCount int
	var reviewed map[int64]bool
	for _, cleanItem := range cleaned {
		a, err := collaborativePublishAsset(ctx, tx, showcase.ID, camp.ID, cleanItem.AssetID)
		if err != nil {
			return 0, err
		}
		// The draft revision only protects student work already selected when
		// the teacher opened it. Candidates must go through a save first.
		if a.StudentID != 0 {
			if reviewed == nil {
				saved := DecodeDraftItems(savedItems)
				reviewed = make(map[int64]bool, len(saved))
				for _, item := range saved {
					reviewed[item.AssetID] = true
				}
			}
			if !reviewed[a.ID] {
				return 0, ErrAssetNotReviewed
			}
		}
		if a.Kind == "image" {
			imgCount++
		} else if a.Kind == "video" {
			vidCount++
		}
		resolved = append(resolved, resolvedItem{cleanItem, a})
	}
	if scope == "group" {
		if imgCount > camp.MaxPublishImages || vidCount > camp.MaxPublishVideos {
			return 0, fmt.Errorf("小组公开精选最多包含 %d 张图片和 %d 段视频（当前 %d 图、%d 视频）",
				camp.MaxPublishImages, camp.MaxPublishVideos, imgCount, vidCount)
		}
	}
	hasText := strings.TrimSpace(showcase.DraftSummary) != "" || strings.TrimSpace(showcase.DraftProcess) != "" || strings.TrimSpace(showcase.DraftReflection) != ""
	if !hasText && len(resolved) == 0 {
		return 0, errors.New("发布需要至少包含一段文字说明或一件素材")
	}

	encoded, err := json.Marshal(cleaned)
	if err != nil {
		return 0, err
	}
	nowStr := now.In(session.Shanghai).Format(time.RFC3339)

	var nextVer int
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(version_no),0)+1 FROM session_publish_versions WHERE showcase_id=?", showcase.ID).Scan(&nextVer); err != nil {
		return 0, err
	}
	vres, err := tx.ExecContext(ctx, `INSERT INTO session_publish_versions (campaign_id,showcase_id,version_no,title,summary,process_note,reflection_note,published_at)
		VALUES (?,?,?,?,?,?,?,?)`, camp.ID, showcase.ID, nextVer, title, showcase.DraftSummary, showcase.DraftProcess, showcase.DraftReflection, nowStr)
	if err != nil {
		return 0, err
	}
	verID, err := vres.LastInsertId()
	if err != nil {
		return 0, err
	}
	coverPublicID := ""
	for idx, item := range resolved {
		pubID := identity.Token()[:24]
		if item.asset.ID == coverAssetID && item.asset.Kind == "image" {
			coverPublicID = pubID
		}
		if coverPublicID == "" && item.asset.Kind == "image" {
			coverPublicID = pubID
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO session_publish_items (
			version_id,campaign_id,source_asset_id,public_id,role,kind,title,body,caption,filename,preview_filename,original_name,mime_type,sort_order
		) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			verID, camp.ID, item.asset.ID, pubID, item.draft.Role, item.asset.Kind,
			item.asset.Title, item.asset.Body, item.draft.Caption, item.asset.Filename, item.asset.PreviewFilename, item.asset.OriginalName, item.asset.MimeType, idx); err != nil {
			return 0, err
		}
	}
	if coverPublicID != "" {
		if _, err := tx.ExecContext(ctx, "UPDATE session_publish_versions SET cover_public_id=? WHERE id=?", coverPublicID, verID); err != nil {
			return 0, err
		}
	}
	res, err := tx.ExecContext(ctx, `UPDATE session_showcases SET
		draft_title=?, draft_summary=?, draft_process=?, draft_reflection=?, draft_cover_asset_id=?, draft_items_json=?, draft_version=draft_version+1, published_version_id=?, updated_at=?
		WHERE id=? AND campaign_id=? AND draft_version=? AND campaign_id IN (SELECT id FROM collaborative_sessions WHERE archived=0)`,
		title, showcase.DraftSummary, showcase.DraftProcess, showcase.DraftReflection,
		coverAssetID, string(encoded), verID, nowStr, showcase.ID, camp.ID, expectedVersion)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, ErrOptimisticLock
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return verID, nil
}
