package agents_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (f *fakeStore) RunEvents(_ context.Context, _, _ string, after int64, limit int) (agentstore.RunEvents, error) {
	out := agentstore.RunEvents{Finished: f.run != nil && f.run.Terminal()}
	for _, e := range f.events {
		if e.Seq > after && len(out.Items) < limit {
			out.Items = append(out.Items, e)
		}
	}
	if f.onRead != nil {
		f.onRead()
	}
	return out, f.err
}

func (f *fakeStore) RunTotals(context.Context, string, string) (agentstore.RunTotals, error) {
	return f.totals, f.err
}

func stateEvent(seq int64, s string) agentstore.RunEvent {
	return agentstore.RunEvent{Seq: seq, Type: api.AgentRunEventState, Data: json.RawMessage(`{"state":"` + s + `"}`)}
}

func TestListRunEvents(t *testing.T) {
	store := &fakeStore{run: &agentstore.Run{ID: runID, State: agentstore.StateSucceeded},
		events: []agentstore.RunEvent{stateEvent(1, "queued"), stateEvent(2, "running"), stateEvent(3, "succeeded")}}
	h := newHandler(store)
	path := map[string]string{"id": runID}
	for _, tc := range []struct {
		query    string
		status   int
		items    int
		next     int64
		finished bool
	}{
		{"", 200, 3, 3, true},
		{"?limit=2", 200, 2, 2, false},
		{"?after=2&limit=2", 200, 1, 3, true},
		{"?after=3", 200, 0, 3, true},
		{"?after=-1", 400, 0, 0, false},
		{"?after=x", 400, 0, 0, false},
		{"?limit=101", 400, 0, 0, false},
	} {
		rec := serve(h.ListRunEvents, api.PlanPro, http.MethodGet, "/v1/agent-runs/x/events"+tc.query, "", path)
		if rec.Code != tc.status {
			t.Fatalf("%q answered %d %s", tc.query, rec.Code, rec.Body)
		}
		if tc.status != 200 {
			continue
		}
		var page api.AgentRunEventList
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || page.Items == nil || len(page.Items) != tc.items ||
			page.NextAfter != tc.next || page.Finished != tc.finished {
			t.Errorf("%q: %s %v", tc.query, rec.Body, err)
		}
	}
	store.err = agentstore.ErrNotFound
	if rec := serve(h.ListRunEvents, api.PlanPro, http.MethodGet, "/", "", path); rec.Code != 404 || problemCode(t, rec) != api.CodeAgentRunNotFound {
		t.Fatalf("missing run %d %s", rec.Code, rec.Body)
	}
}

// A followed timeline sends each event once with its seq as the event ID,
// resumes after Last-Event-ID, and ends with the run.
func TestFollowRunEvents(t *testing.T) {
	run := &agentstore.Run{ID: runID, State: agentstore.StateRunning}
	store := &fakeStore{run: run, events: []agentstore.RunEvent{stateEvent(1, "queued"), stateEvent(2, "running")}}
	store.onRead = func() {
		if run.State == agentstore.StateRunning {
			run.State = agentstore.StateSucceeded
			store.events = append(store.events, stateEvent(3, "succeeded"))
		}
	}
	h := newHandler(store)
	h.StartStream = func(w http.ResponseWriter, r *http.Request) (http.ResponseWriter, context.Context, context.CancelFunc) {
		w.Header().Set("Content-Type", "text/event-stream")
		ctx, cancel := context.WithCancel(r.Context())
		return w, ctx, cancel
	}
	follow := func(plan api.Plan) *httptest.ResponseRecorder {
		// The URL of a reconnecting stream still carries its first cursor.
		req := httptest.NewRequest(http.MethodGet, "/v1/agent-runs/x/events?after=0", nil)
		req.SetPathValue("id", runID)
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Last-Event-ID", "1")
		rec := httptest.NewRecorder()
		h.ListRunEvents(rec, req, state.Account{ID: "11111111-1111-1111-1111-111111111111", Plan: plan})
		return rec
	}
	body := follow(api.PlanPro).Body.String()
	var ids []string
	for line := range strings.Lines(body) {
		if id, ok := strings.CutPrefix(line, "id: "); ok {
			ids = append(ids, strings.TrimSpace(id))
		}
	}
	if strings.Join(ids, ",") != "2,3,3" || !strings.Contains(body, "event: end\n") {
		t.Fatalf("stream ids %v:\n%s", ids, body)
	}
	if rec := follow(api.PlanFree); rec.Code != http.StatusTooManyRequests || problemCode(t, rec) != api.CodeAgentLimit {
		t.Fatalf("a plan without streams answered %d %s", rec.Code, rec.Body)
	}
	// A stream gives its slot back when it ends.
	for range api.AgentRunEventStreamsPerAccount[api.PlanPro.PlanIndex()] + 1 {
		if rec := follow(api.PlanPro); rec.Code != http.StatusOK {
			t.Fatalf("follow answered %d %s", rec.Code, rec.Body)
		}
	}
}

func TestGetRunUsage(t *testing.T) {
	boot := 900
	store := &fakeStore{totals: agentstore.RunTotals{ModelSpendMillicents: 1200, ModelBudgetMillicents: 200_000, ModelCalls: 4, ToolCalls: 7, BootMillis: &boot}}
	rec := serve(newHandler(store).GetRun, api.PlanPro, http.MethodGet, "/", "", map[string]string{"id": runID})
	var run api.AgentRun
	if err := json.Unmarshal(rec.Body.Bytes(), &run); err != nil || run.Usage == nil || run.Usage.ModelSpendMillicents != 1200 ||
		run.Usage.ModelCalls != 4 || run.Usage.ToolCalls != 7 || run.Usage.BootMS == nil || run.Usage.PeakMemoryMB != nil {
		t.Fatalf("run %s %v", rec.Body, err)
	}
}
