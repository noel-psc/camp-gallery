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

const activitySummary = `SELECT a.id,a.title,a.deadline,a.archived,a.created_at,p.session_no,p.school,p.held_on,
(SELECT count(*) FROM students WHERE activity_id=a.id),
(SELECT count(*) FROM students s WHERE s.activity_id=a.id AND EXISTS (SELECT 1 FROM works w WHERE w.student_id=s.id)),
(SELECT count(*) FROM works w JOIN students s ON s.id=w.student_id WHERE s.activity_id=a.id)
FROM activities a JOIN project_sessions p ON p.kind='individual' AND p.activity_id=a.id`

func scanActivity(row interface{ Scan(...any) error }) (Activity, error) {
	var a Activity
	err := row.Scan(&a.ID, &a.Title, &a.Deadline, &a.Archived, &a.CreatedAt, &a.SessionNo, &a.School, &a.HeldOn, &a.Students, &a.Submitted, &a.Works)
	return a, err
}

func ActivityProgress(ctx context.Context, db *sql.DB, id int64) (Activity, error) {
	return scanActivity(db.QueryRowContext(ctx, activitySummary+` WHERE a.id=?`, id))
}

// ListActivities supplies the roster source picker and legacy links. Neither
// needs student or work counts across every project.
func ListActivities(ctx context.Context, db *sql.DB) ([]Activity, error) {
	rows, err := db.QueryContext(ctx, `SELECT a.id,a.title,a.deadline,a.archived,p.session_no,p.school,p.held_on
		FROM activities a JOIN project_sessions p ON p.kind='individual' AND p.activity_id=a.id
		ORDER BY a.archived,a.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var activities []Activity
	for rows.Next() {
		var a Activity
		if err := rows.Scan(&a.ID, &a.Title, &a.Deadline, &a.Archived, &a.SessionNo, &a.School, &a.HeldOn); err != nil {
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

type rosterReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// PreviewRoster is also run inside the import transaction: a preview is not a
// reservation of the student numbers or of any older, unnumbered spaces.
func PreviewRoster(ctx context.Context, db rosterReader, activityID int64, className string, entries []roster.Entry) (roster.Preview, error) {
	rows, err := db.QueryContext(ctx, "SELECT id,name,student_number FROM students WHERE activity_id=? AND class_name=?", activityID, className)
	if err != nil {
		return roster.Preview{}, err
	}
	defer rows.Close()
	numbered := make(map[string]string)
	legacy := make(map[string]int64)
	for rows.Next() {
		var id int64
		var name, number string
		if err := rows.Scan(&id, &name, &number); err != nil {
			return roster.Preview{}, err
		}
		if number != "" {
			numbered[number] = name
		} else if _, exists := legacy[name]; exists {
			legacy[name] = 0 // Multiple old spaces with this name.
		} else {
			legacy[name] = id
		}
	}
	if err := rows.Err(); err != nil {
		return roster.Preview{}, err
	}
	preview := roster.Preview{Rows: make([]roster.Row, len(entries))}
	for i, entry := range entries {
		row := &preview.Rows[i]
		row.ClassName, row.StudentCode, row.Name = className, entry.Number, entry.Name
		name, exists := numbered[entry.Number]
		id, old := legacy[entry.Name]
		switch {
		case exists && name != entry.Name:
			row.Status, row.Detail = "error", fmt.Sprintf("学号 %s 已对应 %s，请核对名单", entry.Number, name)
			preview.ErrorCount++
		case exists:
			row.Status, row.Detail = "unchanged", "保留原二维码和作品"
			preview.Unchanged++
		case old && id == 0:
			row.Status, row.Detail = "error", fmt.Sprintf("%s 有同班同名记录，请先在原学生空间补齐学号", entry.Name)
			preview.ErrorCount++
		case old:
			row.Status, row.Detail = "unchanged", "补齐学号，保留原二维码和作品"
			row.ExistingID = id
			legacy[entry.Name] = 0 // Do not assign one space to two numbers.
			preview.Unchanged++
		default:
			row.Status, row.Detail = "new", "新增学生并生成二维码"
			preview.NewCount++
		}
	}
	return preview, nil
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
	preview, err := PreviewRoster(ctx, tx, activityID, className, entries)
	if err != nil {
		return err
	}
	for _, row := range preview.Rows {
		switch {
		case row.Status == "error":
			return errors.New(row.Detail)
		case row.ExistingID != 0:
			_, err = tx.ExecContext(ctx, "UPDATE students SET student_number=? WHERE id=?", row.StudentCode, row.ExistingID)
		case row.Status == "new":
			_, err = tx.ExecContext(ctx, "INSERT INTO students (activity_id,class_name,name,student_number,token) VALUES (?,?,?,?,?)", activityID, className, row.Name, row.StudentCode, identity.Token())
		}
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}
