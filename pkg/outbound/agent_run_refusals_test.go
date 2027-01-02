package outbound

// adr: 20261222121500 — a model call the gateway refuses is in the run's
// timeline with its reason, and a call a provider answered is not there twice.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// refusalLedger is the spend ledger with a timeline.
type refusalLedger struct {
	*agentRunLedgerStub
	tmu    sync.Mutex
	events []string
}

func (l *refusalLedger) AppendRunEvent(_ context.Context, _, _, eventType string, data []byte, content RunEventContent) error {
	l.tmu.Lock()
	defer l.tmu.Unlock()
	if eventType == api.AgentRunEventModelCallRefused {
		if content != (RunEventContent{}) {
			data = []byte("has content")
		}
		l.events = append(l.events, string(data))
	}
	return nil
}

func (l *refusalLedger) take() []string {
	l.tmu.Lock()
	defer l.tmu.Unlock()
	out := l.events
	l.events = nil
	return out
}

func TestRefusedModelCallsAreInTheTimeline(t *testing.T) {
	handler, _, authorizer, stub := agentRunHandler(t, true)
	ledger := &refusalLedger{agentRunLedgerStub: stub}
	handler.AgentRunSpend = ledger

	if resp := agentRunCallWith(handler, "", `{"model":"gpt-5"}`); resp.Code != http.StatusOK || len(ledger.take()) != 0 {
		t.Fatalf("an answered call: %d %s", resp.Code, resp.Body)
	}
	stub.spent = 200_000
	agentRunCallWith(handler, "", `{"model":"gpt-5"}`)
	if got, want := ledger.take(), []string{`{"provider":"openai","model":"gpt-5","reason":"agent_run_budget"}`}; !slices.Equal(got, want) {
		t.Errorf("over the run's cap: %v, want %v", got, want)
	}
	authorizer.grant.LoopStopped = true
	agentRunCallWith(handler, "", `{"model":"gpt-5"}`)
	if got := ledger.take(); len(got) != 1 || !strings.Contains(got[0], `"reason":"agent_run_loop"`) {
		t.Errorf("stopped for a loop: %v", got)
	}

	// A refusal without a rejection header is known by its code, and only
	// calls that ask a model for work are calls.
	authorizer.grant.LoopStopped = false
	stub.spent = 0
	handler.CredentialResolver = &changingCredential{}
	agentRunCallWith(handler, "", `{"model":"gpt-5"}`)
	if got, want := ledger.take(), []string{`{"provider":"openai","model":"gpt-5","reason":"outbound_provider_credential_unavailable"}`}; !slices.Equal(got, want) {
		t.Errorf("without a credential: %v, want %v", got, want)
	}
	run := AgentRunIdentity{AccountID: "account-1", RunID: "run-1", LeaseToken: "lease-1", AgentID: "agent-1", AgentVersion: 1}
	for _, target := range []string{"GET /v1/models", "POST /v1/files", "GET /v1/chat/completions"} {
		method, path, _ := strings.Cut(target, " /")
		r := httptest.NewRequest(method, Prefix+"granted/"+path, strings.NewReader(`{}`))
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, r.WithContext(withRelayPrincipal(t.Context(), relayPrincipal{agentRun: &run})))
		if got := ledger.take(); resp.Code < http.StatusBadRequest || len(got) != 0 {
			t.Errorf("%s: answered %d, noted %v", target, resp.Code, got)
		}
	}

	unpriced, _, _, stub := agentRunHandler(t, false)
	ledger = &refusalLedger{agentRunLedgerStub: stub}
	unpriced.AgentRunSpend = ledger
	agentRunCallWith(unpriced, "", `{"model":"no-such-model"}`)
	if got := ledger.take(); len(got) != 1 || !strings.Contains(got[0], `"reason":"agent_run_unpriced"`) {
		t.Errorf("unpriced: %v", got)
	}
}

func TestNoteRefusal(t *testing.T) {
	ledger := &refusalLedger{agentRunLedgerStub: &agentRunLedgerStub{}}
	h := &Handler{AgentRunSpend: ledger}
	run := AgentRunIdentity{AccountID: "a", RunID: "run-1"}
	refused := httptest.NewRecorder()
	refused.Header().Set(outboundRejectionHeader, "daily_cost_limit")

	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.Header.Set(api.AgentRunStepHeader, "4;1500")
	r = takeAgentRunStep(r)
	h.noteRefusal(r.Context(), &runModelCall{ResponseWriter: refused, run: run, provider: "openai", model: "m\x00\"" + strings.Repeat("x", 500)})
	got := ledger.take()
	var event refusedModelCallEvent
	if len(got) != 1 || json.Unmarshal([]byte(got[0]), &event) != nil || event.Step != 4 || event.StepMillis < 1500 ||
		event.Reason != "daily_cost_limit" || len(event.Model) > runEventModelMax || strings.ContainsAny(event.Model, "\x00\"") {
		t.Errorf("event %v", got)
	}

	// Headers of a provider's answer are not the gateway's.
	h.noteRefusal(t.Context(), &runModelCall{ResponseWriter: refused, run: run, answered: true})
	h.noteRefusal(t.Context(), &runModelCall{ResponseWriter: httptest.NewRecorder(), run: run})
	// Nor is a provider that fails a refusal.
	failed := &runModelCall{ResponseWriter: httptest.NewRecorder(), run: run}
	writeProblem(failed, http.StatusBadGateway, "outbound_upstream_unavailable", "down", "1")
	h.noteRefusal(t.Context(), failed)
	if got := ledger.take(); len(got) != 0 {
		t.Errorf("noted %v", got)
	}

	// A route's target that refuses is noted only when no other target answers.
	for _, fellBack := range []bool{true, false} {
		attempt, done := h.holdRunRefusal(r.WithContext(withRelayPrincipal(r.Context(), relayPrincipal{agentRun: &run})))
		h.noteRefusal(attempt.Context(), &runModelCall{ResponseWriter: refused, run: run, provider: "openai"})
		if got := ledger.take(); len(got) != 0 {
			t.Errorf("noted before the route ended: %v", got)
		}
		done(fellBack)
		if got := ledger.take(); (len(got) == 0) != fellBack {
			t.Errorf("fell back %v: noted %v", fellBack, got)
		}
	}
}
