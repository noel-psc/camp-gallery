package individual

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"sweet-camp/internal/identity"
	"sweet-camp/internal/roster"
)

func GetStudent(ctx context.Context, db *sql.DB, token string) (Student, error) {
	var s Student
	err := db.QueryRowContext(ctx, "SELECT id,activity_id,class_name,name,student_number,token FROM students WHERE token=?", token).Scan(&s.ID, &s.ActivityID, &s.ClassName, &s.Name, &s.StudentNumber, &s.Token)
	return s, err
}
func GetActivity(ctx context.Context, db *sql.DB, id int64) (Activity, error) {
	var a Activity
	err := db.QueryRowContext(ctx, "SELECT id,title,deadline,archived,created_at FROM activities WHERE id=?", id).Scan(&a.ID, &a.Title, &a.Deadline, &a.Archived, &a.CreatedAt)
	return a, err
}
func ListActivities(ctx context.Context, db *sql.DB) ([]Activity, error) {
	rows, err := db.QueryContext(ctx, `SELECT a.id,a.title,a.deadline,a.archived,a.created_at,
(SELECT count(*) FROM students WHERE activity_id=a.id),
(SELECT count(*) FROM students s WHERE s.activity_id=a.id AND EXISTS (SELECT 1 FROM works w WHERE w.student_id=s.id)),
(SELECT count(*) FROM works w JOIN students s ON s.id=w.student_id WHERE s.activity_id=a.id)
FROM activities a ORDER BY a.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var activities []Activity
	for rows.Next() {
		var a Activity
		if err := rows.Scan(&a.ID, &a.Title, &a.Deadline, &a.Archived, &a.CreatedAt, &a.Students, &a.Submitted, &a.Works); err != nil {
			return nil, err
		}
		activities = append(activities, a)
	}
	return activities, rows.Err()
}
func ListStudents(ctx context.Context, db *sql.DB, activityID int64) ([]Student, error) {
	rows, err := db.QueryContext(ctx, `SELECT s.id,s.activity_id,s.class_name,s.name,s.student_number,s.token,count(w.id) FROM students s LEFT JOIN works w ON w.student_id=s.id WHERE s.activity_id=? GROUP BY s.id ORDER BY s.class_name,s.student_number,s.id`, activityID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var students []Student
	for rows.Next() {
		var s Student
		if err := rows.Scan(&s.ID, &s.ActivityID, &s.ClassName, &s.Name, &s.StudentNumber, &s.Token, &s.Count); err != nil {
			return nil, err
		}
		students = append(students, s)
	}
	return students, rows.Err()
}
func ListWorks(ctx context.Context, db *sql.DB, studentID int64) ([]Work, error) {
	rows, err := db.QueryContext(ctx, "SELECT id,student_id,filename,preview_filename,original_name,title,created_at FROM works WHERE student_id=? ORDER BY id DESC", studentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var works []Work
	for rows.Next() {
		var w Work
		if err := rows.Scan(&w.ID, &w.StudentID, &w.Filename, &w.PreviewFilename, &w.OriginalName, &w.Title, &w.CreatedAt); err != nil {
			return nil, err
		}
		works = append(works, w)
	}
	return works, rows.Err()
}

func ImportRoster(ctx context.Context, db *sql.DB, activityID int64, className string, entries []roster.Entry) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var archived bool
	if err := tx.QueryRowContext(ctx, "SELECT archived FROM activities WHERE id=?", activityID).Scan(&archived); err != nil {
		return err
	}
	if archived {
		return errors.New("此活动已归档，请先恢复活动再导入名单")
	}
	for _, entry := range entries {
		var existingName string
		err := tx.QueryRowContext(ctx, "SELECT name FROM students WHERE activity_id=? AND class_name=? AND student_number=?", activityID, className, entry.Number).Scan(&existingName)
		if err == nil {
			if existingName != entry.Name {
				return fmt.Errorf("学号 %s 已对应 %s，请核对名单", entry.Number, existingName)
			}
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		rows, err := tx.QueryContext(ctx, "SELECT id FROM students WHERE activity_id=? AND class_name=? AND name=? AND student_number=''", activityID, className, entry.Name)
		if err != nil {
			return err
		}
		var ids []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		if len(ids) > 1 {
			return fmt.Errorf("%s 有多个同班同名旧空间，请先核对原二维码", entry.Name)
		}
		if len(ids) == 1 {
			_, err = tx.ExecContext(ctx, "UPDATE students SET student_number=? WHERE id=?", entry.Number, ids[0])
		} else {
			_, err = tx.ExecContext(ctx, "INSERT INTO students (activity_id,class_name,name,student_number,token) VALUES (?,?,?,?,?)", activityID, className, entry.Name, entry.Number, identity.Token())
		}
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}
