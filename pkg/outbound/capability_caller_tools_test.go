package outbound

// adr: 20261227160000 §2

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

// fakeCallerStore answers the n-th read with answer(n).
type fakeCallerStore struct {
	refuse  error
	expires time.Time
	answer  func(reads int) (*CallerToolAnswer, error)
	asked   []CallerToolRequest
	reads   int
	closed  []string
}

func (f *fakeCallerStore) RequestCallerTool(_ context.Context, _ AgentRunIdentity, req CallerToolRequest) (CallerToolCall, error) {
	if f.refuse != nil {
		return CallerToolCall{}, f.refuse
	}
	f.asked = append(f.asked, req)
	return CallerToolCall{ID: "call-1", ExpiresAt: f.expires}, nil
}

func (f *fakeCallerStore) TakeCallerToolAnswer(context.Context, AgentRunIdentity, string) (*CallerToolAnswer, error) {
	f.reads++
	return f.answer(f.reads)
}

func (f *fakeCallerStore) CloseCallerTool(_ context.Context, _ AgentRunIdentity, id string) error {
	f.closed = append(f.closed, id)
	return nil
}

func callerPolicy(tools ...api.AgentCallerTool) *api.AgentCapabilityPolicy {
	return &api.AgentCapabilityPolicy{CallerTools: tools}
}

func TestCallerToolCall(t *testing.T) {
	declared := api.AgentCallerTool{Name: "find_order", Description: "Finds an order.",
		InputSchema: json.RawMessage(`{"type":"object","required":["id"],"properties":{"id":{"type":"integer"}}}`), TimeoutSec: 20}
	none := func(int) (*CallerToolAnswer, error) { return nil, nil }
	for _, tc := range []struct {
		name, args string
		store      *fakeCallerStore
		want       string
		isErr      bool
		asked      int
		closed     bool
	}{
		{"answered after a wait", `{"id":7}`, &fakeCallerStore{expires: time.Now().Add(time.Hour), answer: func(n int) (*CallerToolAnswer, error) {
			if n < 3 {
				return nil, nil
			}
			return &CallerToolAnswer{Content: "shipped"}, nil
		}}, "shipped", false, 1, false},
		{"the code failed", `{"id":7}`, &fakeCallerStore{expires: time.Now().Add(time.Hour), answer: func(int) (*CallerToolAnswer, error) {
			return &CallerToolAnswer{Content: "no such order", IsError: true}, nil
		}}, "no such order", true, 1, false},
		{"no answer", `{"id":7}`, &fakeCallerStore{expires: time.Now().Add(-time.Minute), answer: none}, "got no answer", true, 1, true},
		{"refused", `{"id":7}`, &fakeCallerStore{refuse: ErrCallerToolRefused}, "cannot be called now", true, 0, false},
		{"against the schema", `{"id":"x"}`, &fakeCallerStore{answer: none}, "do not match the input schema", true, 0, false},
		{"not an object", `[1]`, &fakeCallerStore{answer: none}, "must be a JSON object", true, 0, false},
		{"NUL", `{"id":7,"a":"\u0000"}`, &fakeCallerStore{answer: none}, "without NUL", true, 0, false},
		{"too large", `{"id":7,"a":"` + strings.Repeat("x", api.AgentCallerToolArgumentsMaxBytes) + `"}`, &fakeCallerStore{answer: none}, "at most", true, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool := callerTools(tc.store, callerPolicy(declared), time.Millisecond)[0].(*callerTool)
			text, isErr, err := tool.Call(t.Context(), capabilityTestRun, json.RawMessage(tc.args))
			if err != nil || isErr != tc.isErr || !strings.Contains(text, tc.want) {
				t.Fatalf("%q %v %v", text, isErr, err)
			}
			if len(tc.store.asked) != tc.asked || (len(tc.store.closed) == 1) != tc.closed {
				t.Errorf("asked %+v, closed %v", tc.store.asked, tc.store.closed)
			}
			if tc.asked == 1 && (tc.store.asked[0].Tool != "find_order" || tc.store.asked[0].Timeout != 20*time.Second) {
				t.Errorf("asked %+v", tc.store.asked[0])
			}
		})
	}
	// A run that goes away and a store that fails both close the call.
	for name, answer := range map[string]func(int) (*CallerToolAnswer, error){"gone": none, "store": func(int) (*CallerToolAnswer, error) { return nil, errors.New("down") }} {
		store := &fakeCallerStore{expires: time.Now().Add(time.Hour), answer: answer}
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		_, _, err := callerTools(store, callerPolicy(declared), time.Millisecond)[0].(*callerTool).Call(ctx, capabilityTestRun, json.RawMessage(`{"id":7}`))
		cancel()
		if err == nil || len(store.closed) != 1 {
			t.Errorf("%s: err %v, closed %v", name, err, store.closed)
		}
	}
}

