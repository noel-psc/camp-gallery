package app

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"sweet-camp/internal/identity"
)

type liveReader struct {
	*bufio.Scanner
}

func openLive(t *testing.T, s *testSite, path string) liveReader {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.server.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, err := s.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected stream response: %s, %s", resp.Status, resp.Header.Get("Content-Type"))
	}
	return liveReader{bufio.NewScanner(resp.Body)}
}

func (r liveReader) event(t *testing.T, want string) string {
	t.Helper()
	var event, data string
	for r.Scan() {
		line := r.Text()
		if line == "" {
			if event != want {
				t.Fatalf("got event %q, want %q", event, want)
			}
			return data
		}
		if name, ok := strings.CutPrefix(line, "event: "); ok {
			event = name
		}
		if payload, ok := strings.CutPrefix(line, "data: "); ok {
			data = payload
		}
	}
	t.Fatalf("stream ended before %s: %v", want, r.Err())
	return ""
}

func (r liveReader) progress(t *testing.T) map[string]livePeriod {
	t.Helper()
	var periods map[string]livePeriod
	decoder := json.NewDecoder(strings.NewReader(r.event(t, "progress")))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&periods); err != nil {
		t.Fatal(err)
	}
	return periods
}

func (r liveReader) revoked(t *testing.T) {
	t.Helper()
	if r.event(t, "access") != "{}" || r.Scan() || r.Err() != nil {
		t.Fatal("revocation must close the stream without sending statistics")
	}
}

func TestLiveIndividualSubmissions(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	s.seed(t, 2)
	for _, query := range []string{"", "?activity=1&campaign=1", "?activity=1&activity=2", "?activity=1&view=roster", "?campaign=1&view=roster&view=other"} {
		s.get(t, "/admin/live"+query, 400)
	}
	s.get(t, "/admin/live?activity=9000", 404)
	s.get(t, "/admin/live?campaign=9000&view=roster", 404)
	s.get(t, "/admin/sessions/other/1", 404)
	s.get(t, "/admin/sessions/individual/9000", 404)
	stream := openLive(t, s, "/admin/live?activity=1")
	if stats := stream.progress(t); len(stats) != 1 || stats["activity-1"].Students != 2 {
		t.Fatal("individual stream must contain only this period", stats)
	}
	s.upload(t, "token-0", identity.Token(), "竹编", "work.png", tinyPNG, 200)
	if stats := stream.progress(t); stats["activity-1"].Submitted != 1 || stats["activity-1"].Works != 1 {
		t.Fatal("the roster should refresh after submission", stats)
	}
}

func TestLiveIndividualIdentityChanges(t *testing.T) {
	admin := newTestSite(t)
	admin.login(t)
	admin.seed(t, 1)
	other := teamBrowser(t, admin)
	other.login(t)
	stream := openLive(t, other, "/admin/live?activity=1")
	before := stream.progress(t)["activity-1"]
	for _, change := range []struct{ class, number, name string }{
		{"一班", "000", "新姓名"},
		{"二班", "000", "新姓名"},
		{"二班", "A-02", "新姓名"},
	} {
		admin.post(t, "/admin/students/token-0", url.Values{
			"action": {"save"}, "class_name": {change.class}, "student_number": {change.number}, "name": {change.name},
		}, 303)
		after := stream.progress(t)["activity-1"]
		if after.Students != 1 || after.Submitted != 0 || after.Works != 0 || after.RosterRevision == before.RosterRevision {
			t.Fatal("an identity edit must invalidate the other browser's unchanged counters")
		}
		for _, private := range []string{change.class, change.name, "token-0", "/s/"} {
			if strings.Contains(after.RosterRevision, private) {
				t.Fatal("the roster signal contains a student's private data")
			}
		}
		before = after
	}
}

