package outbound

// adr: 20261222121500 — the gateway records a run's calls as metadata, in
// order, and a timeline that cannot be written changes no answer.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

type timelineStore struct {
	fakeApprovalStore
	tmu    sync.Mutex
	events []string
	raw    []string
	// content is each event's recorded content, by type.
	content map[string]RunEventContent
	fail    error
}

func (s *timelineStore) AppendRunEvent(_ context.Context, _, _, eventType string, data []byte, content RunEventContent) error {
	s.tmu.Lock()
	defer s.tmu.Unlock()
	if s.content == nil {
		s.content = map[string]RunEventContent{}
	}
	s.content[eventType] = content
	var e runEvent
	if err := json.Unmarshal(data, &e); err != nil {
		return err
	}
	s.events = append(s.events, strings.TrimRight(eventType+":"+e.Status+e.Reason+e.Outcome, ":"))
	s.raw = append(s.raw, string(data))
	return s.fail
}

func TestCapabilityGatewayTimeline(t *testing.T) {
	for _, tc := range []struct {
		name   string
		policy *api.AgentCapabilityPolicy
		decide string
		tool   fakeTool
		fail   error
		want   []string
	}{
		{"allowed", allow("web_fetch"), "", fakeTool{}, nil, []string{"tool_started", "tainted", "tool_finished:ok"}},
		{"failed", allow("web_fetch"), "", fakeTool{err: errors.New("down")}, nil, []string{"tool_started", "tool_finished:failed"}},
		{"denied by policy", allow("other"), "", fakeTool{}, nil, []string{"tool_refused:denied"}},
		{"approved", approve("web_fetch"), api.AgentRunApprovalDecisionApprove, fakeTool{}, nil,
			[]string{"approval_requested:policy", "approval_closed:approved", "tool_started", "tainted", "tool_finished:ok"}},
		{"denied by the seller", approve("web_fetch"), api.AgentRunApprovalDecisionDeny, fakeTool{}, nil,
			[]string{"approval_requested:policy", "approval_closed:denied"}},
		{"timeline down", allow("web_fetch"), "", fakeTool{}, errors.New("no database"),
			[]string{"tool_started", "tainted", "tool_finished:ok"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &timelineStore{fail: tc.fail, fakeApprovalStore: fakeApprovalStore{expires: time.Now().Add(time.Hour),
				decide:              func(int) string { return tc.decide },
				fakeCapabilityStore: fakeCapabilityStore{running: true, caps: AgentRunCapabilities{Policy: tc.policy, Plan: api.PlanPro}}}}
			tool := tc.tool
			tool.name, tool.enabled = "web_fetch", true
			text, isErr := callText(t, connect(t, serveCapabilities(t, store, &tool)), "web_fetch")
			if wantOK := slices.Contains(tc.want, "tool_finished:ok"); isErr == wantOK {
				t.Errorf("call answered %q, error=%v", text, isErr)
			}
			store.tmu.Lock()
			defer store.tmu.Unlock()
			if !slices.Equal(store.events, tc.want) {
				t.Fatalf("events %v, want %v", store.events, tc.want)
			}
			for _, raw := range store.raw {
				if strings.Contains(raw, "ran for") {
					t.Errorf("event holds the tool's result: %s", raw)
				}
			}
			for kind, content := range store.content {
				if content != (RunEventContent{}) {
					t.Errorf("%s has content the version did not ask for: %+v", kind, content)
				}
			}
		})
	}
}

// An approval whose decision cannot be read stops waiting, so its timeline
// must not show it as open.
func TestCapabilityGatewayTimelineClosesUnreadableApproval(t *testing.T) {
	store := &timelineStore{fakeApprovalStore: fakeApprovalStore{expires: time.Now().Add(time.Hour), readErr: errors.New("no database"),
		decide:              func(int) string { return "" },
		fakeCapabilityStore: fakeCapabilityStore{running: true, caps: AgentRunCapabilities{Policy: approve("web_fetch"), Plan: api.PlanPro}}}}
	cs := connect(t, serveCapabilities(t, store, &fakeTool{name: "web_fetch", enabled: true}))
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "web_fetch", Arguments: map[string]any{}})
	if err == nil && !res.IsError {
		t.Fatal("the call ran without a decision")
	}
	store.tmu.Lock()
	defer store.tmu.Unlock()
	if want := []string{"approval_requested:policy", "approval_closed:abandoned"}; !slices.Equal(store.events, want) {
		t.Fatalf("events %v, want %v", store.events, want)
	}
}