// Caller tools are listed for the run that declares them, and only while
// the platform has them switched on.
func TestCapabilityGatewayListsCallerTools(t *testing.T) {
	for _, on := range []bool{true, false} {
		policy := callerPolicy(api.AgentCallerTool{Name: "find_order", Description: "d", ReadOnly: true},
			api.AgentCallerTool{Name: "refund", Description: "d", Mode: api.AgentCapabilityDeny})
		policy.Tools = []api.AgentCapabilityTool{{Name: "web_fetch", Mode: api.AgentCapabilityAllow}}
		store := &fakeCapabilityStore{running: true, caps: AgentRunCapabilities{Policy: policy, Plan: api.PlanPro}}
		metrics, err := NewCapabilityMetrics(prometheus.NewRegistry())
		if err != nil {
			t.Fatal(err)
		}
		g, err := NewCapabilityGateway(store, []CapabilityTool{&fakeTool{name: "web_fetch", enabled: true}}, metrics)
		if err != nil {
			t.Fatal(err)
		}
		g.ApprovalPoll = time.Millisecond
		want := []string{"web_fetch"}
		if on {
			g.CallerTools = &fakeCallerStore{expires: time.Now().Add(time.Hour), answer: func(int) (*CallerToolAnswer, error) { return &CallerToolAnswer{Content: "shipped"}, nil }}
			want = []string{"find_order", "web_fetch"}
		}
		h := &Handler{Capabilities: g}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			run := capabilityTestRun
			h.ServeHTTP(w, r.WithContext(withRelayPrincipal(r.Context(), relayPrincipal{agentRun: &run})))
		}))
		cs := connect(t, srv)
		got := listed(t, cs)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("on=%v: listed %v, want %v", on, got, want)
		}
		if on {
			if text, isErr := callText(t, cs, "find_order"); isErr || !strings.Contains(text, "shipped") || store.calls != 1 {
				t.Errorf("call %q error=%v, counted %d", text, isErr, store.calls)
			}
		}
		_ = cs.Close()
		srv.Close()
	}
}

