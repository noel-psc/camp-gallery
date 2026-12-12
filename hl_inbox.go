package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"strconv"
)

const hlInboxPageSize = 24

type hlInboxPager struct {
	Total, Page, Pages           int
	CurrentURL, PrevURL, NextURL string
}

// Count and list must agree on which assets are visible, including soft deletes.
func (f HLAssetFilter) where() (string, []any) {
	where := " WHERE a.campaign_id=? AND a.deleted_by_student=0"
	args := []any{f.CampaignID}
	if f.StudentID > 0 {
		where += " AND a.student_id=?"
		args = append(args, f.StudentID)
	}
	if f.GroupID > 0 {
		where += " AND a.group_id=?"
		args = append(args, f.GroupID)
	}
	if f.StationID > 0 {
		where += " AND a.station_id=?"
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

func paginateHLInbox(ctx context.Context, db *sql.DB, f HLAssetFilter, rawPage string) (hlInboxPager, error) {
	var p hlInboxPager
	where, args := f.where()
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM hl_assets a"+where, args...).Scan(&p.Total); err != nil {
		return p, err
	}
	p.Pages = max(1, (p.Total+hlInboxPageSize-1)/hlInboxPageSize)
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
		return "/admin/hl/inbox?" + q.Encode()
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

type hlInboxItem struct {
	ID, StationID int64
	Kind          string
}

// Read only the fields needed for selection, preserving the teacher's form order.
func hlInboxSelection(ctx context.Context, tx *sql.Tx, campaignID int64, ids []int64) ([]hlInboxItem, error) {
	encoded, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT a.id, a.station_id, a.kind
		FROM json_each(?) sel JOIN hl_assets a ON a.id=sel.value
		WHERE a.campaign_id=? AND a.deleted_by_student=0 ORDER BY sel.key`, string(encoded), campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	selected := make([]hlInboxItem, 0, len(ids))
	for rows.Next() {
		var ast hlInboxItem
		if err := rows.Scan(&ast.ID, &ast.StationID, &ast.Kind); err != nil {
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
func (a *App) addHLInboxDrafts(ctx context.Context, campaignID int64, ids []int64, targetStationID int64, role string) (int64, int, error) {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	selected, err := hlInboxSelection(ctx, tx, campaignID, ids)
	if err != nil {
		return 0, 0, err
	}
	byStation := make(map[int64][]hlInboxItem)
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
	itemRole := validShowcaseRole(role)
	now := a.now()
	for _, sid := range stations {
		sh, err := getHLShowcaseByStation(ctx, tx, campaignID, sid)
		if err != nil {
			return 0, 0, err
		}
		items := decodeHLDraftItems(sh.DraftItemsJSON)
		index := make(map[int64]int, len(items))
		for i, item := range items {
			index[item.AssetID] = i
		}
		before := changed
		for _, ast := range byStation[sid] {
			if i, exists := index[ast.ID]; exists {
				// Only the explicit single-item role operation may change an existing entry.
				if role != "" && items[i].Role != itemRole {
					items[i].Role = itemRole
					changed++
				}
				continue
			}
			items = append(items, HLDraftItem{AssetID: ast.ID, Role: itemRole})
			if sh.DraftCoverAssetID == 0 && ast.Kind == "image" {
				sh.DraftCoverAssetID = ast.ID
			}
			changed++
		}
		if changed == before {
			continue
		}
		ensureHLDraftTitle(&sh)
		if err := saveHLShowcaseDraft(ctx, tx, sh, sh.DraftVersion, items, now); err != nil {
			return 0, 0, err
		}
	}
	return stations[0], changed, tx.Commit()
}
