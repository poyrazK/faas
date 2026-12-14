package agents_test

// adr: 20261214102716 §3, §8 — a session's create-time rules are revision 1
// and applied, reach the claim, change only while the browser runs, and a
// request_rules action that ends cleanly marks its revision applied.

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxRequestRules(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	rules := api.SandboxBrowserRequestRules{
		RequestRules:       []api.SandboxBrowserRequestRule{{ID: "ads", URL: "**/ads/**", Action: api.SandboxBrowserRequestRuleBlock}},
		BlockResourceTypes: []string{"image"},
	}
	sb := admitSandbox(t, s, agents.SandboxAdmission{Browser: true, NetworkMode: "web", RequestRules: rules})
	if got, err := s.Sandbox(ctx, account, sb.ID); err != nil || got.RequestRulesRevision != 1 || got.RequestRulesAppliedRevision != 1 ||
		len(got.RequestRules.RequestRules) != 1 || got.RequestRules.BlockResourceTypes[0] != "image" {
		t.Fatalf("created = %+v, %v", got, err)
	}
	if _, err := s.UpdateSandboxRequestRules(ctx, account, sb.ID, rules); !errors.Is(err, agents.ErrSandboxRequestRulesNotRunning) {
		t.Fatalf("an update before the browser runs = %v", err)
	}
	claim, found, err := s.ClaimSandbox(ctx, "agentd", "tok", ttl, maxLive(5))
	if err != nil || !found || claim.ID != sb.ID || len(claim.RequestRules) != 2 || claim.RequestRulesRevision != 1 {
		t.Fatalf("claim = %+v, %v, %v", claim.RequestRules, found, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET browser_request_rules_applied = 0 WHERE id = $1`, sb.ID); err != nil {
		t.Fatal(err)
	}
	// The browser started with the stored rules: ready marks them applied.
	if err := s.MarkSandboxReady(ctx, sb.ID, "tok", "node-1", "inst-1"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Sandbox(ctx, account, sb.ID); err != nil || got.RequestRulesAppliedRevision != 1 {
		t.Fatalf("after ready = %d, %v", got.RequestRulesAppliedRevision, err)
	}
	rev, err := s.UpdateSandboxRequestRules(ctx, account, sb.ID, api.SandboxBrowserRequestRules{})
	if err != nil || rev != 2 {
		t.Fatalf("clear = %d, %v", rev, err)
	}
	got, err := s.Sandbox(ctx, account, sb.ID)
	if err != nil || got.RequestRulesRevision != 2 || got.RequestRulesAppliedRevision != 1 || !got.RequestRules.Empty() {
		t.Fatalf("after clear = %+v, %v", got, err)
	}
	args := agents.SandboxActionArgs{RequestRules: &api.SandboxBrowserRequestRulesAction{Revision: 2}}
	action, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, api.SandboxBrowserActionRequestRules, args, "rules-2", 100)
	if err != nil {
		t.Fatal(err)
	}
	next, err := s.NextSandboxActions(ctx, []string{sb.ID})
	if err != nil || len(next) != 1 || next[0].Args.RequestRules == nil || next[0].Args.RequestRules.Revision != 2 {
		t.Fatalf("next = %+v, %v", next, err)
	}
	if ok, err := s.StartSandboxAction(ctx, next[0].ID, "tok"); err != nil || !ok {
		t.Fatalf("start = %v, %v", ok, err)
	}
	code := 0
	if err := s.FinishSandboxAction(ctx, next[0].ID, "tok", &code, []byte(`{"revision":2}`), agents.SandboxActionKept{}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Sandbox(ctx, account, sb.ID); err != nil || got.RequestRulesAppliedRevision != 2 {
		t.Fatalf("after the action = %+v, %v (action %+v)", got.RequestRulesAppliedRevision, err, action)
	}
}
