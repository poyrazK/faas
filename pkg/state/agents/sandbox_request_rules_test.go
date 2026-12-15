package agents_test

// adr: 20261214102716 §3, §8 — a session's create-time rules are revision 1
// and applied, reach the claim, change only while the browser runs and
// together with the action that carries them, and a request_rules action
// that ends cleanly marks its revision applied. A session restored from a
// capture applies nothing until its resync action has run.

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
	if _, err := s.UpdateSandboxRequestRules(ctx, account, sb.ID, rules, "early", 100); !errors.Is(err, agents.ErrSandboxRequestRulesNotRunning) {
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
	// A session whose read budget is used up keeps its rules.
	var full *agents.SandboxActionsFullError
	if _, err := s.UpdateSandboxRequestRules(ctx, account, sb.ID, api.SandboxBrowserRequestRules{}, "full", 0); !errors.As(err, &full) ||
		!full.CaptureReads {
		t.Fatalf("a full session = %v", err)
	}
	if got, err := s.Sandbox(ctx, account, sb.ID); err != nil || got.RequestRulesRevision != 1 || got.RequestRules.Empty() {
		t.Fatalf("after a refused change = %+v, %v", got, err)
	}
	action, err := s.UpdateSandboxRequestRules(ctx, account, sb.ID, api.SandboxBrowserRequestRules{}, "rules-2", 100)
	if err != nil || action.Args.RequestRules == nil || action.Args.RequestRules.Revision != 2 {
		t.Fatalf("clear = %+v, %v", action, err)
	}
	got, err := s.Sandbox(ctx, account, sb.ID)
	if err != nil || got.RequestRulesRevision != 2 || got.RequestRulesAppliedRevision != 1 || !got.RequestRules.Empty() {
		t.Fatalf("after clear = %+v, %v", got, err)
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

func TestRestoredSandboxResyncsItsRequestRules(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	rules := api.SandboxBrowserRequestRules{BlockResourceTypes: []string{"image"}}
	sb := admitSandbox(t, s, agents.SandboxAdmission{Browser: true, NetworkMode: "web", RequestRules: rules})
	if _, found, err := s.ClaimSandbox(ctx, "agentd", "tok", ttl, maxLive(5)); err != nil || !found {
		t.Fatalf("claim = %v, %v", found, err)
	}
	// As a fork or a session from a checkpoint: its browser comes from a
	// capture, holding the rules of the capture's time.
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET fork_capture_id = gen_random_uuid(), browser_request_rules_revision = 3,
		browser_request_rules_applied = 3 WHERE id = $1`, sb.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkSandboxReady(ctx, sb.ID, "tok", "node-1", "inst-1"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Sandbox(ctx, account, sb.ID); err != nil || got.RequestRulesAppliedRevision != 0 || got.RequestRulesRevision != 3 {
		t.Fatalf("after ready = applied %d of %d, %v", got.RequestRulesAppliedRevision, got.RequestRulesRevision, err)
	}
	next, err := s.NextSandboxActions(ctx, []string{sb.ID})
	if err != nil || len(next) != 1 || next[0].Kind != api.SandboxBrowserActionRequestRules {
		t.Fatalf("next = %+v, %v", next, err)
	}
	rr := next[0].Args.RequestRules
	if rr == nil || !rr.Resync || rr.Revision != 3 || len(rr.Rules) != 1 || rr.Rules[0].ID != api.SandboxBrowserRequestRulePresetID {
		t.Fatalf("resync = %+v", rr)
	}
	if ok, err := s.StartSandboxAction(ctx, next[0].ID, "tok"); err != nil || !ok {
		t.Fatalf("start = %v, %v", ok, err)
	}
	code := 0
	if err := s.FinishSandboxAction(ctx, next[0].ID, "tok", &code, []byte(`{"revision":3}`), agents.SandboxActionKept{}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Sandbox(ctx, account, sb.ID); err != nil || got.RequestRulesAppliedRevision != 3 {
		t.Fatalf("after the resync = %d, %v", got.RequestRulesAppliedRevision, err)
	}
}
