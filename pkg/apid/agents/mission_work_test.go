package agents_test

// ADR-20261218143724 slice 1b, against migrated Postgres: queued jobs count
// against the mission, a worker that claims one joins it, and ending the
// mission cancels the jobs it started. The account owner lists, reads and
// cancels missions.
import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestMissionJobsJoinLimitAndCancel(t *testing.T) {
	f := newMissionFixture(t)
	bindAgentTestQueue(t, f)
	m := mission(t, f.call(t, "root", "start_mission", "start", map[string]any{"title": "Fan out", "max_depth": 1, "max_jobs": 2}), "open")
	if !strings.Contains(f.call(t, "root", "get_mission", "limits", map[string]any{}), `"max_jobs":2`) {
		t.Fatal("max_jobs not shown")
	}
	job := map[string]any{"queue": "jobs", "payload": map[string]any{"n": 1}}
	first := queueResult(t, f.call(t, "root", "enqueue", "one", job), "queued")
	// A replay is the same job, not a second one.
	queueResult(t, f.call(t, "root", "enqueue", "one", job), "queued")
	batch := map[string]any{"queue": "jobs", "items": []any{map[string]any{"n": 2}, map[string]any{"n": 3}}}
	if text := f.call(t, "root", "enqueue_batch", "two", batch); !strings.HasPrefix(text, "mission_job_limit: the mission's max_jobs is 2, observed 3") {
		t.Fatal(text)
	}
	second := queueResult(t, f.call(t, "root", "enqueue", "last", map[string]any{"queue": "jobs", "payload": map[string]any{"n": 4}}), "queued")
	// A job outside any mission is not limited by it.
	queueResult(t, f.call(t, "outsider", "enqueue", "free", job), "queued")

	claim := queueResult(t, f.call(t, "worker", "claim_work", "claim", map[string]string{"queue": "jobs"}), "claimed")
	if claim.MessageID != first.MessageID {
		t.Fatalf("claimed %s, want %s", claim.MessageID, first.MessageID)
	}
	worker := mission(t, f.call(t, "worker", "get_mission", "look", map[string]any{}), "open")
	if worker.ID != m.ID || worker.Depth != 1 || worker.Root {
		t.Fatalf("worker: %+v", worker)
	}
	// The worker's own jobs would be claimed below max_depth.
	if text := f.call(t, "worker", "enqueue", "deeper", job); !strings.HasPrefix(text, "mission_depth_exceeded") {
		t.Fatal(text)
	}

	mission(t, f.call(t, "root", "cancel_mission", "stop", map[string]any{}), "cancelled")
	f.deliverHandoff(t, 0)
	for _, id := range []string{first.MessageID, second.MessageID} {
		var cancelled bool
		if err := f.pool.QueryRow(t.Context(), `SELECT cancelled_at IS NOT NULL FROM agent_mission_work WHERE refs @> ARRAY[$1::text]`, id).Scan(&cancelled); err != nil || !cancelled {
			t.Fatalf("work for %s not cancelled: %v", id, err)
		}
	}
	if text := f.call(t, "worker", "complete_work", "done", map[string]string{"queue": "jobs", "claim_id": claim.ClaimID}); !strings.HasPrefix(text, "mission_closed") {
		t.Fatal(text)
	}
	status := queueResult(t, f.call(t, "outsider", "queue_status", "status", map[string]string{"queue": "jobs"}), "active")
	if status.Counts == nil || status.Counts.Pending != 1 {
		t.Fatalf("only the outsider's job stays pending: %+v", status.Counts)
	}
	got := strings.Join(f.timeline(t, "root"), ",")
	want := "started,work_started:job,refused:mission_job_limit,work_started:job,job_claimed:job,refused:mission_depth_exceeded,cancelled,work_cancelled:job,work_cancelled:job"
	if got != want {
		t.Fatalf("timeline\n got %s\nwant %s", got, want)
	}
}

func TestMissionOwnerRoutes(t *testing.T) {
	f := newMissionFixture(t)
	acct := f.caller.Account
	m := mission(t, f.call(t, "root", "start_mission", "start", map[string]any{"title": "Owner view"}), "open")
	f.now = f.now.Add(time.Second)
	mission(t, f.call(t, "other-root", "start_mission", "start", map[string]any{"title": "Second"}), "open")
	serve := func(fn func(http.ResponseWriter, *http.Request, state.Account), method, target, id string, as state.Account) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, target, nil)
		r.SetPathValue("id", id)
		w := httptest.NewRecorder()
		fn(w, r, as)
		return w
	}
	var list api.AgentMissionList
	w := serve(f.h.ListMissions, "GET", "/v1/agent-missions?limit=1&state=open", "", acct)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Items) != 1 || list.Items[0].Title != "Second" || list.NextBefore == "" {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	w = serve(f.h.ListMissions, "GET", "/v1/agent-missions?before="+list.NextBefore, "", acct)
	if json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Items) != 1 || list.Items[0].ID != m.ID || list.Items[0].RootThread != "root" ||
		list.Items[0].Limits.MaxJobs != api.AgentMissionDefaultJobs {
		t.Fatalf("second page: %s", w.Body)
	}
	if w = serve(f.h.ListMissions, "GET", "/v1/agent-missions?state=bogus", "", acct); w.Code != 400 {
		t.Fatalf("bad state: %d", w.Code)
	}
	stranger := acct
	stranger.ID = "00000000-0000-4000-8000-00000000dead"
	if w = serve(f.h.GetMission, "GET", "/", m.ID, stranger); w.Code != 404 {
		t.Fatalf("other account read: %d", w.Code)
	}
	if w = serve(f.h.CancelMission, "POST", "/", m.ID, stranger); w.Code != 404 {
		t.Fatalf("other account cancel: %d", w.Code)
	}
	var got api.AgentMission
	if w = serve(f.h.CancelMission, "POST", "/", m.ID, acct); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.State != "cancelled" {
		t.Fatalf("cancel: %d %s", w.Code, w.Body)
	}
	if w = serve(f.h.CancelMission, "POST", "/", m.ID, acct); w.Code != 200 {
		t.Fatalf("repeat cancel: %d", w.Code)
	}
	if text := f.call(t, "root", "handoff", "late", map[string]any{"agent": "other-app", "task": "x"}); !strings.HasPrefix(text, "mission_closed") {
		t.Fatal(text)
	}
	var events api.AgentMissionEventList
	w = serve(f.h.MissionEvents, "GET", "/v1/agent-missions/x/events?after=0", m.ID, acct)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &events) != nil || len(events.Events) != 2 ||
		events.Events[0].Kind != "started" || events.Events[1].Kind != "cancelled" {
		t.Fatalf("events: %d %s", w.Code, w.Body)
	}
}
