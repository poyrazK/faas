// adr: 20270101160500 — a session reads only itself, and may act on itself
// only while its creator's permission holds.
package agents_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxAgentAccess(t *testing.T) {
	pool, s := privateFixture(t)
	ctx := t.Context()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE api_keys SET scopes=ARRAY['deploy:write'] WHERE id=$1`, privateKeyID)
	sb := admitSandbox(t, s, agents.SandboxAdmission{Briefing: true, SelfService: []string{"checkpoint", "ports"}, SelfServiceIssuerKeyID: privateKeyID})
	if !sb.Briefing || !slices.Equal(sb.SelfService, []string{"checkpoint", "ports"}) {
		t.Fatalf("session = %v, %v", sb.Briefing, sb.SelfService)
	}
	caller := agents.SandboxMCPCaller{AccountID: account, SandboxID: sb.ID, InstanceID: "vm"}
	live := func(name string, c agents.SandboxMCPCaller, want bool) {
		t.Helper()
		got, ok, err := s.LiveSandboxSelfService(ctx, c)
		if err != nil || ok != want || ok && !slices.Equal(got, []string{"checkpoint", "ports"}) {
			t.Errorf("%s: %v, %v, %v; want %v", name, got, ok, err, want)
		}
	}
	live("queued", caller, false)
	placePrivate(t, pool, sb.ID, "node", "vm")
	live("ready", caller, true)
	live("stale instance", agents.SandboxMCPCaller{AccountID: account, SandboxID: sb.ID, InstanceID: "old"}, false)
	live("other account", agents.SandboxMCPCaller{AccountID: other, SandboxID: sb.ID, InstanceID: "vm"}, false)
	for _, tc := range []struct{ name, change, undo string }{
		{"held owner", `UPDATE accounts SET abuse_hold_at=now()`, `UPDATE accounts SET abuse_hold_at=NULL`},
		{"revoked key", `UPDATE api_keys SET status='revoked'`, `UPDATE api_keys SET status='active'`},
		{"closing", `UPDATE sandbox_sessions SET close_requested_at=now()`, `UPDATE sandbox_sessions SET close_requested_at=NULL`},
	} {
		exec(tc.change)
		live(tc.name, caller, false)
		exec(tc.undo)
	}
	live("undone", caller, true)

	info, err := s.SandboxInfo(ctx, account, sb.ID, "node", "vm")
	if err != nil || !info.Briefing || !slices.Equal(info.SelfService, []string{"checkpoint", "ports"}) || info.RAMMB == 0 || info.ExpiresAt.IsZero() {
		t.Errorf("info = %+v, %v", info, err)
	}
	for name, where := range map[string][3]string{"other account": {other, "node", "vm"}, "other node": {account, "elsewhere", "vm"}, "stale instance": {account, "node", "old"}} {
		if _, err := s.SandboxInfo(ctx, where[0], sb.ID, where[1], where[2]); !errors.Is(err, agents.ErrNotFound) {
			t.Errorf("%s read the session: %v", name, err)
		}
	}
	if plain := admitSandbox(t, s, agents.SandboxAdmission{}); plain.Briefing || len(plain.SelfService) != 0 {
		t.Errorf("a plain session has %v, %v", plain.Briefing, plain.SelfService)
	}
}
