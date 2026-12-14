package app

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"sweet-camp/internal/identity"
	"sweet-camp/internal/individual"
	"sweet-camp/internal/jobs"
)

func TestPaperActivityTitleMigration(t *testing.T) {
	cfg := testConfig(t.TempDir())
	db, _, err := openStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`UPDATE activities SET title='心纹研学营' WHERE id=1;
INSERT INTO activities(id,title,deadline,created_at) VALUES(2,'心纹探源专题课','',''); PRAGMA user_version=9;`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	db, backup, err := openStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if backup == "" {
		t.Fatal("missing pre-migration backup")
	}
	for id, want := range map[int64]string{1: "一纸千年", 2: "心纹探源专题课"} {
		activity, err := individual.GetActivity(t.Context(), db, id)
		if err != nil || activity.Title != want {
			t.Fatalf("activity %d: %q, %v", id, activity.Title, err)
		}
	}
}
func TestQueueRestartAndRollback(t *testing.T) {
	cfg := testConfig(t.TempDir())
	db, _, err := openStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = jobs.Enqueue(t.Context(), tx, jobs.Job{Kind: "preview", Scope: "individual", ActivityID: 1, ResourceID: 12}); err != nil {
		t.Fatal(err)
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	result, err := db.Exec(`INSERT INTO jobs(kind,scope,activity_id,resource_id,state,attempts) VALUES('preview','individual',1,13,'running',1)`)
	if err != nil {
		t.Fatal(err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	// A deleted source is a completed no-op, not a reason to retry forever.
	deadline := time.Now().Add(3 * time.Second)
	for {
		var state string
		var attempts, count int
		if err = app.db.QueryRow(`SELECT state,attempts,(SELECT count(*) FROM jobs WHERE resource_id=12) FROM jobs WHERE id=?`, id).Scan(&state, &attempts, &count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatal("rolled back job persisted")
		}
		if state == "done" && attempts == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("interrupted task not recovered: %s %d", state, attempts)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestQueueFailureAndManualRetry(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	// Control dispatch while inspecting each transition, including the retry delay.
	s.app.worker.Stop()
	job := jobs.Job{Kind: "preview", Scope: "collaborative", ActivityID: 1, ResourceID: 41}
	tx, err := s.app.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	job.ID, err = jobs.Enqueue(t.Context(), tx, job)
	if err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	retry := fmt.Sprintf("/admin/operations/%d/retry", job.ID)
	s.post(t, retry, nil, 409)
	for n, want := range []int{5, 20, 0} {
		job.Attempts = n + 1
		if _, err = s.app.db.Exec("UPDATE jobs SET state='running',attempts=? WHERE id=?", job.Attempts, job.ID); err != nil {
			t.Fatal(err)
		}
		if err = s.app.worker.Finish(t.Context(), job, errors.New("private/path/student-name")); err != nil {
			t.Fatal(err)
		}
		var delay int
		var state string
		if err = s.app.db.QueryRow("SELECT state,available_at-updated_at FROM jobs WHERE id=?", job.ID).Scan(&state, &delay); err != nil {
			t.Fatal(err)
		}
		if delay != want || (want > 0 && state != "queued") || (want == 0 && state != "failed") {
			t.Fatalf("attempt %d: %s delay %d", job.Attempts, state, delay)
		}
	}
	page := s.get(t, "/admin/operations?tab=failed", 200)
	if !strings.Contains(page, retry) || strings.Contains(page, "private/path") {
		t.Fatal("incorrect retry action or exposed internal path")
	}
	s.post(t, retry, nil, 303)
	s.post(t, retry, nil, 409)
	if page = s.get(t, "/admin/operations?tab=active", 200); !strings.Contains(page, "排队中") || !strings.Contains(page, "已尝试 0 次") {
		t.Fatal("manual retry not queued")
	}
	if !strings.Contains(s.get(t, "/admin/operations?tab=audit", 200), "重试后台任务") {
		t.Fatal("missing manual retry record")
	}
}

func TestOperationsAuditScope(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	s.seed(t, 1)
	secret := identity.Token()
	s.post(t, "/admin/team", url.Values{"action": {"create"}, "username": {"assistant"}, "password": {secret}}, 303)
	s.post(t, "/admin/team", url.Values{"action": {"owner"}, "username": {"assistant"}, "kind": {"individual"}, "activity_id": {"1"}}, 303)
	teacher := teamBrowser(t, s)
	teacher.post(t, "/admin/login", url.Values{"username": {"assistant"}, "password": {secret}}, 303)
	teacher.get(t, "/admin/operations?tab=audit", 403)
	teacher.post(t, "/admin/operations/1/retry", nil, 403)
	teacher.post(t, "/admin/students/token-0", url.Values{"action": {"save"}, "class_name": {"一班"}, "name": {"不能写入日志"}, "student_number": {"000"}}, 303)
	teacher.post(t, "/admin/students/token-0", url.Values{"action": {"delete"}}, 400)
	page := s.get(t, "/admin/operations?tab=audit", 200)
	for _, sensitive := range []string{secret, "不能写入日志", "token-0", "删除学生与作品"} {
		if strings.Contains(page, sensitive) {
			t.Fatal("private input or rejected operation recorded")
		}
	}
	for _, want := range []string{"指定负责人", "修改学生", "assistant", "个人创作 #1"} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %s", want)
		}
	}
}
