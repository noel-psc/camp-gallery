package collaborative

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"sweet-camp/internal/session"
)

func GetShowcaseByStation(ctx context.Context, db collaborativeReader, campaignID, stationID int64) (Showcase, error) {
	var sh Showcase
	var gid, pubID sql.NullInt64
	var finale int
	err := db.QueryRowContext(ctx, `SELECT sh.id,sh.campaign_id,sh.scope,sh.group_id,sh.station_id,
		sh.draft_title,sh.draft_summary,sh.draft_process,sh.draft_reflection,sh.draft_cover_asset_id,sh.draft_items_json,sh.draft_version,sh.published_version_id,sh.updated_at,
		st.station_no,st.name,st.history_order,COALESCE(g.group_no,0),COALESCE(g.name,''),st.is_finale,c.groups_only
		FROM session_showcases sh
		JOIN collaborative_sessions c ON c.id=sh.campaign_id
		JOIN session_stations st ON st.id=sh.station_id AND st.campaign_id=sh.campaign_id
		LEFT JOIN session_groups g ON g.id=sh.group_id AND g.campaign_id=sh.campaign_id
		WHERE sh.campaign_id=? AND sh.station_id=?`, campaignID, stationID).Scan(
		&sh.ID, &sh.CampaignID, &sh.Scope, &gid, &sh.StationID,
		&sh.DraftTitle, &sh.DraftSummary, &sh.DraftProcess, &sh.DraftReflection, &sh.DraftCoverAssetID, &sh.DraftItemsJSON, &sh.DraftVersion, &pubID, &sh.UpdatedAt,
		&sh.StationNo, &sh.StationName, &sh.HistoryOrder, &sh.GroupNo, &sh.GroupName, &finale, &sh.GroupsOnly)
	sh.GroupID = gid.Int64
	sh.PublishedVersionID = pubID.Int64
	sh.IsFinale = finale != 0
	return sh, err
}

func ListShowcases(ctx context.Context, db *sql.DB, campaignID int64) ([]Showcase, error) {
	rows, err := db.QueryContext(ctx, `SELECT sh.id,sh.campaign_id,sh.scope,sh.group_id,sh.station_id,
		sh.draft_title,sh.draft_summary,sh.draft_process,sh.draft_reflection,sh.draft_cover_asset_id,sh.draft_items_json,sh.draft_version,sh.published_version_id,sh.updated_at,
		st.station_no,st.name,st.history_order,COALESCE(g.group_no,0),COALESCE(g.name,''),st.is_finale,c.groups_only
		FROM session_showcases sh
		JOIN collaborative_sessions c ON c.id=sh.campaign_id
		JOIN session_stations st ON st.id=sh.station_id AND st.campaign_id=sh.campaign_id
		LEFT JOIN session_groups g ON g.id=sh.group_id AND g.campaign_id=sh.campaign_id
		WHERE sh.campaign_id=?
		ORDER BY st.history_order ASC, st.station_no ASC`, campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Showcase
	for rows.Next() {
		var sh Showcase
		var gid, pubID sql.NullInt64
		var finale int
		if err := rows.Scan(&sh.ID, &sh.CampaignID, &sh.Scope, &gid, &sh.StationID,
			&sh.DraftTitle, &sh.DraftSummary, &sh.DraftProcess, &sh.DraftReflection, &sh.DraftCoverAssetID, &sh.DraftItemsJSON, &sh.DraftVersion, &pubID, &sh.UpdatedAt,
			&sh.StationNo, &sh.StationName, &sh.HistoryOrder, &sh.GroupNo, &sh.GroupName, &finale, &sh.GroupsOnly); err != nil {
			return nil, err
		}
		sh.GroupID = gid.Int64
		sh.PublishedVersionID = pubID.Int64
		sh.IsFinale = finale != 0
		list = append(list, sh)
	}
	return list, rows.Err()
}

func DecodeDraftItems(raw string) []DraftItem {
	var items []DraftItem
	_ = json.Unmarshal([]byte(raw), &items)
	return items
}

func WithdrawShowcase(ctx context.Context, db *sql.DB, campaignID, showcaseID, expectedPublishedID int64, now time.Time) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var pubID sql.NullInt64
	if err := tx.QueryRowContext(ctx, "SELECT published_version_id FROM session_showcases WHERE id=? AND campaign_id=?", showcaseID, campaignID).Scan(&pubID); err != nil {
		return err
	}
	nowStr := now.In(session.Shanghai).Format(time.RFC3339)
	if !pubID.Valid || pubID.Int64 != expectedPublishedID {
		return ErrOptimisticLock
	}
	if _, err := tx.ExecContext(ctx, "UPDATE session_publish_versions SET withdrawn_at=? WHERE id=?", nowStr, pubID.Int64); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE session_showcases SET published_version_id=NULL, draft_version=draft_version+1, updated_at=? WHERE id=? AND campaign_id=?", nowStr, showcaseID, campaignID); err != nil {
		return err
	}
	return tx.Commit()
}