func TestLiveTeacherScopeAndRevocation(t *testing.T) {
	admin := newTestSite(t)
	admin.get(t, "/admin/live", 303)
	admin.get(t, "/admin/sessions/individual/1", 303)
	admin.login(t)
	admin.seed(t, 1)
	admin.post(t, "/admin/collaborative/campaigns?campaign=1", url.Values{"action": {"create"}, "title": {"另一期红联"}, "deadline": {"2099-12-01T12:00"}}, 303)
	collaborativeSeedRoster(t, admin, 1, 3)
	collaborativeSeedRoster(t, admin, 2, 2)
	password := identity.Token()
	admin.post(t, "/admin/team", url.Values{"action": {"create"}, "username": {"River"}, "password": {password}}, 303)
	role := func(action, kind, id string) {
		t.Helper()
		admin.post(t, "/admin/team", url.Values{"action": {action}, "username": {"River"}, "kind": {kind}, "activity_id": {id}}, 303)
	}
	role("assistant", "individual", "1")
	role("owner", "collaborative", "2")
	teacher := teamBrowser(t, admin)
	teacher.post(t, "/admin/login", url.Values{"username": {"River"}, "password": {password}}, 303)
	teacher.get(t, "/admin/live?campaign=1", 403)
	teacher.get(t, "/admin/live?activity=2", 403)
	teacher.get(t, "/admin/sessions/individual/2", 403)
	teacher.get(t, "/admin/sessions/collaborative/1", 403)
	for path, target := range map[string]string{
		"/admin/sessions/individual/1":    "/admin?activity=1",
		"/admin/sessions/collaborative/2": "/admin/collaborative/students?campaign=2",
	} {
		page := teacher.get(t, path, 200)
		if !strings.Contains(page, `href="`+target+`">教师管理</a>`) || strings.Contains(page, `class="students-table"`) {
			t.Fatalf("%s did not separate the class screen from the correct management page", path)
		}
	}
	if page := teacher.get(t, "/admin?activity=1", 200); strings.Contains(page, `id="roster-draft"`) || strings.Contains(page, `/admin/qr-zip`) || strings.Contains(page, `/admin/team?kind=individual`) {
		t.Fatal("managing another period must not grant owner tools here")
	}
	teacher.get(t, "/admin/live", 400)
	teacher.get(t, "/admin/live?campaign=0", 400)
	teacher.get(t, "/admin/live?campaign=", 400)
	teacher.get(t, "/admin/live?campaign=2&campaign=1", 400)
	individual := openLive(t, teacher, "/admin/live?activity=1")
	if periods := individual.progress(t); len(periods) != 1 || periods["activity-1"].Students != 1 {
		t.Fatal("same-numbered campaign leaked into individual counts")
	}
	campaign := openLive(t, teacher, "/admin/live?campaign=2")
	if periods := campaign.progress(t); len(periods) != 1 || periods["campaign-2"].Students != 2 || len(periods["campaign-2"].Stations) != 10 {
		t.Fatal("station counts are not confined to the selected campaign")
	}
	roster := openLive(t, teacher, "/admin/live?campaign=2&view=roster")
	if roster.event(t, "progress") != "{}" {
		t.Fatal("roster notifications must not include student data")
	}
	role("remove", "collaborative", "2")
	campaign.revoked(t)
	for _, path := range []string{"", "/works", "/about", "/station/1", "/group/1", "/finale"} {
		teacher.get(t, "/admin/sessions/collaborative/2"+path, 403)
	}
	roster.revoked(t)
	teacher.get(t, "/admin/live?campaign=2", 403)
	admin.upload(t, "token-0", identity.Token(), "我的记录", "one.png", tinyPNG, 200)
	if periods := individual.progress(t); len(periods) != 1 || periods["activity-1"].Submitted != 1 {
		t.Fatal("the remaining assignment must survive revocation")
	}
	role("owner", "individual", "1")
	individual.revoked(t)
	owner := openLive(t, teacher, "/admin/live?activity=1")
	owner.progress(t)
	admin.post(t, "/admin/team", url.Values{"action": {"disable"}, "username": {"River"}}, 303)
	owner.revoked(t)
}

