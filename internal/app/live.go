package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"sweet-camp/internal/access"
	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/identity"
	"sweet-camp/internal/individual"
	"sweet-camp/internal/submission"
)

// A notification invalidates a snapshot; it never carries another teacher's data.
// One buffered signal per viewer suffices even when a whole class submits at once.
type liveHub struct {
	mu        sync.Mutex
	viewers   map[*liveViewer][32]byte
	revisions map[int64]string
}

type liveViewer struct {
	changed chan struct{}
	revoked chan struct{}
}

func (a *App) registerLive() {
	a.live.viewers = make(map[*liveViewer][32]byte)
	a.live.revisions = make(map[int64]string)
	a.mux.HandleFunc("GET /admin/live", a.adminOnly(a.liveProgress))
}

// A period-local nonce lets the HTML and the first event agree even after a
// reconnect. No student details or roster scans are needed on unrelated posts.
func (h *liveHub) rosterRevision(activity int64) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.revisions[activity] == "" {
		h.revisions[activity] = identity.Token()
	}
	return h.revisions[activity]
}

func (h *liveHub) rosterChanged(activity int64) {
	h.mu.Lock()
	delete(h.revisions, activity)
	h.mu.Unlock()
}

func (h *liveHub) subscribe(r *http.Request) *liveViewer {
	cookie, _ := r.Cookie("camp_admin") // already authenticated by adminOnly
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.viewers == nil {
		return nil // shutting down
	}
	v := &liveViewer{changed: make(chan struct{}, 1), revoked: make(chan struct{})}
	h.viewers[v] = sha256.Sum256([]byte(cookie.Value))
	return v
}

func (h *liveHub) unsubscribe(v *liveViewer) {
	h.mu.Lock()
	delete(h.viewers, v)
	h.mu.Unlock()
}

func (h *liveHub) notify() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for v := range h.viewers {
		select {
		case v.changed <- struct{}{}:
		default:
		}
	}
}

// Clearing a cookie in one tab doesn't change the request on other open streams.
func (h *liveHub) endSession(r *http.Request) {
	cookie, err := r.Cookie("camp_admin")
	if err != nil {
		return
	}
	key := sha256.Sum256([]byte(cookie.Value))
	h.mu.Lock()
	defer h.mu.Unlock()
	for v, session := range h.viewers {
		if session == key {
			delete(h.viewers, v)
			close(v.revoked)
		}
	}
}

func (h *liveHub) stop() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for v := range h.viewers {
		close(v.changed)
	}
	h.viewers = nil
}

// Keep the stream separate from the page models: no names, links, tokens,
// unpublished content or other period metadata are needed to update counts.
type livePeriod struct {
	Students       int           `json:"students"`
	Submitted      int           `json:"submitted"`
	Works          int           `json:"works"`
	RosterRevision string        `json:"rosterRevision,omitempty"`
	GroupCount     int           `json:"groupCount"`
	GroupSubmitted int           `json:"groupSubmitted"`
	GroupPublished int           `json:"groupPublished"`
	CampPublished  bool          `json:"campPublished"`
	Stations       []liveStation `json:"stations,omitempty"`
}

type liveStation struct {
	ID          int64 `json:"id"`
	Camp        bool  `json:"camp,omitempty"`
	Students    int   `json:"students"`
	Submitted   int   `json:"submitted"`
	Assets      int   `json:"assets"`
	GroupAssets int   `json:"groupAssets"`
	Version     int   `json:"version"`
}

func (p livePeriod) PendingGroups() int { return p.GroupCount - p.GroupSubmitted }

func (a *App) liveCampaign(ctx context.Context, campaign int64) (livePeriod, error) {
	// Teaching-only stops have no showcase and do not count as groups.
	rows, err := a.db.QueryContext(ctx, `SELECT sh.station_id,sh.scope='camp',
		(SELECT count(*) FROM session_students WHERE campaign_id=sh.campaign_id AND group_id=sh.group_id),
		coalesce(p.submitted,0), CASE WHEN sh.scope='camp' THEN
			(SELECT count(*) FROM group_assets WHERE campaign_id=sh.campaign_id AND scope='camp' AND deleted_by_student=0)
			ELSE coalesce(p.assets,0) END, coalesce(p.group_assets,0), coalesce(v.version_no,0)
		FROM session_showcases sh LEFT JOIN (`+submission.GroupProgressSQL+`) p ON p.group_id=sh.group_id
		LEFT JOIN session_publish_versions v ON v.id=sh.published_version_id AND v.withdrawn_at=''
		WHERE sh.campaign_id=? ORDER BY sh.station_id`, campaign, campaign)
	if err != nil {
		return livePeriod{}, err
	}
	defer rows.Close()
	p := livePeriod{Stations: make([]liveStation, 0, collaborative.MaxStations)}
	for rows.Next() {
		var s liveStation
		if err := rows.Scan(&s.ID, &s.Camp, &s.Students, &s.Submitted, &s.Assets, &s.GroupAssets, &s.Version); err != nil {
			return livePeriod{}, err
		}
		p.Students += s.Students
		p.Submitted += s.Submitted
		p.Works += s.Assets
		if s.Camp {
			p.CampPublished = s.Version > 0
		} else {
			p.GroupCount++
			if s.GroupAssets > 0 {
				p.GroupSubmitted++
			}
			if s.Version > 0 {
				p.GroupPublished++
			}
		}
		p.Stations = append(p.Stations, s)
	}
	if err := rows.Err(); err != nil {
		return livePeriod{}, err
	}
	if len(p.Stations) == 0 {
		return livePeriod{}, sql.ErrNoRows
	}
	return p, nil
}