func LoadPublishedVersionsMap(ctx context.Context, db *sql.DB, campaignID int64, withItems bool) (map[int64]PublishVersion, error) {
	out := map[int64]PublishVersion{}
	rows, err := db.QueryContext(ctx, `SELECT pv.id,pv.campaign_id,pv.showcase_id,pv.version_no,pv.title,pv.summary,pv.process_note,pv.reflection_note,pv.cover_public_id,pv.published_at,pv.withdrawn_at
		FROM session_publish_versions pv
		JOIN session_showcases sh ON sh.published_version_id=pv.id
		WHERE sh.campaign_id=? AND pv.withdrawn_at=''`, campaignID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var v PublishVersion
		if err := rows.Scan(&v.ID, &v.CampaignID, &v.ShowcaseID, &v.VersionNo, &v.Title, &v.Summary, &v.ProcessNote, &v.ReflectionNote, &v.CoverPublicID, &v.PublishedAt, &v.WithdrawnAt); err != nil {
			rows.Close()
			return nil, err
		}
		out[v.ID] = v
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	if !withItems || len(out) == 0 {
		return out, nil
	}
	itemRows, err := db.QueryContext(ctx, `SELECT pi.id,pi.version_id,pi.campaign_id,COALESCE(pi.source_asset_id,0),pi.public_id,pi.role,pi.kind,pi.title,pi.body,pi.caption,pi.filename,pi.preview_filename,pi.original_name,pi.mime_type,pi.sort_order
		FROM session_publish_items pi
		JOIN session_showcases sh ON sh.published_version_id=pi.version_id
		WHERE sh.campaign_id=? ORDER BY pi.version_id ASC, pi.sort_order ASC, pi.id ASC`, campaignID)
	if err != nil {
		return nil, err
	}
	defer itemRows.Close()
	for itemRows.Next() {
		var it PublishItem
		if err := itemRows.Scan(&it.ID, &it.VersionID, &it.CampaignID, &it.SourceAssetID, &it.PublicID, &it.Role, &it.Kind,
			&it.Title, &it.Body, &it.Caption, &it.Filename, &it.PreviewFilename, &it.OriginalName, &it.MimeType, &it.SortOrder); err != nil {
			return nil, err
		}
		v := out[it.VersionID]
		v.Items = append(v.Items, it)
		out[it.VersionID] = v
	}
	return out, itemRows.Err()
}

func GetPublishedVersion(ctx context.Context, db *sql.DB, versionID int64) (PublishVersion, error) {
	var v PublishVersion
	err := db.QueryRowContext(ctx, `SELECT id,campaign_id,showcase_id,version_no,title,summary,process_note,reflection_note,cover_public_id,published_at,withdrawn_at
		FROM session_publish_versions WHERE id=?`, versionID).Scan(
		&v.ID, &v.CampaignID, &v.ShowcaseID, &v.VersionNo, &v.Title, &v.Summary, &v.ProcessNote, &v.ReflectionNote, &v.CoverPublicID, &v.PublishedAt, &v.WithdrawnAt)
	if err != nil {
		return v, err
	}
	rows, err := db.QueryContext(ctx, `SELECT id,version_id,campaign_id,COALESCE(source_asset_id,0),public_id,role,kind,title,body,caption,filename,preview_filename,original_name,mime_type,sort_order
		FROM session_publish_items WHERE version_id=? ORDER BY sort_order ASC, id ASC`, versionID)
	if err != nil {
		return v, err
	}
	defer rows.Close()
	for rows.Next() {
		var it PublishItem
		if err := rows.Scan(&it.ID, &it.VersionID, &it.CampaignID, &it.SourceAssetID, &it.PublicID, &it.Role, &it.Kind,
			&it.Title, &it.Body, &it.Caption, &it.Filename, &it.PreviewFilename, &it.OriginalName, &it.MimeType, &it.SortOrder); err != nil {
			return v, err
		}
		v.Items = append(v.Items, it)
	}
	return v, rows.Err()
}

// getCollaborativePublishedItemByShare enforces 4-way isolation: share_token + active published_version_id + public_id + non-withdrawn.
func GetPublishedItemByShare(ctx context.Context, db *sql.DB, shareToken, publicID string) (PublishItem, error) {
	var it PublishItem
	err := db.QueryRowContext(ctx, `SELECT pi.id,pi.version_id,pi.campaign_id,COALESCE(pi.source_asset_id,0),pi.public_id,pi.role,pi.kind,pi.title,pi.body,pi.caption,pi.filename,pi.preview_filename,pi.original_name,pi.mime_type,pi.sort_order
		FROM session_publish_items pi
		JOIN session_publish_versions pv ON pv.id=pi.version_id
		JOIN session_showcases sh ON sh.published_version_id=pv.id
		JOIN collaborative_sessions c ON c.id=sh.campaign_id
		WHERE c.share_token=? AND pi.public_id=? AND pv.withdrawn_at=''`, shareToken, publicID).Scan(
		&it.ID, &it.VersionID, &it.CampaignID, &it.SourceAssetID, &it.PublicID, &it.Role, &it.Kind,
		&it.Title, &it.Body, &it.Caption, &it.Filename, &it.PreviewFilename, &it.OriginalName, &it.MimeType, &it.SortOrder)
	return it, err
}
