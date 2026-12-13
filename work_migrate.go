package main

import (
	"bytes"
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
	rows, err := db.QueryContext(ctx, `SELECT 'heart',s.activity_id,w.filename,w.preview_filename FROM works w JOIN students s ON s.id=w.student_id UNION SELECT 'hl',campaign_id,filename,preview_filename FROM hl_assets UNION SELECT 'hl',campaign_id,filename,preview_filename FROM hl_publish_items`)
	if err != nil {
		return err
	}
	defer rows.Close()
	root, err := os.OpenRoot(filepath.Join(dir, "uploads"))
	if err != nil {
		return err
	}
	defer root.Close()
	seen := map[string]bool{}
	var total int64
	copied := 0
	for rows.Next() {
		var scope, name, preview string
		var id int64
		if err := rows.Scan(&scope, &id, &name, &preview); err != nil {
			return err
		}
		if preview != "" && !validPreviewName(preview) {
			return errors.New("预览路径无效")
		}
		names := hlPreviewNames(preview)
		if name != "" {
			names = append(names, name)
		}
		for _, n := range names {
			if !validPreviewName(n) {
				return errors.New("原件路径无效")
			}
			key := workKey(scope, id, n)
			if seen[key] {
				continue
			}
			seen[key] = true
			rel := n
			if scope == "hl" {
				rel = filepath.Join("hl", n)
			}
			f, err := root.Open(rel)
			if err != nil {
				return fmt.Errorf("第 %d 个引用文件无法打开", len(seen))
			}
			size, added, err := syncWork(ctx, o, mode, key, f)
			f.Close()
			if err != nil {
				return fmt.Errorf("第 %d 个对象：%w", len(seen), err)
			}
			total += size
			if added {
				copied++
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	fmt.Printf("%s: objects=%d bytes=%d copied=%d\n", mode, len(seen), total, copied)
	return nil
}
func syncWork(ctx context.Context, o *workObjects, mode, key string, f *os.File) (int64, bool, error) {
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		return 0, false, errors.New("原件读取失败")
	}
	if mode == "inventory" {
		return size, false, nil
	}
	err = o.verify(ctx, key, size, h.Sum(nil))
	if mode != "copy" || !errors.Is(err, os.ErrNotExist) {
		return size, false, err
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return 0, false, err
	}
	next := sha256.New()
	if err = o.put(ctx, key, io.TeeReader(f, next), size); err != nil {
		return size, false, err
	}
	if !bytes.Equal(next.Sum(nil), h.Sum(nil)) {
		return size, false, errors.New("迁移期间原件已改变")
	}
	return size, true, nil
}
