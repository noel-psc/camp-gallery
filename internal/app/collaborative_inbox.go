package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"strconv"

	"sweet-camp/internal/collaborative"
)

const collaborativeInboxPageSize = 24

// Start both pickers with the same counts as the live stream. Only stations
// that collect work have a showcase, including the optional camp finale.
func (a *App) loadCollaborativeEditorStations(ctx context.Context, page *collaborativePage) error {
	views, _, _, _, err := a.loadCollaborativeRouteBundle(ctx, page.Campaign, false)
	if err != nil {
		return err
	}
	progress, err := a.liveCampaign(ctx, page.Campaign.ID)
	if err != nil {
		return err
	}
	page.GroupPublished = progress.GroupPublished
	page.Progress = make(map[int64]liveStation, len(progress.Stations))
	for _, station := range progress.Stations {
		page.Progress[station.ID] = station
	}
	page.Stations = views[:0]
	for _, view := range views {
		if _, ok := page.Progress[view.Station.ID]; !ok {
			continue
		}
		page.Stations = append(page.Stations, view)
		if view.Station.ID == page.Showcase.StationID {
			page.Current = view
		}
	}
	return nil
}

type collaborativeInboxPager struct {
	Total, Page, Pages           int
	CurrentURL, PrevURL, NextURL string
}

func paginateCollaborativeInbox(ctx context.Context, db *sql.DB, f collaborative.AssetFilter, rawPage string) (collaborativeInboxPager, error) {
	var p collaborativeInboxPager
	where, args := f.Where()
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM group_assets a"+collaborative.AssetLocationSQL+where, args...).Scan(&p.Total); err != nil {
		return p, err
	}
	p.Pages = max(1, (p.Total+collaborativeInboxPageSize-1)/collaborativeInboxPageSize)
	page, _ := strconv.Atoi(rawPage)
	p.Page = min(p.Pages, max(1, page))

	q := url.Values{"campaign": {strconv.FormatInt(f.CampaignID, 10)}}
	if f.StationID > 0 {
		q.Set("station", strconv.FormatInt(f.StationID, 10))
	}
	if f.GroupID > 0 {
		q.Set("group", strconv.FormatInt(f.GroupID, 10))
	}
	if f.StudentID > 0 {
		q.Set("student", strconv.FormatInt(f.StudentID, 10))
	}
	if f.Kind != "" {
		q.Set("kind", f.Kind)
	}
	if f.Source != "" {
		q.Set("source", f.Source)
	}
	pageURL := func(n int) string {
		q.Set("page", strconv.Itoa(n))
		return "/admin/collaborative/inbox?" + q.Encode()
	}
	p.CurrentURL = pageURL(p.Page)
	if p.Page > 1 {
		p.PrevURL = pageURL(p.Page - 1)
	}
	if p.Page < p.Pages {
		p.NextURL = pageURL(p.Page + 1)
	}
	return p, nil
}

type collaborativeInboxItem struct {
	ID, StationID int64
	Kind          string
	Personal      bool
}

// Read only the fields needed for selection, preserving the teacher's form order.
func collaborativeInboxSelection(ctx context.Context, tx *sql.Tx, campaignID int64, ids []int64) ([]collaborativeInboxItem, error) {
	encoded, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT a.id, st.id, a.kind, a.student_id IS NOT NULL
		FROM json_each(?) sel JOIN group_assets a ON a.id=sel.value`+collaborative.AssetLocationSQL+`
		WHERE a.campaign_id=? AND a.deleted_by_student=0 ORDER BY sel.key`, string(encoded), campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	selected := make([]collaborativeInboxItem, 0, len(ids))
	for rows.Next() {
		var ast collaborativeInboxItem
		if err := rows.Scan(&ast.ID, &ast.StationID, &ast.Kind, &ast.Personal); err != nil {
			return nil, err
		}
		selected = append(selected, ast)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(selected) != len(ids) {
		return nil, sql.ErrNoRows
	}
	return selected, nil
}

// Save each affected draft once. A missing item or version conflict rolls back all stations.
func (a *App) addCollaborativeInboxDrafts(ctx context.Context, campaignID int64, ids []int64, targetStationID int64, role string) (int64, int, error) {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	selected, err := collaborativeInboxSelection(ctx, tx, campaignID, ids)
	if err != nil {
		return 0, 0, err
	}
	byStation := make(map[int64][]collaborativeInboxItem)
	var stations []int64
	for _, ast := range selected {
		sid := ast.StationID
		if targetStationID != 0 {
			sid = targetStationID
		}
		if len(byStation[sid]) == 0 {
			stations = append(stations, sid)
		}
		byStation[sid] = append(byStation[sid], ast)
	}
	changed := 0
	itemRole := collaborative.ValidShowcaseRole(role)
	now := a.now()
	for _, sid := range stations {
		sh, err := collaborative.GetShowcaseByStation(ctx, tx, campaignID, sid)
		if err != nil {
			return 0, 0, err
		}
		items := collaborative.DecodeDraftItems(sh.DraftItemsJSON)
		index := make(map[int64]int, len(items))
		for i, item := range items {
			index[item.AssetID] = i
		}
		before := changed
		for _, ast := range byStation[sid] {
			if ast.Personal && sh.Scope == "group" && ast.StationID != sid {
				return 0, 0, collaborative.ErrAssetMissing
			}
			if i, exists := index[ast.ID]; exists {
				// Only the explicit single-item role operation may change an existing entry.
				if role != "" && items[i].Role != itemRole {
					items[i].Role = itemRole
					changed++
				}
				continue
			}
			items = append(items, collaborative.DraftItem{AssetID: ast.ID, Role: itemRole})
			if sh.DraftCoverAssetID == 0 && ast.Kind == "image" {
				sh.DraftCoverAssetID = ast.ID
			}
			changed++
		}
		if changed == before {
			continue
		}
		ensureCollaborativeDraftTitle(&sh)
		if err := collaborative.SaveShowcaseDraftTx(ctx, tx, sh, sh.DraftVersion, items, now); err != nil {
			return 0, 0, err
		}
	}
	return stations[0], changed, tx.Commit()
}