func (a *App) liveSnapshot(ctx context.Context, scope access.Scope) ([]byte, error) {
	var counts livePeriod
	prefix := "activity-"
	if scope.Kind == "collaborative" {
		p, err := a.liveCampaign(ctx, scope.ID)
		if err != nil {
			return nil, err
		}
		counts, prefix = p, "campaign-"
	} else {
		p, err := individual.ActivityProgress(ctx, a.db, scope.ID)
		if err != nil {
			return nil, err
		}
		counts = livePeriod{Students: p.Students, Submitted: p.Submitted, Works: p.Works, RosterRevision: a.live.rosterRevision(scope.ID)}
	}
	return json.Marshal(map[string]livePeriod{prefix + strconv.FormatInt(scope.ID, 10): counts})
}

func (a *App) liveAccess(r *http.Request, scope access.Scope) (bool, error) {
	before := access.From(r.Context())
	if before == nil {
		return a.isAdmin(r), nil
	}
	current, err := a.currentTeacher(r)
	return current != nil && current.ID == before.ID && current.Roles[scope] == before.Roles[scope], err
}

func (a *App) liveProgress(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if len(q["activity"])+len(q["campaign"]) != 1 {
		a.fail(w, r, 400, "请选择一期活动")
		return
	}
	kind, raw := "individual", q.Get("activity")
	if q.Has("campaign") {
		kind, raw = "collaborative", q.Get("campaign")
	}
	id, err := parseID(raw)
	if err != nil {
		a.fail(w, r, 400, "活动编号无效")
		return
	}
	roster := q.Get("view") == "roster"
	if q.Has("view") && (len(q["view"]) != 1 || !roster || kind != "collaborative") {
		a.fail(w, r, 400, "请选择小组研学的学生名单")
		return
	}
	if access.Role(r.Context(), kind, id) == "" {
		a.fail(w, r, 403, "你没有本期活动的权限")
		return
	}
	scope := access.Scope{Kind: kind, ID: id}
	if r.Method == http.MethodHead {
		// EventSource hides the HTTP status on a rejected reconnect.
		var exists bool
		err := a.db.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM project_sessions WHERE kind=? AND activity_id=?)`, kind, id).Scan(&exists)
		if err != nil {
			a.internal(w, r, err)
		} else if !exists {
			w.WriteHeader(http.StatusNotFound)
		}
		return
	}
	// Subscribe before reading the initial snapshot so concurrent commits are not lost.
	v := a.live.subscribe(r)
	if v == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	defer a.live.unsubscribe(v)
	controller := http.NewResponseController(w)
	var last []byte
	send := func(event string, data []byte) bool {
		if last == nil {
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			w.Header().Set("X-Accel-Buffering", "no")
		}
		_ = controller.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data); err != nil || controller.Flush() != nil {
			return false
		}
		_ = controller.SetWriteDeadline(time.Time{})
		return true
	}
	update := func(heartbeat bool) bool {
		var data []byte
		var err error
		if !heartbeat {
			if roster {
				// Totals can stay unchanged and two code resets can share a timestamp.
				// Compare the rows locally; only an empty object goes on the wire.
				var state string
				err = a.db.QueryRowContext(r.Context(), `SELECT json_group_array(json_array(
					c.archived,g.id,g.name,st.name,st.history_order,s.id,s.name,s.token,
					(SELECT count(*) FROM group_assets a WHERE a.student_id=s.id AND a.campaign_id=c.id AND a.deleted_by_student=0)
				) ORDER BY g.id,s.id) FROM collaborative_sessions c
				JOIN session_groups g ON g.campaign_id=c.id JOIN session_stations st ON st.id=g.station_id
				LEFT JOIN session_students s ON s.group_id=g.id AND s.campaign_id=c.id WHERE c.id=? GROUP BY c.id`, id).Scan(&state)
				signature := sha256.Sum256([]byte(state))
				data = signature[:]
			} else {
				data, err = a.liveSnapshot(r.Context(), scope)
			}
		}
		// Check again *after* reading the counts. A role may have been removed
		// while this reader waited for the single SQLite connection.
		var allowed bool
		if err == nil {
			allowed, err = a.liveAccess(r, scope)
		}
		if err != nil {
			if r.Context().Err() == nil {
				if last == nil && err == sql.ErrNoRows {
					a.fail(w, r, 404, "找不到该研学期次")
				} else if last == nil {
					a.internal(w, r, err)
				} else {
					a.logger.Error("live progress failed", "error", err)
				}
			}
			return false
		}
		select {
		case <-v.revoked:
			allowed = false
		default:
		}
		if !allowed {
			send("access", []byte("{}"))
			return false
		}
		if heartbeat {
			return send("ping", []byte("{}"))
		}
		if bytes.Equal(data, last) {
			return true
		}
		payload := data
		if roster {
			payload = []byte("{}")
		}
		if !send("progress", payload) {
			return false
		}
		last = data
		return true
	}
	if !update(false) {
		return
	}
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	// Rotate before the server's 60s timeout; each new request uses fresh cookies.
	renew := time.NewTimer(45 * time.Second)
	defer renew.Stop()
	var pending <-chan time.Time
	for {
		select {
		case <-r.Context().Done():
			return
		case <-v.revoked:
			send("access", []byte("{}"))
			return
		case _, ok := <-v.changed:
			if !ok {
				return
			}
			if pending == nil {
				pending = time.After(150 * time.Millisecond)
			}
		case <-pending:
			pending = nil
			if !update(false) {
				return
			}
		case <-heartbeat.C:
			if !update(true) {
				return
			}
		case <-renew.C:
			send("renew", []byte("{}"))
			return
		}
	}
}

// StopLive releases event streams before the HTTP server waits for requests.
func (a *App) StopLive() { a.live.stop() }
