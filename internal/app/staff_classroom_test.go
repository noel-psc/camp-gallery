package app

import (
	"fmt"
	"net/url"
	"sync"
	"testing"

	"sweet-camp/internal/access"
	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/identity"
)

func TestMixedTeacherClassroom(t *testing.T) {
	if testing.Short() {
		t.Skip("manual classroom load")
	}
	site := newStudentSubmissionSite(t)
	camp := collaborativeDefaultCampaign(t, site.app)
	students := collaborativeSeedRoster(t, site, camp.ID, 81)
	groups, err := collaborative.ListGroups(t.Context(), site.app.db, camp.ID)
	if err != nil {
		t.Fatal(err)
	}
	teachers := make([]*testSite, 6)
	for i := range teachers {
		name := fmt.Sprintf("teacher%d", i)
		password := identity.Token()
		hash, err := access.HashTeacherPassword(password)
		if err != nil {
			t.Fatal(err)
		}
		result, err := site.app.db.Exec("INSERT INTO teachers(username,password_hash) VALUES(?,?)", name, hash)
		if err != nil {
			t.Fatal(err)
		}
		id, err := result.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		role := "assistant"
		if i == 0 {
			role = "owner"
		}
		if _, err = site.app.db.Exec("INSERT INTO teacher_roles VALUES(?,'collaborative',?,?)", id, camp.ID, role); err != nil {
			t.Fatal(err)
		}
		teacher := teamBrowser(t, site)
		teacher.post(t, "/admin/login", url.Values{"username": {name}, "password": {password}}, 303)
		teachers[i] = teacher
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	video := append(buildMinimalMP4(), make([]byte, 256<<10)...)
	for i, student := range students {
		wg.Go(func() {
			fields := map[string]string{"csrf": site.csrf, "request_id": identity.Token(), "title": student.Name}
			name, data := "photo.png", tinyPNG
			switch i % 3 {
			case 1:
				name, data = "clip.mp4", video
			case 2:
				name, data = "", nil
				fields["body"] = student.Name + "的感想"
			}
			<-start
			status, _, _ := collaborativeUploadMultipart(t, site.client, site.server.URL+"/m/"+student.Token+"/upload", fields, "files", name, data)
			if status != 200 {
				t.Errorf("submission %d: %d", i, status)
			}
		})
	}
	for i, g := range groups {
		wg.Go(func() {
			teacher := teachers[1+i%5]
			<-start
			status, _, _ := collaborativeUploadMultipart(t, teacher.client, site.server.URL+fmt.Sprintf("/admin/collaborative/upload?campaign=%d&mode=group", camp.ID), map[string]string{"csrf": teacher.csrf, "request_id": identity.Token(), "body": g.Name, "group_id": fmt.Sprint(g.ID)}, "", "", nil)
			if status != 200 {
				t.Errorf("group %d: %d", i, status)
			}
		})
	}
	close(start)
	teachers[0].get(t, fmt.Sprintf("/admin/collaborative/students?campaign=%d", camp.ID), 200)
	wg.Wait()
	var people, teams, images, videos, notes, total int
	err = site.app.db.QueryRow(`SELECT count(distinct student_id),count(distinct CASE WHEN student_id IS NULL THEN group_id END),sum(kind='image'),sum(kind='video'),sum(kind='note'),count(*) FROM group_assets WHERE campaign_id=?`, camp.ID).Scan(&people, &teams, &images, &videos, &notes, &total)
	if err != nil || people != 81 || teams != 9 || images != 27 || videos != 27 || notes != 36 || total != 90 {
		t.Fatalf("students=%d groups=%d images=%d videos=%d notes=%d total=%d: %v", people, teams, images, videos, notes, total, err)
	}
}
