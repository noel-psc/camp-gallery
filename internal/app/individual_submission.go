package app

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"time"

	"sweet-camp/internal/individual"
	"sweet-camp/internal/jobs"
	"sweet-camp/internal/media"
	"sweet-camp/internal/session"
)

type uploadError struct {
	Code    int
	Message string
}

func (e *uploadError) Error() string { return e.Message }
func (a *App) commitUpload(ctx context.Context, child individual.Student, requestID, fingerprint, number string, works []stagedWork, started time.Time) (err error) {
	prefix, err := a.workPrefix(ctx, "individual", child.ActivityID)
	if err != nil {
		return err
	}
	if a.objects == nil {
		if err := a.files.MkdirAll(prefix.key(workFile{}), 0700); err != nil {
			return err
		}
	}
	journal := uploadJournal{ActivityID: child.ActivityID, Files: make([]string, len(works))}
	for i := range works {
		journal.Files[i] = works[i].Filename
	}
	if err := journal.save(filepath.Dir(works[0].Path)); err != nil {
		return err
	}
	// Staged names are unique even on replay. Release SQLite before rollback I/O.
	committed := false
	published := 0
	defer func() {
		if !committed {
			for _, name := range journal.Files[:published] {
				a.discardWork(prefix.key(workFile{name: name}))
			}
		}
	}()
	for _, work := range works {
		if err := a.publishStagedWork(ctx, prefix, work.Filename, work.Path); err != nil {
			return err
		}
		published++
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var registered string
	var archived bool
	err = tx.QueryRowContext(ctx, "SELECT s.student_number,a.archived FROM students s JOIN activities a ON a.id=s.activity_id WHERE s.id=? AND s.token=?", child.ID, child.Token).Scan(&registered, &archived)
	if errors.Is(err, sql.ErrNoRows) {
		return &uploadError{404, "学生空间已删除，请联系老师核对二维码"}
	}
	if err != nil {
		return err
	}
	var previous string
	err = tx.QueryRowContext(ctx, "SELECT fingerprint FROM upload_batches WHERE student_id=? AND request_id=?", child.ID, requestID).Scan(&previous)
	if err == nil {
		if previous == fingerprint {
			return nil
		}
		return &uploadError{409, "这次上传内容已变更，请重新选择文件后提交"}
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if archived {
		return &uploadError{403, "活动已归档，作品可以继续查看"}
	}
	if registered != "" && registered != number {
		return &uploadError{400, "学号与当前空间已登记的学号不一致"}
	}
	var duplicates int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM students WHERE activity_id=? AND class_name=? AND student_number=? AND id<>?", child.ActivityID, child.ClassName, number, child.ID).Scan(&duplicates); err != nil {
		return err
	}
	if duplicates > 0 {
		return &uploadError{400, "本班已有其他空间登记此学号，请联系老师核对"}
	}
	if _, err = tx.ExecContext(ctx, "UPDATE students SET student_number=? WHERE id=?", number, child.ID); err != nil {
		return err
	}
	created := started.In(session.Shanghai).Format(time.RFC3339Nano)
	for _, work := range works {
		result, err := tx.ExecContext(ctx, "INSERT INTO works (student_id,filename,preview_filename,original_name,title,created_at) VALUES (?,?,?,?,?,?)", child.ID, work.Filename, "", work.OriginalName, work.Title, created)
		if err != nil {
			return err
		}
		workID, err := result.LastInsertId()
		if err != nil {
			return err
		}
		if media.Kind(media.Extension(work.Filename)) == "image" {
			if _, err := jobs.Enqueue(ctx, tx, jobs.Job{Kind: "preview", Scope: "individual", ActivityID: child.ActivityID, ResourceID: workID}); err != nil {
				return err
			}
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO upload_batches (student_id,request_id,fingerprint,created_at) VALUES (?,?,?,?)", child.ID, requestID, fingerprint, created); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	committed = true
	a.worker.Wake()
	return nil
}
