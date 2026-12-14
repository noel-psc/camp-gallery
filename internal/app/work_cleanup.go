package app

import (
	"context"
	"encoding/json"
	"strings"
)

func (a *App) unreferencedWorkFiles(scope string, id int64, files [][2]string) (map[workFile]struct{}, error) {
	pending := make(map[workFile]struct{})
	var names []string
	for _, pair := range files {
		for _, file := range workFiles(pair[0], pair[1]) {
			if validPreviewName(file.name) {
				pending[file] = struct{}{}
				names = append(names, file.name)
				if file.preview && strings.HasSuffix(file.name, "-large.jpg") {
					names = append(names, strings.TrimSuffix(file.name, "-large.jpg")+"-small.jpg")
				}
			}
		}
	}
	if len(pending) == 0 {
		return nil, nil
	}
	encoded, err := json.Marshal(names)
	if err != nil {
		return nil, err
	}
	refs := `SELECT w.filename,w.preview_filename FROM works w JOIN students s ON s.id=w.student_id WHERE s.activity_id=?2`
	if scope == "collaborative" {
		refs = `SELECT filename,preview_filename FROM group_assets WHERE campaign_id=?2
			UNION ALL SELECT filename,preview_filename FROM session_publish_items WHERE campaign_id=?2`
	}
	rows, err := a.db.Query(`WITH names AS (SELECT value FROM json_each(?1))
		SELECT filename,preview_filename FROM (`+refs+`)
		WHERE filename IN (SELECT value FROM names) OR preview_filename IN (SELECT value FROM names)`, string(encoded), id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var original, preview string
		if err := rows.Scan(&original, &preview); err != nil {
			return nil, err
		}
		for _, file := range workFiles(original, preview) {
			delete(pending, file)
		}
	}
	return pending, rows.Err()
}

func (a *App) removeWorkFilesIfUnreferenced(scope string, id int64, files ...[2]string) bool {
	pending, err := a.unreferencedWorkFiles(scope, id, files)
	if err != nil {
		a.logger.Warn("work cleanup reference check failed", "error", err)
		return false
	}
	if len(pending) == 0 {
		return true
	}
	prefix, err := a.workPrefix(context.Background(), scope, id)
	if err != nil {
		a.logger.Warn("work cleanup session lookup failed", "error", err)
		return false
	}
	complete := true
	for file := range pending {
		if !a.discardWork(prefix.key(file)) {
			complete = false
		}
	}
	return complete
}
