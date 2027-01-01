package sandboxes_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const repairLabel = "gregale-internal-repair-patch"

// The repair label hides a session from its account. A fork that set it
// was a running session nobody could list or close.
func TestForkRefusesTheReservedLabel(t *testing.T) {
	f := newFixture(t)
	f.h.Persistent = true
	src, _ := f.create(t, pro(), `{"preset":"codex","kind":"persistent"}`)
	for i := range f.store.sessions {
		f.store.sessions[i].State = agentstore.SandboxReady
	}
	before := len(f.store.sessions)
	for _, body := range []string{
		`{"labels":{"` + repairLabel + `":"true"}}`,
		`{"labels":{"team":"a","` + repairLabel + `":"false"}}`,
	} {
		var p api.Problem
		if code := f.call(t, f.h.Fork, pro(), http.MethodPost, "", body, src.ID, &p); code != http.StatusBadRequest || p.Code != api.CodeValidation {
			t.Errorf("fork %s = %d %+v, want a validation error", body, code, p)
		}
	}
	if len(f.store.sessions) != before {
		t.Fatalf("a refused fork created %d sessions", len(f.store.sessions)-before)
	}
}

// A tool version is a checkpoint of its source session's disk: the hidden
// repair session is not a source.
func TestPublishToolRefusesARepairSession(t *testing.T) {
	f, ts := toolFixture(t, &guest{})
	for i := range f.store.sessions {
		if f.store.sessions[i].ID == toolSource {
			f.store.sessions[i].Labels = map[string]string{repairLabel: "true"}
		}
	}
	var p api.Problem
	if code := f.call(t, f.h.PublishTool, pro(), http.MethodPost, "/v1/sandbox-tools", publishBody, "", &p); code != http.StatusNotFound {
		t.Fatalf("publish from a repair session = %d %+v, want 404", code, p)
	}
	if ts.published != nil {
		t.Fatalf("a refused publish recorded %+v", *ts.published)
	}
}

// A call runs a session on the payer's meter, so it stops where a new
// session does: at the account's spend cap and at the calling key's budget.
func TestToolCallStopsAtTheSpendCapAndTheKeyBudget(t *testing.T) {
	f, ts := readyTool(t, &guest{stdout: `{"score":1}`})
	const body = `{"input":{"ticker":"ACME"}}`

	f.h.SpendCapReached = func(context.Context, state.Account) *api.Problem { return api.ErrSandboxSpendCapReached(500, 500) }
	var p api.Problem
	if code := callTool(t, f, body, "", &p); code != http.StatusPaymentRequired || p.Code != api.CodeAdmissionRefused {
		t.Fatalf("a call at the spend cap = %d %+v, want 402 %s", code, p, api.CodeAdmissionRefused)
	}
	f.h.SpendCapReached = nil

	f.h.BudgetExhausted = func(context.Context, state.Account) *api.Problem { return api.ErrSandboxSpendCapReached(1, 1) }
	p = api.Problem{}
	if code := callTool(t, f, body, "", &p); code != http.StatusPaymentRequired {
		t.Fatalf("a call from a key at its budget = %d %+v, want it refused", code, p)
	}
	f.h.BudgetExhausted = nil
	if len(ts.calls) != 0 {
		t.Fatalf("refused calls recorded %d", len(ts.calls))
	}

	var c api.SandboxToolCall
	if code := callTool(t, f, body, "", &c); code >= 300 || len(ts.calls) != 1 {
		t.Fatalf("a call with room = %d, %d recorded", code, len(ts.calls))
	}
}