func TestLiveScopedStationCounts(t *testing.T) {
	s := newStudentSubmissionSite(t)
	s.login(t)
	s.seed(t, 2)
	students := collaborativeSeedRoster(t, s, 1, 2)
	individual := openLive(t, s, "/admin/live?activity=1")
	campaign := openLive(t, s, "/admin/live?campaign=1")
	if p := individual.progress(t)["activity-1"]; p.Students != 2 || p.Submitted != 0 || p.Works != 0 {
		t.Fatal("wrong empty individual counts", p)
	}
	if p := campaign.progress(t)["campaign-1"]; p.Students != 2 || p.Submitted != 0 || p.Works != 0 {
		t.Fatal("wrong empty classroom counts", p)
	}
	for n := 1; n <= 2; n++ {
		s.upload(t, "token-0", identity.Token(), "个人创作", "one.png", tinyPNG, 200)
		p := individual.progress(t)["activity-1"]
		if p.Students != 2 || p.Submitted != 1 || p.Works != n {
			t.Fatal("personal submissions must count distinct students", p)
		}
	}
	// Reading one stream must not occupy the DB, nor send unrelated changes to the other.
	check := func(works, submitted int) livePeriod {
		t.Helper()
		p := campaign.progress(t)["campaign-1"]
		if p.Students != 2 || p.Works != works || p.Submitted != submitted {
			t.Fatalf("want %d materials from %d students, got %+v", works, submitted, p)
		}
		return p
	}
	first := students[0]
	s.post(t, "/m/"+first.Token+"/upload", url.Values{"body": {"个人记录"}, "request_id": {identity.Token()}}, 303)
	check(1, 1)
	s.post(t, "/admin/collaborative/upload?campaign=1&mode=group", url.Values{"body": {"集体创作"}, "group_id": {fmt.Sprint(first.GroupID)}, "request_id": {identity.Token()}}, 303)
	check(2, 1)
	s.post(t, "/admin/collaborative/upload?campaign=1&mode=camp", url.Values{"body": {"永坪合影"}, "request_id": {identity.Token()}}, 303)
	p := check(3, 1)
	station := func(p livePeriod, id int64) liveStation {
		t.Helper()
		for _, st := range p.Stations {
			if st.ID == id {
				return st
			}
		}
		t.Fatalf("station %d missing", id)
		return liveStation{}
	}
	if st := station(p, 10); !st.Camp || st.Assets != 1 || st.Submitted != 0 {
		t.Fatal("camp-wide work counted towards an individual group", st)
	}
	firstStation := inboxStationID(t, s, first)
	if st := station(p, firstStation); st.Assets != 2 || st.Submitted != 1 || st.Students != 1 {
		t.Fatal("wrong group totals", st)
	}
	s.post(t, "/admin/collaborative/students?campaign=1", url.Values{
		"action": {"update_student"}, "student_id": {fmt.Sprint(first.ID)}, "name": {first.Name}, "group_no": {"2"},
		"original_name": {first.Name}, "original_group_no": {fmt.Sprint(first.GroupNo)},
	}, 303)
	p = check(3, 1)
	if st := station(p, firstStation); st.Assets != 1 || st.Submitted != 0 || st.Students != 0 {
		t.Fatal("reassignment moved shared work or kept personal work in the old group", st)
	}
	if st := station(p, inboxStationID(t, s, students[1])); st.Assets != 1 || st.Submitted != 1 || st.Students != 2 {
		t.Fatal("new group did not inherit the student's contribution", st)
	}
	s.post(t, "/admin/collaborative/publish?campaign=1&station=10", url.Values{
		"action": {"publish"}, "draft_version": {"1"}, "draft_title": {"全营成果"}, "draft_summary": {"共同完成"},
	}, 303)
	if p = check(3, 1); !p.CampPublished || p.GroupPublished != 0 || station(p, 10).Version != 1 {
		t.Fatal("finale publication should not count as a tenth group", p)
	}
	var noteID int64
	if err := s.app.db.QueryRow("SELECT id FROM group_assets WHERE student_id=? AND kind='note'", first.ID).Scan(&noteID); err != nil {
		t.Fatal(err)
	}
	s.post(t, fmt.Sprintf("/m/%s/assets/%d", first.Token, noteID), url.Values{"action": {"delete"}, "asset_version": {"note"}}, 303)
	if p = check(2, 0); station(p, inboxStationID(t, s, students[1])).Submitted != 0 {
		t.Fatal("deleting the last personal work must clear participation even with shared assets")
	}
}

func TestLiveRosterChangeWithoutCountChange(t *testing.T) {
	s := newStudentSubmissionSite(t)
	now := time.Now()
	s.app.now = func() time.Time { return now }
	s.login(t)
	student := collaborativeSeedRoster(t, s, 1, 1)[0]
	stream := openLive(t, s, "/admin/live?campaign=1&view=roster")
	if stream.event(t, "progress") != "{}" {
		t.Fatal("initial roster signal must contain no student data")
	}
	s.post(t, "/admin/collaborative/students?campaign=1", url.Values{
		"action": {"update_student"}, "student_id": {fmt.Sprint(student.ID)}, "name": {"新名字"}, "group_no": {"1"},
		"original_name": {student.Name}, "original_group_no": {fmt.Sprint(student.GroupNo)},
	}, 303)
	if stream.event(t, "progress") != "{}" {
		t.Fatal("roster signal should invalidate matching rows without sending the name")
	}
	for range 2 {
		s.post(t, "/admin/collaborative/students?campaign=1", url.Values{
			"action": {"reset_token"}, "student_id": {fmt.Sprint(student.ID)},
		}, 303)
		if stream.event(t, "progress") != "{}" {
			t.Fatal("each code reset must invalidate old links without sending a code")
		}
	}
}

func TestLiveExpiryRejectsNextUpdate(t *testing.T) {
	s := newStudentSubmissionSite(t)
	start := time.Now()
	var hours atomic.Int64
	s.app.now = func() time.Time { return start.Add(time.Duration(hours.Load()) * time.Hour) }
	s.login(t)
	student := collaborativeSeedRoster(t, s, 1, 1)[0]
	stream := openLive(t, s, "/admin/live?campaign=1")
	stream.progress(t)
	hours.Store(13)
	s.post(t, "/m/"+student.Token+"/upload", url.Values{"body": {"课后感想"}, "request_id": {identity.Token()}}, 303)
	stream.revoked(t)
}

func TestLiveLogoutEndsOnlyThisSession(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	other := teamBrowser(t, s)
	other.login(t)
	stream := openLive(t, s, "/admin/live?activity=1")
	independent := openLive(t, other, "/admin/live?activity=1")
	stream.progress(t)
	independent.progress(t)
	s.post(t, "/admin/logout", nil, 303)
	stream.revoked(t)
	other.post(t, "/admin?activity=1", url.Values{"class_name": {"一班"}, "names": {"001 小禾"}}, 303)
	if independent.progress(t)["activity-1"].Students != 1 {
		t.Fatal("logging out in one browser interrupted another teacher session")
	}
}
