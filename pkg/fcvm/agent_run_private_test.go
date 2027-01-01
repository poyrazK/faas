package fcvm

// adr: 20261230130000 §2 — the node names the run whose VM opened a private
// stream, from its own records, and refuses every other stream.

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxprivate"
)

func TestPrivateCallerOfAnAgentRun(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(m *Manager, inst *Instance, lease *Lease)
		ok     bool
	}{
		"run":           {func(*Manager, *Instance, *Lease) {}, true},
		"not a run":     {func(_ *Manager, i *Instance, _ *Lease) { i.AgentRunOnly = false }, false},
		"no principal":  {func(_ *Manager, i *Instance, _ *Lease) { i.AgentRunRelay = nil }, false},
		"no account":    {func(_ *Manager, i *Instance, _ *Lease) { i.AccountID = "" }, false},
		"another slot":  {func(_ *Manager, _ *Instance, l *Lease) { l.Slot++ }, false},
		"an earlier VM": {func(m *Manager, _ *Instance, l *Lease) { m.processGenerations[l.Instance]++ }, false},
		"no attempt":    {func(_ *Manager, _ *Instance, l *Lease) { l.processGeneration = 0 }, false},
		"gone":          {func(m *Manager, _ *Instance, l *Lease) { delete(m.live, l.Instance) }, false},
	} {
		m := &Manager{live: make(map[string]*Instance)}
		lease := m.beginProcessAttempt(Lease{Instance: "agent-1", Slot: 1})
		inst := &Instance{Lease: lease, AgentRunOnly: true, AccountID: "acct", AgentRunRelay: &AgentRunRelay{RunID: "run-1"}}
		m.live["agent-1"] = inst
		tc.change(m, inst, &lease)
		header, ok := m.privateCaller(lease)
		if ok != tc.ok || ok && header != (sandboxprivate.Header{AgentRunID: "run-1", AccountID: "acct"}) {
			t.Errorf("%s: %+v %v", name, header, ok)
		}
	}
}

func TestPrivateCallerLimitsARunsConnections(t *testing.T) {
	m := &Manager{live: make(map[string]*Instance)}
	lease := m.beginProcessAttempt(Lease{Instance: "agent-1", Slot: 1})
	m.live["agent-1"] = &Instance{Lease: lease, AgentRunOnly: true, AccountID: "acct", AgentRunRelay: &AgentRunRelay{RunID: "run-1"}}
	allowed := 0
	for range api.SandboxPrivateDialBurst * 2 {
		if _, ok := m.privateCaller(lease); ok {
			allowed++
		}
	}
	if allowed < api.SandboxPrivateDialBurst || allowed == api.SandboxPrivateDialBurst*2 {
		t.Errorf("%d of %d connections were let through", allowed, api.SandboxPrivateDialBurst*2)
	}
}
