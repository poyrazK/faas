package agents_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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

func (f *fakeStore) RunOutcomeChecks(context.Context, string, string) ([]api.AgentRunOutcomeCheck, error) {
	return f.checks, f.err
}

func (f *fakeStore) RunSteps(context.Context, string, string) (agentstore.RunSteps, error) {
	return f.steps, f.err
}

func (f *fakeStore) ToolCallsAfterStep(_ context.Context, _, runID string, step int) (*int64, error) {
	f.countedAfter = fmt.Sprintf("%s/%d", runID, step)
	return new(int64(3)), f.countErr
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

func (f *fakeStore) RunEventContent(context.Context, string, string, int64) (agentstore.RunEventContent, error) {
	return f.content, f.err
}

// adr: 20261222121500 amendment 1 — a version records content only when it
// says so, and reports it.
func TestCreateAgentRecordContentIsOptIn(t *testing.T) {
	for body, want := range map[string]bool{
		`{"name":"t","harness":{"preset":"codex"},"prompt_template":"p"}`:                        false,
		`{"name":"t","harness":{"preset":"codex"},"prompt_template":"p","record_content":false}`: false,
		`{"name":"t","harness":{"preset":"codex"},"prompt_template":"p","record_content":true}`:  true,
	} {
		store := &fakeStore{}
		rec := serve(newHandler(store).CreateAgent, api.PlanPro, http.MethodPost, "/v1/agents", body, nil)
		if rec.Code != http.StatusCreated || store.spec.RecordContent != want || strings.Contains(rec.Body.String(), `"record_content":true`) != want {
			t.Errorf("%s: %d, stored %v, %s", body, rec.Code, store.spec.RecordContent, rec.Body)
		}
	}
}

// adr: 20261222121500 amendment 5 — a version stops a looping run only when it
// says so, and at no fewer repeats than make a loop.
func TestCreateAgentLoopLimit(t *testing.T) {
	for limit, status := range map[int]int{0: 201, 5: 201, 100: 201, 4: 400, 101: 400, -1: 400} {
		store := &fakeStore{}
		body := fmt.Sprintf(`{"name":"t","harness":{"preset":"codex"},"prompt_template":"p","loop_limit":%d}`, limit)
		if rec := serve(newHandler(store).CreateAgent, api.PlanPro, http.MethodPost, "/v1/agents", body, nil); rec.Code != status || store.spec.LoopLimit != limit && status == 201 {
			t.Errorf("%d: %d, stored %d: %s", limit, rec.Code, store.spec.LoopLimit, rec.Body)
		}
	}
}

func TestGetRunEventContent(t *testing.T) {
	input, at := `{"url":"x"}`, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	store := &fakeStore{content: agentstore.RunEventContent{Type: api.AgentRunEventToolStarted, Input: &input, InputTruncated: true, RecordedAt: at}}
	h := newHandler(store)
	get := func(seq string) *httptest.ResponseRecorder {
		return serve(h.GetRunEventContent, api.PlanPro, http.MethodGet, "/", "", map[string]string{"id": runID, "seq": seq})
	}
	rec := get("4")
	var got api.AgentRunEventContent
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != 200 || got.Seq != 4 || got.Type != "tool_started" || got.Input == nil ||
		*got.Input != input || !got.InputTruncated || got.Output != nil || !got.ExpiresAt.Equal(at.AddDate(0, 0, api.AgentRunContentRetentionDays)) ||
		rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("content %d %s %v", rec.Code, rec.Body, err)
	}
	for _, seq := range []string{"0", "-1", "x"} {
		if rec := get(seq); rec.Code != 400 {
			t.Errorf("seq %q answered %d", seq, rec.Code)
		}
	}
	for err, code := range map[error]string{agentstore.ErrNoContent: api.CodeAgentRunContentNotFound, agentstore.ErrNotFound: api.CodeAgentRunNotFound} {
		store.err = err
		if rec := get("4"); rec.Code != 404 || problemCode(t, rec) != code {
			t.Errorf("%v answered %d %s", err, rec.Code, rec.Body)
		}
	}
}