// On Postgres a call queues one webhook, stops at the pending cap, and its
// answer is given once, taken once and not kept.
func TestPostgresCallerTools(t *testing.T) {
	pool := agentRunsPool(t)
	ctx := context.Background()
	account, hook := uuid.NewString(), uuid.NewString()
	for _, q := range []struct {
		sql  string
		args []any
	}{{`INSERT INTO accounts (id, plan) VALUES ($1, 'pro')`, []any{account}},
		{`INSERT INTO app_webhooks (id, account_id, scope, event_filter) VALUES ($1, $2, 'account', $3)`, []any{hook, account, []string{api.AgentRunToolCallRequestedWebhookEvent}}}} {
		if _, err := pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	store := agents.New(pool)
	agent, _, err := store.CreateAgent(ctx, account, "shop", "", agents.VersionSpec{Harness: agents.Harness{Preset: "codex"}, PromptTemplate: "go", TimeoutSec: 300,
		CapabilityPolicy: callerPolicy(api.AgentCallerTool{Name: "find_order", Description: "d"})}, 10)
	if err != nil {
		t.Fatal(err)
	}
	run, _, err := store.AdmitRun(ctx, agents.Admission{AccountID: account, Agent: "shop", Trigger: "api",
		Limits: agents.AdmitLimits{RunsPerDay: 10, QueuedMax: 10, TimeoutMaxSec: 3600, RAMMBMax: 4096}})
	if err != nil {
		t.Fatal(err)
	}
	lease := uuid.NewString()
	if _, found, err := store.ClaimRun(ctx, "agentd-1", lease, time.Minute, func(string) int { return 5 }); err != nil || !found {
		t.Fatalf("claim %v %v", found, err)
	}
	a, err := NewPostgresAgentRuns(pool)
	if err != nil {
		t.Fatal(err)
	}
	identity := AgentRunIdentity{AccountID: account, RunID: run.ID, LeaseToken: lease, AgentID: agent.ID, AgentVersion: 1}
	req := CallerToolRequest{Tool: "find_order", Arguments: json.RawMessage(`{"id":7}`), Timeout: time.Hour}
	if _, err := a.RequestCallerTool(ctx, identity, req); !errors.Is(err, ErrCallerToolRefused) {
		t.Fatalf("a starting run called: %v", err)
	}
	if err := store.MarkRunning(ctx, run.ID, lease, "agents-1", "agent-"+run.ID, 1000); err != nil {
		t.Fatal(err)
	}
	call, err := a.RequestCallerTool(ctx, identity, req)
	if err != nil {
		t.Fatal(err)
	}
	if left := time.Until(call.ExpiresAt); left > 300*time.Second {
		t.Errorf("the call outlives its run: %s", left)
	}
	var payload api.AgentRunToolCallRequestedWebhookPayload
	var raw []byte
	if err := pool.QueryRow(ctx, `SELECT payload FROM app_webhook_deliveries WHERE webhook_id=$1`, hook).Scan(&raw); err != nil || json.Unmarshal(raw, &payload) != nil {
		t.Fatalf("webhook %s %v", raw, err)
	}
	if payload.CallID != call.ID || payload.RunID != run.ID || payload.Tool != "find_order" || !strings.Contains(string(payload.Arguments), "7") || payload.ArgumentsOmitted {
		t.Errorf("payload %+v", payload)
	}
	if answer, err := a.TakeCallerToolAnswer(ctx, identity, call.ID); err != nil || answer != nil {
		t.Fatalf("answered already: %+v %v", answer, err)
	}
	if waiting, err := store.WaitingCallerCalls(ctx, account); err != nil || len(waiting) != 1 || waiting[0].Arguments != `{"id":7}` || waiting[0].State(time.Now()) != api.AgentRunToolCallPending {
		t.Fatalf("%+v %v", waiting, err)
	}
	if _, err := store.AnswerCallerCall(ctx, uuid.NewString(), run.ID, call.ID, "x", false); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("another account answered: %v", err)
	}
	if got, err := store.AnswerCallerCall(ctx, account, run.ID, call.ID, "shipped", false); err != nil || !got.Answered {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := store.AnswerCallerCall(ctx, account, run.ID, call.ID, "again", false); !errors.Is(err, agents.ErrCallerCallClosed) {
		t.Fatalf("answered twice: %v", err)
	}
	other := identity
	other.RunID = uuid.NewString()
	if answer, err := a.TakeCallerToolAnswer(ctx, other, call.ID); err != nil || answer != nil {
		t.Fatalf("another run took it: %+v %v", answer, err)
	}
	if answer, err := a.TakeCallerToolAnswer(ctx, identity, call.ID); err != nil || answer == nil || answer.Content != "shipped" {
		t.Fatalf("%+v %v", answer, err)
	}
	if _, err := store.AnswerCallerCall(ctx, account, run.ID, call.ID, "late", false); !errors.Is(err, agents.ErrCallerCallClosed) {
		t.Fatalf("answered after it was taken: %v", err)
	}
	var kept int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM agent_run_caller_answers) + (SELECT count(*) FROM agent_run_caller_calls WHERE arguments<>'')`).Scan(&kept); err != nil || kept != 0 {
		t.Fatalf("kept %d %v", kept, err)
	}

	stored := func(id string) string {
		t.Helper()
		var out string
		if err := pool.QueryRow(ctx, `SELECT payload::text || coalesce((SELECT string_agg(e.event_payload::text, '') FROM dead_letter_events e WHERE e.source_id=d.id), '')
			FROM app_webhook_deliveries d WHERE d.source_event_id=$1::uuid`, id).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := stored(call.ID); strings.Contains(got, `"id": 7`) || !strings.Contains(got, "arguments_omitted") {
		t.Fatalf("the webhook keeps the arguments of an answered call: %s", got)
	}

	// Credit that approvals may still earn moves no call's end; what they
	// earned does.
	if _, err := pool.Exec(ctx, `UPDATE agent_runs SET deadline_credit_max_sec=3600 WHERE id=$1::uuid`, run.ID); err != nil {
		t.Fatal(err)
	}
	unearned, err := a.RequestCallerTool(ctx, identity, req)
	if err != nil || time.Until(unearned.ExpiresAt) > 300*time.Second {
		t.Fatalf("a call waits past its run: %s %v", time.Until(unearned.ExpiresAt), err)
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_runs SET running_at=now()-interval '200 seconds' WHERE id=$1::uuid`, run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO agent_run_approvals (run_id, account_id, tool, arguments_sha256, created_at, expires_at, released_at)
		SELECT $1::uuid, $2::uuid, 't', repeat('0', 64), now()-make_interval(secs=>s), now()+interval '1 hour', now()-make_interval(secs=>s-60) FROM unnest(ARRAY[150, 120]) s`,
		run.ID, account); err != nil {
		t.Fatal(err)
	}
	earned, err := a.RequestCallerTool(ctx, identity, req)
	if left := time.Until(earned.ExpiresAt); err != nil || left < 150*time.Second || left > 190*time.Second {
		t.Fatalf("90 s of credit leave %s %v", left, err)
	}

	// outboundd is killed while calls wait: the sweep ends the expired one,
	// with its unread answer and every copy of its arguments.
	if _, err := store.AnswerCallerCall(ctx, account, run.ID, unearned.ID, "unread", false); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO dead_letter_events (source, source_id, event_payload) SELECT 'webhook_delivery', id, payload FROM app_webhook_deliveries WHERE source_event_id=$1::uuid`, unearned.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_run_caller_calls SET created_at=now()-interval '3 minutes', expires_at=now()-interval '2 minutes' WHERE id=$1::uuid`, unearned.ID); err != nil {
		t.Fatal(err)
	}
	open := func() (n int) {
		t.Helper()
		if _, err := store.ExpireLeases(ctx, 1); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_run_caller_calls WHERE closed_at IS NULL`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := open(); n != 1 {
		t.Fatalf("%d calls wait after the sweep, want the one in time", n)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_run_caller_answers`).Scan(&kept); err != nil || kept != 0 || strings.Contains(stored(unearned.ID), `"id": 7`) {
		t.Fatalf("kept %d answers and %s %v", kept, stored(unearned.ID), err)
	}
	if err := a.CloseCallerTool(ctx, identity, earned.ID); err != nil {
		t.Fatal(err)
	}

	// Large arguments stay out of the webhook, and the cap holds.
	large := req
	large.Arguments = json.RawMessage(`{"a":"` + strings.Repeat("x", api.AgentCallerToolWebhookArgumentsMaxBytes) + `"}`)
	var last CallerToolCall
	for i := range api.AgentCallerToolCallsPendingMax {
		if last, err = a.RequestCallerTool(ctx, identity, large); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	if err := pool.QueryRow(ctx, `SELECT payload FROM app_webhook_deliveries WHERE source_event_id=$1::uuid`, last.ID).Scan(&raw); err != nil || strings.Contains(string(raw), "xxx") || !strings.Contains(string(raw), "arguments_omitted") {
		t.Errorf("large webhook %.200s %v", raw, err)
	}
	if _, err := a.RequestCallerTool(ctx, identity, req); !errors.Is(err, ErrCallerToolRefused) {
		t.Fatalf("over the pending cap: %v", err)
	}
	if err := a.CloseCallerTool(ctx, identity, last.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AnswerCallerCall(ctx, account, run.ID, last.ID, "late", false); !errors.Is(err, agents.ErrCallerCallClosed) {
		t.Fatalf("a closed call took an answer: %v", err)
	}
	if _, err := a.RequestCallerTool(ctx, identity, req); err != nil {
		t.Fatalf("a closed call still counts: %v", err)
	}
	// The end of the run ends them all.
	if _, err := pool.Exec(ctx, `UPDATE agent_runs SET state='failed', finished_at=now() WHERE id=$1::uuid`, run.ID); err != nil {
		t.Fatal(err)
	}
	if n := open(); n != 0 {
		t.Fatalf("%d calls outlive their run", n)
	}
}
