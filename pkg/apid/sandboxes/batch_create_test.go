package sandboxes_test

// adr: 20261027090013 item 16 — a batch create admits count sessions alike
// in one call, within SandboxBatchCreateMax, and all or nothing: a queued or
// persistent cap reached partway admits none.

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// CreateSandboxes admits n sessions as the Postgres store does: one at a
// time against the caps, and none when one is refused.
func (f *fakeStore) CreateSandboxes(ctx context.Context, a agentstore.SandboxAdmission, n int) ([]agentstore.Sandbox, error) {
	f.mu.Lock()
	sessions, ports := slices.Clone(f.sessions), maps.Clone(f.ports)
	f.mu.Unlock()
	out := make([]agentstore.Sandbox, 0, n)
	for i := range n {
		one := a
		one.Name = api.SandboxNumberedName(a.Name, i, n)
		sb, err := f.CreateSandbox(ctx, one)
		if err != nil {
			f.mu.Lock()
			f.sessions, f.ports = sessions, ports
			f.mu.Unlock()
			return nil, err
		}
		out = append(out, sb)
	}
	return out, nil
}

func TestBatchCreate(t *testing.T) {
	f := newFixture(t)
	var got api.CreateSandboxesResponse
	code := f.call(t, f.h.BatchCreate, pro(), http.MethodPost, "/v1/sandboxes:batch_create",
		`{"count":3,"preset":"codex","labels":{"eval":"run-7"}}`, "", &got)
	if code != http.StatusCreated || len(got.Sandboxes) != 3 {
		t.Fatalf("batch create = %d %+v", code, got)
	}
	ids := map[string]bool{}
	for _, sb := range got.Sandboxes {
		if sb.State != agentstore.SandboxQueued || sb.Preset != "codex" || sb.Labels["eval"] != "run-7" || sb.Token == "" || ids[sb.ID] {
			t.Fatalf("session %+v", sb)
		}
		ids[sb.ID] = true
	}
	if n := len(f.audits); n != 3 {
		t.Fatalf("audits = %v", f.audits)
	}
}

func TestBatchCreateIsAllOrNothing(t *testing.T) {
	f := newFixture(t)
	f.h.Persistent = true
	idx := api.PlanPro.PlanIndex()
	// Room for 2 more queued sessions; a batch of 3 admits none.
	f.store.queued = api.AgentRunQueuedPerAccount[idx] - 2
	var p api.Problem
	if code := f.call(t, f.h.BatchCreate, pro(), http.MethodPost, "/v1/sandboxes:batch_create", `{"count":3,"preset":"codex"}`, "", &p); code != http.StatusTooManyRequests ||
		p.Code != api.CodeAgentLimit {
		t.Fatalf("a batch over the queued cap = %d %+v", code, p)
	}
	if len(f.store.sessions) != 0 || len(f.audits) != 0 {
		t.Fatalf("a refused batch left %d sessions, audits %v", len(f.store.sessions), f.audits)
	}
	f.store.queued = 0
	// Room for 2 more persistent sessions; a batch of 3 admits none.
	held := api.SandboxPersistentMax[idx] - 2
	for range held {
		f.store.sessions = append(f.store.sessions, agentstore.Sandbox{AccountID: account, Kind: agentstore.SandboxPersistent,
			State: agentstore.SandboxReady})
	}
	body := `{"count":3,"preset":"codex","kind":"persistent"}`
	if code := f.call(t, f.h.BatchCreate, pro(), http.MethodPost, "/v1/sandboxes:batch_create", body, "", &p); code != http.StatusForbidden ||
		p.Code != api.CodeAgentLimit || len(f.store.sessions) != held {
		t.Fatalf("a batch over the persistent cap = %d %+v, %d sessions", code, p, len(f.store.sessions))
	}
}

func TestBatchCreateRefusals(t *testing.T) {
	f := newFixture(t)
	over := fmt.Sprintf(`{"count":%d,"preset":"codex"}`, api.SandboxBatchCreateMax[api.PlanPro.PlanIndex()]+1)
	for name, tc := range map[string]struct {
		body   string
		status int
		code   string
	}{
		"no count":                    {`{"preset":"codex"}`, http.StatusBadRequest, api.CodeValidation},
		"a negative count":            {`{"count":-1,"preset":"codex"}`, http.StatusBadRequest, api.CodeValidation},
		"over SandboxBatchCreateMax":  {over, http.StatusForbidden, api.CodeAgentLimit},
		"an unknown preset":           {`{"count":2,"preset":"nope"}`, http.StatusBadRequest, api.CodeValidation},
		"an unknown field":            {`{"count":2,"preset":"codex","bogus":1}`, http.StatusBadRequest, api.CodeValidation},
		"a field sessions take later": {`{"count":2,"preset":"codex","env":{"A":"b"}}`, http.StatusUnprocessableEntity, api.CodeSandboxUnsupported},
		// ADR-20261209094558 §1.4: N sessions from a checkpoint is a start.
		"a checkpoint": {`{"count":2,"checkpoint":"warm"}`, http.StatusBadRequest, api.CodeValidation},
	} {
		var p api.Problem
		if code := f.call(t, f.h.BatchCreate, pro(), http.MethodPost, "/v1/sandboxes:batch_create", tc.body, "", &p); code != tc.status || p.Code != tc.code {
			t.Errorf("%s = %d %+v", name, code, p)
		}
	}
	if len(f.store.sessions) != 0 {
		t.Fatalf("refusals left %d sessions", len(f.store.sessions))
	}
}
