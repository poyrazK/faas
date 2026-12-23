// adr: 20261207200000 §1, §3 — a gregale_sandbox session is admitted like
// POST /v1/sandboxes through the real admission, with the exec idle close
// (within the ephemeral idle bound) and the plan's lifetime, once per call,
// exposing no port; it boots one of a preset, template or image, and never
// the desktop.
package sandboxes_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (f *fakeStore) CreateExecSession(ctx context.Context, a agentstore.SandboxAdmission, call agentstore.SandboxTaskCall) (agentstore.Sandbox, bool, error) {
	return f.CreateSandboxTask(ctx, a, call)
}

func (f *fakeStore) ExecSessionForCall(_ context.Context, _ string, call agentstore.SandboxTaskCall) (agentstore.Sandbox, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id, ok := f.taskCalls[call]; ok {
		for _, sb := range f.sessions {
			if sb.ID == id {
				return sb, true, nil
			}
		}
	}
	return agentstore.Sandbox{}, false, nil
}

func TestAdmitExecSession(t *testing.T) {
	f := newFixture(t)
	call := agentstore.SandboxTaskCall{EndpointID: "ep-1", ThreadID: "t-1", ToolCallID: "call_1", IssuedAt: f.now}
	ctx := context.Background()
	for name, tc := range map[string]struct {
		acct state.Account
		open agentstore.ExecOpen
	}{
		"a plan without it": {state.Account{ID: account, Plan: api.PlanFree}, agentstore.ExecOpen{}},
		"two sources":       {pro(), agentstore.ExecOpen{Preset: "ubuntu", Image: "alpine:3"}},
		"the desktop":       {pro(), agentstore.ExecOpen{Preset: api.SandboxPresetDesktop}},
	} {
		if _, _, p := f.h.AdmitExecSession(ctx, tc.acct, tc.open, call); p == nil || p.Status >= 500 {
			t.Errorf("%s: admitted, or %+v", name, p)
		}
	}
	if len(f.store.sessions) != 0 {
		t.Fatalf("a refused open created %d sessions", len(f.store.sessions))
	}
	// Free holds plain sessions (ADR-20261222150000) but not the exec tool:
	// it refuses on the tool's own zero, the idle close.
	if _, _, p := f.h.AdmitExecSession(ctx, state.Account{ID: account, Plan: api.PlanFree}, agentstore.ExecOpen{}, call); p == nil ||
		!strings.Contains(p.Detail, "SandboxExecIdleCloseSec") {
		t.Fatalf("free refusal = %+v", p)
	}
	sb, existing, p := f.h.AdmitExecSession(ctx, pro(), agentstore.ExecOpen{}, call)
	a := f.store.admitted
	idx := api.PlanPro.PlanIndex()
	if p != nil || existing || a.Browser || a.DesktopResolution != "" || len(a.Ports) != 0 || a.Task != nil ||
		a.IdleTimeoutSec != api.SandboxExecIdleCloseSec[idx] {
		t.Fatalf("admitted %+v, %v, %+v", a, existing, p)
	}
	if want := f.now.Add(time.Duration(api.SandboxMaxLifetimeSec[idx]) * time.Second); !a.ExpiresAt.Equal(want) {
		t.Fatalf("expires at %v, want %v", a.ExpiresAt, want)
	}
	again, existing, p := f.h.AdmitExecSession(ctx, pro(), agentstore.ExecOpen{}, call)
	if p != nil || !existing || again.ID != sb.ID || len(f.store.sessions) != 1 {
		t.Fatalf("a retried open: %+v, %v, %+v, %d sessions", again, existing, p, len(f.store.sessions))
	}
	for plan, idle := range api.SandboxExecIdleCloseSec {
		if idle > api.SandboxIdleExpirySec {
			t.Errorf("plan %d: exec idle close %d is over the ephemeral bound %d", plan, idle, api.SandboxIdleExpirySec)
		}
	}
}
