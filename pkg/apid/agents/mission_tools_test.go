package agents_test

// ADR-20261218143724 slice 1a, against migrated Postgres: missions, the
// threads handoffs add to them, their limits, closing and the timeline.
import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// rootHandoffsEndpoint lets other-app hand work back to my-api.
const rootHandoffsEndpoint = "88888888-8888-4888-8888-888888888888"

func newMissionFixture(t *testing.T) *eventFixture {
	t.Helper()
	f := newHandoffFixture(t)
	f.h.MissionsReleased = func(context.Context, state.Account, string) bool { return true }
	f.sql(t, `INSERT INTO managed_realtime_endpoints(id,account_id,app_id,slug,callback_url,callback_auth_token_sealed)
	 VALUES ($1,$2,$3,'handoffs','https://example.test/root-handoffs','test')`, rootHandoffsEndpoint, callbackAccount, eventApp)
	f.sql(t, `INSERT INTO managed_realtime_consumer_groups(endpoint_id,channel,name,assigned_sequence,lease_seconds,max_attempts,ordering_metadata_key)
	 VALUES ($1,'agent-inbox','slices',0,120,5,'thread_id')`, rootHandoffsEndpoint)
	return f
}

type missionResult struct {
	ID          string `json:"mission_id"`
	State       string
	Root        bool
	Depth       int
	LiveThreads int `json:"live_threads"`
	Handoffs    int
	Limits      struct {
		MaxDepth    int `json:"max_depth"`
		MaxHandoffs int `json:"max_handoffs"`
	}
}

func mission(t *testing.T, text, state string) missionResult {
	t.Helper()
	var m missionResult
	if json.Unmarshal([]byte(text), &m) != nil || m.ID == "" || m.State != state {
		t.Fatalf("want mission %s: %s", state, text)
	}
	return m
}

func (f *eventFixture) timeline(t *testing.T, thread string) []string {
	t.Helper()
	var kinds []string
	after := int64(0)
	for range 20 {
		var page struct {
			Events []struct {
				Kind, Reason string
			}
			Next int64 `json:"next_after"`
		}
		text := f.call(t, thread, "get_mission_timeline", "timeline-"+time.Now().Format("150405.000000000"), map[string]any{"after": after})
		if json.Unmarshal([]byte(text), &page) != nil {
			t.Fatalf("timeline: %s", text)
		}
		for _, e := range page.Events {
			kinds = append(kinds, strings.TrimSuffix(e.Kind+":"+e.Reason, ":"))
		}
		if page.Next == 0 {
			return kinds
		}
		after = page.Next
	}
	t.Fatal("timeline did not end")
	return nil
}