func TestPostgresAppendRunEvent(t *testing.T) {
	pool := agentRunsPool(t)
	ctx := context.Background()
	account := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO accounts (id) VALUES ($1)`, account); err != nil {
		t.Fatal(err)
	}
	store := agents.New(pool)
	if _, _, err := store.CreateAgent(ctx, account, "triage", "", agents.VersionSpec{Harness: agents.Harness{Preset: "codex"},
		PromptTemplate: "go", TimeoutSec: 300}, 10); err != nil {
		t.Fatal(err)
	}
	run, _, err := store.AdmitRun(ctx, agents.Admission{AccountID: account, Agent: "triage", Trigger: "api",
		Limits: agents.AdmitLimits{RunsPerDay: 10, QueuedMax: 10, TimeoutMaxSec: 3600, RAMMBMax: 4096}})
	if err != nil {
		t.Fatal(err)
	}
	a, err := NewPostgresAgentRuns(pool)
	if err != nil {
		t.Fatal(err)
	}
	// Every type the gateway writes passes the table's CHECK.
	h := &Handler{AgentRunSpend: a}
	identity := AgentRunIdentity{AccountID: account, RunID: run.ID}
	labelled := &http.Request{Header: http.Header{api.AgentRunStepHeader: {"4;1500"}}}
	h.noteModelCall(withRelayPrincipal(takeAgentRunStep(labelled.WithContext(ctx)).Context(), relayPrincipal{agentRun: &identity}), Integration{AIProvider: "openai"},
		time.Now(), settledAIUsage{usage: AIUsage{Model: "gpt\x00-5" + strings.Repeat("x", 500), InputTokens: 7, OutputTokens: 3}, outcome: AIUsageOutcomeKnown}, 12, false)
	types := []string{api.AgentRunEventToolStarted, api.AgentRunEventToolFinished, api.AgentRunEventToolRefused,
		api.AgentRunEventApprovalRequested, api.AgentRunEventApprovalClosed, api.AgentRunEventTainted, api.AgentRunEventModelCallRefused}
	for _, eventType := range types {
		if err := a.AppendRunEvent(ctx, account, run.ID, eventType, []byte(`{}`), RunEventContent{}); err != nil {
			t.Errorf("%s: %v", eventType, err)
		}
	}
	page, err := store.RunEvents(ctx, account, run.ID, 0, 100)
	if err != nil || len(page.Items) != 2+len(types) {
		t.Fatalf("%d events, %v", len(page.Items), err)
	}
	var call modelCallEvent
	if err := json.Unmarshal(page.Items[1].Data, &call); err != nil || page.Items[1].Type != api.AgentRunEventModelCall ||
		call.CostMillicents != 12 || call.Step != 4 || call.StepMillis < 1500 || call.StepMillis > 60_000 || call.InputTokens != 7 || !strings.HasPrefix(call.Model, "gpt-5") || len(call.Model) > runEventModelMax {
		t.Fatalf("model call %s %v", page.Items[1].Data, err)
	}
}

// The step comes from the guest: only a positive number is kept, with its
// time if that is valid, and the header never travels on.
func TestTakeAgentRunStep(t *testing.T) {
	for value, want := range map[string]struct {
		step  int32
		timed bool
	}{"": {}, "7;0": {7, true}, "8;99999999": {8, true}, "7": {7, false}, "0;1": {}, "-3;1": {}, "3;-1": {3, false}, "99999999999;1": {}, "2; x": {2, false}} {
		r := (&http.Request{Header: http.Header{}}).WithContext(context.Background())
		if value != "" {
			r.Header.Set(api.AgentRunStepHeader, value)
		}
		r = takeAgentRunStep(r)
		if got, ms := agentRunStepOf(r.Context()); got != want.step || (ms > 0) != want.timed || ms > 2*agentRunStepHeldMax.Milliseconds() || r.Header.Get(api.AgentRunStepHeader) != "" {
			t.Errorf("%q: step %d %d ms, header %v", value, got, ms, r.Header)
		}
	}
}
