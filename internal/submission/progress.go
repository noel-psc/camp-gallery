package submission

import (
	"context"
	"database/sql"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/roster"
)

type Progress struct {
	Submitted int
	Assets    int
}

// Follow the student's current group after reassignment. Shared work counts as
// material for its group, never as a submission by each group member.
const GroupProgressSQL = `SELECT g.id AS group_id,count(DISTINCT s.id) AS submitted,count(*) AS assets,
	count(*) FILTER (WHERE a.scope='group') AS group_assets
	FROM group_assets a` + collaborative.AssetLocationSQL + `
	WHERE a.campaign_id=? AND a.deleted_by_student=0 AND g.id IS NOT NULL
	GROUP BY g.id`

func ByGroup(ctx context.Context, db *sql.DB, campaign int64) (map[int64]Progress, error) {
	rows, err := db.QueryContext(ctx, `SELECT group_id,submitted,assets FROM (`+GroupProgressSQL+`)`, campaign)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := make(map[int64]Progress, roster.MaxGroups)
	for rows.Next() {
		var id int64
		var p Progress
		if err := rows.Scan(&id, &p.Submitted, &p.Assets); err != nil {
			return nil, err
		}
		counts[id] = p
	}
	return counts, rows.Err()
}

func Matches(filter string, count int) bool {
	return filter == "" || filter == "submitted" && count > 0 || filter == "missing" && count == 0
}
