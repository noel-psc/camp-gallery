package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strconv"
	"sync"
	"time"

	"sweet-camp/internal/access"
	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/individual"
	"sweet-camp/internal/submission"
)

// A notification invalidates a snapshot; it never carries another teacher's data.
// One buffered signal per viewer suffices even when a whole class submits at once.
type liveHub struct {
	mu      sync.Mutex
	viewers map[*liveViewer][32]byte
}

type liveViewer struct {
	changed chan struct{}
	revoked chan struct{}
}

func (a *App) registerLive() {
	a.live.viewers = make(map[*liveViewer][32]byte)
	a.mux.HandleFunc("GET /admin/live", a.adminOnly(a.liveProgress))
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
	GroupCount     int           `json:"groupCount"`
	GroupPublished int           `json:"groupPublished"`
	CampPublished  bool          `json:"campPublished"`
	Stations       []liveStation `json:"stations,omitempty"`
}

type liveStation struct {
	ID        int64 `json:"id"`
	Camp      bool  `json:"camp,omitempty"`
	Students  int   `json:"students"`
	Submitted int   `json:"submitted"`
	Assets    int   `json:"assets"`
	Version   int   `json:"version"`
}

func (a *App) liveDashboard(ctx context.Context, campaign int64) (livePeriod, error) {
	// Teaching-only stops have no showcase and do not count as groups.
	rows, err := a.db.QueryContext(ctx, `SELECT sh.station_id,sh.scope='camp',
		(SELECT count(*) FROM session_students WHERE campaign_id=sh.campaign_id AND group_id=sh.group_id),
		coalesce(p.submitted,0), CASE WHEN sh.scope='camp' THEN
			(SELECT count(*) FROM group_assets WHERE campaign_id=sh.campaign_id AND scope='camp' AND deleted_by_student=0)
			ELSE coalesce(p.assets,0) END, coalesce(v.version_no,0)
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
		if err := rows.Scan(&s.ID, &s.Camp, &s.Students, &s.Submitted, &s.Assets, &s.Version); err != nil {
			return livePeriod{}, err
		}
		p.Students += s.Students
		p.Submitted += s.Submitted
		p.Works += s.Assets
		if s.Camp {
			p.CampPublished = s.Version > 0
		} else {
			p.GroupCount++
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

func (a *App) liveSnapshot(ctx context.Context, campaign, activity int64) ([]byte, error) {
	if activity != 0 {
		p, err := individual.ActivityProgress(ctx, a.db, activity)
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]livePeriod{"activity-" + strconv.FormatInt(activity, 10): {
			Students: p.Students, Submitted: p.Submitted, Works: p.Works,
		}})
	}
	if campaign != 0 {
		period, err := a.liveDashboard(ctx, campaign)
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]livePeriod{"campaign-" + strconv.FormatInt(campaign, 10): period})
	}
	board, err := a.listWorkbench(ctx, a.now())
	if err != nil {
		return nil, err
	}
	periods := make(map[string]livePeriod, board.Total)
	for _, section := range board.Sections {
		for _, e := range section.Entries {
			prefix := "activity-"
			if e.Collaborative {
				prefix = "campaign-"
			}
			periods[prefix+strconv.FormatInt(e.ID, 10)] = livePeriod{
				Students: e.Students, Submitted: e.Submitted, Works: e.Works,
				GroupCount: e.GroupCount, GroupPublished: e.GroupPublished, CampPublished: e.CampPublished,
			}
		}
	}
	return json.Marshal(periods)
}

func (a *App) liveAccess(r *http.Request) (bool, error) {
	before := access.From(r.Context())
	if before == nil {
		return a.isAdmin(r), nil
	}
	current, err := a.currentTeacher(r)
	return current != nil && current.ID == before.ID && maps.Equal(current.Roles, before.Roles), err
}

func (a *App) liveProgress(w http.ResponseWriter, r *http.Request) {
	var campaign, activity int64
	if q := r.URL.Query(); q.Has("activity") {
		var err error
		activity, err = parseID(q.Get("activity"))
		if err != nil || len(q["activity"]) != 1 || q.Has("campaign") {
			a.fail(w, r, 400, "请选择一期活动")
			return
		}
		if access.Role(r.Context(), "individual", activity) == "" {
			a.fail(w, r, 403, "你没有本期活动的权限")
			return
		}
	} else if q.Has("campaign") {
		var err error
		campaign, err = parseID(q.Get("campaign"))
		if err != nil || len(q["campaign"]) != 1 {
			a.fail(w, r, 400, "无效的活动编号")
			return
		}
		if !a.collaborativeAdminRequireMember(w, r, campaign) {
			return
		}
	}
	roster := campaign != 0 && r.URL.Query().Get("view") == "roster"
	if r.Method == http.MethodHead {
		return // EventSource doesn't expose the HTTP status on a rejected reconnect.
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
				// Two students can swap submission states in one notification window.
				// Compare individual counts locally; never send the comparison key.
				var state string
				err = a.db.QueryRowContext(r.Context(), `SELECT json_group_array(json_array(
					c.archived,g.id,g.name,st.name,st.history_order,s.id,s.name,s.token_reset_at,
					(SELECT count(*) FROM group_assets a WHERE a.student_id=s.id AND a.campaign_id=c.id AND a.deleted_by_student=0)
				) ORDER BY g.id,s.id) FROM collaborative_sessions c
				JOIN session_groups g ON g.campaign_id=c.id JOIN session_stations st ON st.id=g.station_id
				LEFT JOIN session_students s ON s.group_id=g.id AND s.campaign_id=c.id WHERE c.id=?`, campaign).Scan(&state)
				signature := sha256.Sum256([]byte(state))
				data = signature[:]
			} else {
				data, err = a.liveSnapshot(r.Context(), campaign, activity)
			}
		}
		// Check again *after* reading the counts. A role may have been removed
		// while this reader waited for the single SQLite connection.
		var allowed bool
		if err == nil {
			allowed, err = a.liveAccess(r)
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