func TestMissionStartJoinAndTimeline(t *testing.T) {
	f := newMissionFixture(t)
	w := httptest.NewRecorder()
	f.h.Toolset(w, httptest.NewRequest("GET", "/", nil))
	for _, name := range []string{"start_mission", "get_mission", "get_mission_timeline", "finish_mission", "cancel_mission"} {
		if !strings.Contains(w.Body.String(), `"name":"gregale_`+name+`"`) {
			t.Fatal(name)
		}
	}
	if text := f.call(t, "root", "get_mission", "none", map[string]any{}); !strings.Contains(text, "not in a mission") {
		t.Fatal(text)
	}
	args := map[string]any{"title": "Ship the release", "budget_cents": 500, "max_handoffs": 2}
	started := f.call(t, "root", "start_mission", "start", args)
	m := mission(t, started, "open")
	if !m.Root || m.Depth != 0 || m.LiveThreads != 1 || m.Limits.MaxHandoffs != 2 || m.Limits.MaxDepth != 4 {
		t.Fatalf("started: %s", started)
	}
	if f.call(t, "root", "start_mission", "start", args) != started {
		t.Fatal("start replay")
	}
	// Reusing the call ID with other arguments cannot change the result.
	args["title"] = "Something else"
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "root"})
	inv := invocation(token, "root", "start", args)
	inv["operation"] = "gregale_start_mission"
	if code := f.invokeAs(t, inv, &f.caller); code != 409 {
		t.Fatalf("reused call ID: %d", code)
	}
	if text := f.call(t, "root", "start_mission", "again", args); !strings.Contains(text, "already belongs") {
		t.Fatal(text)
	}

	id := handoffID(t, f.call(t, "root", "handoff", "send", map[string]any{"agent": "other-app", "task": "build"}), "pending")
	thread := "handoff-" + id
	member := mission(t, f.receiveHandoff(t, thread, "get_mission", "look", map[string]any{}), "open")
	if member.ID != m.ID || member.Root || member.Depth != 1 || member.LiveThreads != 2 || member.Handoffs != 1 {
		t.Fatalf("member: %+v", member)
	}
	if text := f.receiveHandoff(t, thread, "cancel_mission", "takeover", map[string]any{}); !strings.Contains(text, "only the thread that started") {
		t.Fatal(text)
	}
	handoffID(t, f.receiveHandoff(t, thread, "accept_handoff", "take", map[string]string{"handoff_id": id}), "accepted")
	handoffID(t, f.receiveHandoff(t, thread, "complete_handoff", "done", map[string]any{"handoff_id": id, "result": "built"}), "completed")

	// The receiving thread may not hand work back to an agent above it.
	back := map[string]any{"agent": "my-api", "task": "review"}
	if text := f.receiveHandoff(t, thread, "handoff", "back", back); !strings.HasPrefix(text, "mission_cycle") {
		t.Fatal(text)
	}
	// A thread outside the mission is not limited by it.
	handoffID(t, f.call(t, "outsider", "handoff", "free-1", map[string]any{"agent": "other-app", "task": "a"}), "pending")
	handoffID(t, f.call(t, "outsider", "handoff", "free-2", map[string]any{"agent": "other-app", "task": "b"}), "pending")
	handoffID(t, f.call(t, "root", "handoff", "second", map[string]any{"agent": "other-app", "task": "test"}), "pending")
	if text := f.call(t, "root", "handoff", "third", map[string]any{"agent": "other-app", "task": "x"}); !strings.HasPrefix(text, "mission_handoff_limit") {
		t.Fatal(text)
	}
	got := strings.Join(f.timeline(t, "root"), ",")
	want := "started,handoff_offered,handoff_accepted,handoff_completed,refused:mission_cycle,handoff_offered,refused:mission_handoff_limit"
	if got != want {
		t.Fatalf("timeline\n got %s\nwant %s", got, want)
	}
	if text := f.receiveHandoff(t, thread, "get_mission_timeline", "peek", map[string]any{}); !strings.Contains(text, "only the thread that started") {
		t.Fatal(text)
	}
}

func TestMissionDepthLimit(t *testing.T) {
	f := newMissionFixture(t)
	mission(t, f.call(t, "root", "start_mission", "start", map[string]any{"budget_cents": 500, "title": "Shallow", "max_depth": 1, "allow_revisits": true}), "open")
	id := handoffID(t, f.call(t, "root", "handoff", "send", map[string]any{"agent": "other-app", "task": "go"}), "pending")
	text := f.receiveHandoff(t, "handoff-"+id, "handoff", "deeper", map[string]any{"agent": "my-api", "task": "more"})
	if !strings.HasPrefix(text, "mission_depth_exceeded: the mission's max_depth is 1, observed 2") {
		t.Fatal(text)
	}
}

