package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"sweet-camp/internal/config"
	"sweet-camp/internal/identity"
	"sweet-camp/internal/storage"
)

const localWorksMarker = ".session-works-v1"

// The DB upgrade has already committed. This marker belongs to the upload
// volume, not user_version: a failed run must resume before serving requests.
func migrateLocalWorks(dir string, db *sql.DB) error {
	root, err := os.OpenRoot(filepath.Join(dir, "uploads"))
	if err != nil {
		return err
	}
	defer root.Close()
	if info, err := root.Lstat(localWorksMarker); err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("本地作品迁移标记无效")
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	plan, err := workMigrationPlan(context.Background(), db)
	if err != nil {
		return err
	}
	// One flat file can belong to several sessions or to both namespaces.
	// Keep every original link until all destinations are accounted for.
	old := make(map[string]struct{})
	for period, files := range plan {
		prefix := sessionWorkPrefix(period.projectID, period.sessionNo)
		for file := range files {
			src := file.name
			if period.collaborative {
				src = filepath.Join("hl", src)
			}
			dst := prefix.key(file)
			if err := linkLegacyWork(root, src, dst); err != nil {
				return fmt.Errorf("迁移本地作品 %s 至 %s 失败：%w", src, dst, err)
			}
			old[src] = struct{}{}
		}
	}
	for name := range old {
		if err := root.Remove(name); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if err := migrateLegacyStaging(root, ""); err != nil {
		return err
	}
	if err := migrateLegacyStaging(root, "hl"); err != nil {
		return err
	}
	marker, err := root.OpenFile(localWorksMarker, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	return marker.Close()
}

func linkLegacyWork(root *os.Root, src, dst string) error {
	original, err := root.Lstat(src)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if original != nil && !original.Mode().IsRegular() {
		return errors.New("旧文件不是普通文件")
	}
	if current, err := root.Lstat(dst); err == nil {
		// Either publication or unlinking may have been interrupted.
		if !current.Mode().IsRegular() || original != nil && !os.SameFile(original, current) {
			return errors.New("目标文件冲突，未覆盖")
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	if original == nil {
		return fmt.Errorf("引用文件缺失：%w", os.ErrNotExist)
	}
	if err := root.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		return err
	}
	return root.Link(src, dst)
}

// Committed names have already left the flat directories. Put interrupted
// publications back with their journal, including old journals without IDs.
func migrateLegacyStaging(root *os.Root, base string) error {
	dir := filepath.Join(base, ".staging")
	staging, err := root.Open(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	entries, err := staging.ReadDir(-1)
	staging.Close()
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "upload-") {
			continue
		}
		folder := filepath.Join(dir, entry.Name())
		info, err := root.Stat(folder)
		if err != nil {
			return err
		}
		data, err := root.ReadFile(filepath.Join(folder, "manifest.json"))
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		var journal uploadJournal
		if journal.decode(data) {
			for _, name := range journal.Files {
				if !validJournalFile(name) {
					continue
				}
				src := filepath.Join(base, name)
				if _, err := root.Lstat(src); os.IsNotExist(err) {
					continue
				}
				if err := linkLegacyWork(root, src, filepath.Join(folder, name)); err != nil {
					return err
				}
				if err := root.Remove(src); err != nil {
					return err
				}
			}
			if err := root.Chtimes(folder, info.ModTime(), info.ModTime()); err != nil {
				return err
			}
		}
		if base != "" {
			if err := root.Rename(folder, filepath.Join("collaborative/.staging", "upload-"+identity.Token())); err != nil {
				return err
			}
		}
	}
	return nil
}

const WorksOSSUsage = "works-oss upgrade、works-oss inventory|copy|verify|prune [works|materials|all] 或 works-oss restore all"

// Run with camp stopped. Inventory also works before any bucket is configured.
func migrateWorks(ctx context.Context, dir, mode string, o, materials *storage.Bucket, scope ...string) error {
	if mode == "restore" {
		if len(scope) != 1 || scope[0] != "all" {
			return errors.New(WorksOSSUsage)
		}
		if _, err := os.Lstat(filepath.Join(dir, "uploads", localWorksMarker)); !os.IsNotExist(err) {
			return errors.New("仅允许在尚未启动过的恢复卷中回填文件")
		}
	} else if (mode != "inventory" && mode != "copy" && mode != "verify" && mode != "prune") || len(scope) > 1 {
		return errors.New(WorksOSSUsage)
	}
	works, shared := o != nil, materials != nil
	if len(scope) == 1 {
		switch scope[0] {
		case "works", "materials", "all":
			works, shared = scope[0] != "materials", scope[0] != "works"
		default:
			return errors.New(WorksOSSUsage)
		}
	} else if !works && !shared {
		works, shared = true, true
	}
	if mode != "inventory" {
		// Check every selected target before copying anything, never an unrelated bucket.
		if works && o == nil {
			return errors.New("未配置作品桶 WORK_OSS_BUCKET")
		}
		if shared && materials == nil {
			return errors.New("未配置教学资源桶 ASSET_OSS_BUCKET")
		}
		if works {
			if err := o.CheckPrivate(); err != nil {
				return err
			}
		}
		if shared {
			if err := materials.CheckPrivate(); err != nil {
				return err
			}
		}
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
	if works {
		if err := migrateSessionWorks(ctx, db, dir, mode, o); err != nil {
			return err
		}
	}
	if shared {
		return migrateSharedMaterials(ctx, db, dir, mode, materials)
	}
	return nil
}

func migrateSessionWorks(ctx context.Context, db *sql.DB, dir, mode string, o *storage.Bucket) error {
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
	for period, files := range plan {
		prefix := sessionWorkPrefix(period.projectID, period.sessionNo)
		for file := range files {
			if err := ctx.Err(); err != nil {
				return err
			}
			key := prefix.key(file)
			size, added, err := syncReference(ctx, root, o, mode, key, 0)
			if err != nil {
				return fmt.Errorf("项目 %d 第 %d 期的作品：%w", period.projectID, period.sessionNo, err)
			}
			count++
			total += size
			if added {
				copied++
			}
			if mode == "prune" {
				removeEmptyAncestors(root, key)
			}
		}
	}
	if mode == "prune" {
		fmt.Printf("prune: objects=%d bytes=%d removed=%d\n", count, total, copied)
	} else {
		fmt.Printf("%s: objects=%d bytes=%d copied=%d\n", mode, count, total, copied)
	}
	return nil
}

func removeEmptyAncestors(root *os.Root, key string) {
	for dir := filepath.Dir(key); dir != "." && dir != string(filepath.Separator); dir = filepath.Dir(dir) {
		if err := root.Remove(dir); err != nil {
			return
		}
	}
}

// A restore only reads OSS. Verify existing files on resume, never overwrite them.
// Prune removes a local copy only after OSS length and SHA-256 match exactly.
func syncReference(ctx context.Context, root *os.Root, bucket *storage.Bucket, mode, key string, expected int64) (int64, bool, error) {
	f, err := root.Open(key)
	if err == nil {
		if mode == "prune" {
			size, _, verifyErr := bucket.SyncFile(ctx, "verify", key, f, expected)
			closeErr := f.Close()
			if verifyErr != nil {
				return size, false, verifyErr
			}
			if closeErr != nil {
				return size, false, closeErr
			}
			if err := root.Remove(key); err != nil {
				return size, false, fmt.Errorf("清理本地副本失败：%w", err)
			}
			return size, true, nil
		}
		defer f.Close()
		if mode == "restore" {
			mode = "verify"
		}
		return bucket.SyncFile(ctx, mode, key, f, expected)
	}
	if os.IsNotExist(err) && (mode == "copy" || mode == "verify" || mode == "prune") {
		size, statErr := bucket.Stat(ctx, key)
		if statErr != nil {
			return 0, false, statErr
		}
		if size <= 0 || (expected != 0 && size != expected) {
			return 0, false, errors.New("OSS 对象长度与记录不符")
		}
		return size, false, nil
	}
	if mode != "restore" || !os.IsNotExist(err) {
		return 0, false, errors.New("引用文件无法打开")
	}
	if err := root.MkdirAll(filepath.Dir(key), 0700); err != nil {
		return 0, false, errors.New("无法创建恢复目录")
	}
	tmp := ".restore-" + identity.Token()
	f, err = root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return 0, false, err
	}
	defer root.Remove(tmp)
	defer f.Close()
	src, err := bucket.Get(ctx, key)
	if err != nil {
		return 0, false, err
	}
	n, err := io.Copy(f, src)
	src.Close()
	if err != nil || n == 0 {
		return 0, false, errors.New("OSS 文件下载不完整")
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, false, err
	}
	if _, _, err := bucket.SyncFile(ctx, "verify", key, f, expected); err != nil {
		return 0, false, err
	}
	if err := root.Link(tmp, key); err != nil {
		return 0, false, errors.New("恢复文件发布失败，未覆盖已有文件")
	}
	return n, true, nil
}

type workMigrationSession struct {
	projectID, sessionNo int64
	collaborative        bool
}

// Validate every reference and release SQLite before opening files. A published
// snapshot can share an original with its source but use a different preview.
func workMigrationPlan(ctx context.Context, db *sql.DB) (map[workMigrationSession]map[workFile]struct{}, error) {
	rows, err := db.QueryContext(ctx, `WITH refs(kind, activity_id, filename, preview) AS (
 SELECT 'individual',s.activity_id,w.filename,w.preview_filename FROM works w LEFT JOIN students s ON s.id=w.student_id
 UNION ALL SELECT 'collaborative',campaign_id,filename,preview_filename FROM group_assets
 UNION ALL SELECT 'collaborative',campaign_id,filename,preview_filename FROM session_publish_items
 ) SELECT coalesce(p.id,0),coalesce(ps.session_no,0),r.kind='collaborative',r.filename,r.preview FROM refs r
 LEFT JOIN project_sessions ps ON ps.kind=r.kind AND ps.activity_id=r.activity_id
 LEFT JOIN projects p ON p.id=ps.project_id
 WHERE r.filename<>'' OR r.preview<>''`)
	if err != nil {
		return nil, fmt.Errorf("读取作品期次失败（旧库请先停服执行 works-oss upgrade）：%w", err)
	}
	defer rows.Close()
	plan := make(map[workMigrationSession]map[workFile]struct{})
	for rows.Next() {
		var period workMigrationSession
		var original, preview string
		if err := rows.Scan(&period.projectID, &period.sessionNo, &period.collaborative, &original, &preview); err != nil {
			return nil, err
		}
		if period.projectID <= 0 || period.sessionNo <= 0 {
			return nil, errors.New("有作品缺少项目或期次映射，迁移已停止")
		}
		files := plan[period]
		if files == nil {
			files = make(map[workFile]struct{})
			plan[period] = files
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

func ManageWorks(ctx context.Context, c config.Config, mode string, scope ...string) error {
	if mode == "upgrade" {
		db, _, err := openStore(c)
		if err != nil {
			return err
		}
		return db.Close()
	}
	works, materials, err := configuredObjects()
	if err != nil {
		return err
	}
	return migrateWorks(ctx, c.DataDir, mode, works, materials, scope...)
}
