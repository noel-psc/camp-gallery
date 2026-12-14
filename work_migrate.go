package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
)

// Run with camp stopped. Only referenced objects belong in the private bucket;
// staging areas, student tokens, display names and the database never go there.
func migrateWorks(ctx context.Context, dir, mode string, o *workObjects) error {
	if mode != "inventory" && mode != "copy" && mode != "verify" {
		return errors.New("works-oss inventory|copy|verify")
	}
	if mode != "inventory" && o == nil {
		return errors.New("未配置作品桶")
	}
	path, err := filepath.Abs(filepath.Join(dir, "camp.sqlite3"))
	if err != nil {
		return err
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	defer db.Close()
	plan, err := workMigrationPlan(ctx, db)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(filepath.Join(dir, "uploads"))
	if err != nil {
		return err
	}
	defer root.Close()
	var total int64
	var count, copied int
	for session, files := range plan {
		prefix := sessionWorkPrefix(session.projectID, session.sessionNo)
		for file := range files {
			if err := ctx.Err(); err != nil {
				return err
			}
			rel := file.name
			if session.hl {
				rel = filepath.Join("hl", file.name)
			}
			f, err := root.Open(rel)
			if err != nil {
				return fmt.Errorf("项目 %d 第 %d 期的引用文件无法打开", session.projectID, session.sessionNo)
			}
			size, added, err := syncWork(ctx, o, mode, prefix.key(file), f)
			f.Close()
			if err != nil {
				return fmt.Errorf("项目 %d 第 %d 期的作品：%w", session.projectID, session.sessionNo, err)
			}
			count++
			total += size
			if added {
				copied++
			}
		}
	}
	fmt.Printf("%s: objects=%d bytes=%d copied=%d\n", mode, count, total, copied)
	return migrateSharedMaterials(ctx, db, dir, mode, o)
}

type workMigrationSession struct {
	projectID, sessionNo int64
	hl                   bool
}

// Validate every reference and release SQLite before opening files. A published
// snapshot can share an original with its source but use a different preview.
func workMigrationPlan(ctx context.Context, db *sql.DB) (map[workMigrationSession]map[workFile]struct{}, error) {
	rows, err := db.QueryContext(ctx, `WITH refs(kind, activity_id, filename, preview) AS (
 SELECT 'heart',s.activity_id,w.filename,w.preview_filename FROM works w LEFT JOIN students s ON s.id=w.student_id
 UNION ALL SELECT 'hl',campaign_id,filename,preview_filename FROM hl_assets
 UNION ALL SELECT 'hl',campaign_id,filename,preview_filename FROM hl_publish_items
 ) SELECT coalesce(p.id,0),coalesce(ps.session_no,0),r.kind='hl',r.filename,r.preview FROM refs r
 LEFT JOIN project_sessions ps ON ps.kind=r.kind AND ps.activity_id=r.activity_id
 LEFT JOIN projects p ON p.id=ps.project_id AND p.kind=ps.kind
 WHERE r.filename<>'' OR r.preview<>''`)
	if err != nil {
		return nil, fmt.Errorf("读取作品期次失败（旧库请先停服执行 works-oss upgrade）：%w", err)
	}
	defer rows.Close()
	plan := make(map[workMigrationSession]map[workFile]struct{})
	for rows.Next() {
		var session workMigrationSession
		var original, preview string
		if err := rows.Scan(&session.projectID, &session.sessionNo, &session.hl, &original, &preview); err != nil {
			return nil, err
		}
		if session.projectID <= 0 || session.sessionNo <= 0 {
			return nil, errors.New("有作品缺少项目或期次映射，迁移已停止")
		}
		files := plan[session]
		if files == nil {
			files = make(map[workFile]struct{})
			plan[session] = files
		}
		for _, file := range workFiles(original, preview) {
			if file.name == "" {
				continue
			}
			if !validPreviewName(file.name) {
				return nil, errors.New("作品文件路径无效")
			}
			files[file] = struct{}{}
		}
	}
	return plan, rows.Err()
}

func syncWork(ctx context.Context, o *workObjects, mode, key string, f *os.File) (int64, bool, error) {
	if mode == "inventory" {
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			return 0, false, errors.New("原件不可用")
		}
		return info.Size(), false, nil
	}
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		return 0, false, errors.New("原件读取失败")
	}
	want := h.Sum(nil)
	err = o.verify(ctx, key, size, want)
	if mode != "copy" || !errors.Is(err, os.ErrNotExist) {
		return size, false, err
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return 0, false, err
	}
	// Verify the remote bytes against the pre-upload digest, not a second hash
	// of a possibly changed source.
	if err = o.upload(ctx, key, f, size); err != nil {
		return size, false, err
	}
	if err = o.verify(ctx, key, size, want); err != nil {
		return size, false, err
	}
	return size, true, nil
}