func TestMissionCancelStopsWork(t *testing.T) {
	f := newMissionFixture(t)
	mission(t, f.call(t, "root", "start_mission", "start", map[string]any{"budget_cents": 500, "title": "Cancel me"}), "open")
	before := handoffID(t, f.call(t, "root", "handoff", "early", map[string]any{"agent": "other-app", "task": "x"}), "pending")
	id := handoffID(t, f.call(t, "root", "handoff", "send", map[string]any{"agent": "other-app", "task": "go"}), "pending")
	thread := "handoff-" + id
	handoffID(t, f.receiveHandoff(t, thread, "accept_handoff", "take", map[string]string{"handoff_id": id}), "accepted")
	// The early offer, and the acceptance that superseded the second offer.
	f.deliverHandoff(t, 2)

	cancelled := f.call(t, "root", "cancel_mission", "stop", map[string]any{})
	if m := mission(t, cancelled, "cancelled"); m.LiveThreads != 0 {
		t.Fatal(cancelled)
	}
	if f.call(t, "root", "cancel_mission", "stop-again", map[string]any{}) == "" {
		t.Fatal("repeat cancel")
	}
	if text := f.call(t, "root", "finish_mission", "finish", map[string]any{}); !strings.HasPrefix(text, "mission_closed") {
		t.Fatal(text)
	}
	for _, h := range []string{before, id} {
		var st string
		if err := f.pool.QueryRow(t.Context(), "SELECT state FROM agent_handoffs WHERE id=$1", h).Scan(&st); err != nil || st != "cancelled" {
			t.Fatalf("handoff %s: %s %v", h, st, err)
		}
	}
	// Both participants hear about the cancellation.
	f.deliverHandoff(t, 2)
	// A member's further tool calls are refused, but it can read its mission.
	if text := f.receiveHandoff(t, thread, "get_handoff", "after", map[string]string{"handoff_id": id}); !strings.HasPrefix(text, "mission_closed") {
		t.Fatal(text)
	}
	mission(t, f.receiveHandoff(t, thread, "get_mission", "read", map[string]any{}), "cancelled")
	if text := f.call(t, "root", "handoff", "late", map[string]any{"agent": "other-app", "task": "x"}); !strings.HasPrefix(text, "mission_closed") {
		t.Fatal(text)
	}
	got := strings.Join(f.timeline(t, "root"), ",")
	if got != "started,handoff_offered,handoff_offered,handoff_accepted,handoff_cancelled:mission_cancelled,handoff_cancelled:mission_cancelled,cancelled" {
		t.Fatal(got)
	}
}

func TestMissionDeadlineAndRetention(t *testing.T) {
	f := newMissionFixture(t)
	mission(t, f.call(t, "root", "start_mission", "start", map[string]any{"budget_cents": 500, "title": "Short", "expires_in": "10s"}), "open")
	id := handoffID(t, f.call(t, "root", "handoff", "send", map[string]any{"agent": "other-app", "task": "go", "expires_in": "1h"}), "pending")
	f.deliverHandoff(t, 1)
	f.now = f.now.Add(10 * time.Second)
	// Reads agree with the deadline before the sweep runs.
	mission(t, f.receiveHandoff(t, "handoff-"+id, "get_mission", "read", map[string]any{}), "expired")
	f.deliverHandoff(t, 1)
	var st, ms string
	if err := f.pool.QueryRow(t.Context(), `SELECT h.state, m.state FROM agent_handoffs h, agent_missions m WHERE h.id=$1`, id).Scan(&st, &ms); err != nil ||
		st != "cancelled" || ms != "expired" {
		t.Fatalf("after sweep: %s %s %v", st, ms, err)
	}
	f.now = f.now.Add(31 * 24 * time.Hour)
	f.deliverHandoff(t, 0)
	var n int
	if err := f.pool.QueryRow(t.Context(), "SELECT (SELECT count(*) FROM agent_missions) + (SELECT count(*) FROM agent_mission_threads) + (SELECT count(*) FROM agent_mission_events)").Scan(&n); err != nil || n != 0 {
		t.Fatalf("retained %d: %v", n, err)
	}
}

func TestMissionsUnreleased(t *testing.T) {
	f := newMissionFixture(t)
	f.h.MissionsReleased = func(context.Context, state.Account, string) bool { return false }
	if text := f.call(t, "root", "start_mission", "start", map[string]any{"budget_cents": 500, "title": "No"}); !strings.Contains(text, "not available") {
		t.Fatal(text)
	}
	f.h.MissionsReleased = nil
	w := httptest.NewRecorder()
	f.h.Toolset(w, httptest.NewRequest("GET", "/", nil))
	if strings.Contains(w.Body.String(), "gregale_start_mission") {
		t.Fatal("listed without the flag check")
	}
}
