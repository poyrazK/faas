package agents_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

// adr: 20261226130000 — only the live browser session that opted in, on its
// own node and instance, has its requests signed; a hold or a close ends it.
func TestSandboxSigningAllowed(t *testing.T) {
	pool := open(t)
	ctx := t.Context()
	s := agents.New(pool)
	signed := admitSandbox(t, s, agents.SandboxAdmission{Browser: true, SignedRequests: true})
	plain := admitSandbox(t, s, agents.SandboxAdmission{Browser: true})
	if !signed.SignedRequests || plain.SignedRequests {
		t.Fatalf("stored = %v, %v", signed.SignedRequests, plain.SignedRequests)
	}
	check := func(id, account, node, instance string, want bool) {
		t.Helper()
		if got, err := s.SandboxSigningAllowed(ctx, account, id, node, instance); err != nil || got != want {
			t.Fatalf("allowed(%s, %s, %s) = %v, %v; want %v", account, node, instance, got, err, want)
		}
	}
	check(signed.ID, account, "node", "instance", false)
	for id, instance := range map[string]string{signed.ID: "instance", plain.ID: "instance-2"} {
		if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='starting',
			lease_token='test', lease_expires_at=now()+interval '1 minute' WHERE id=$1`, id); err != nil {
			t.Fatal(err)
		}
		if err := s.MarkSandboxPlaced(ctx, id, "test", "node", instance); err != nil {
			t.Fatal(err)
		}
		if err := s.MarkSandboxReady(ctx, id, "test", "node", instance); err != nil {
			t.Fatal(err)
		}
	}
	check(signed.ID, account, "node", "instance", true)
	check(plain.ID, account, "node", "instance-2", false)
	check(signed.ID, other, "node", "instance", false)
	check(signed.ID, account, "other-node", "instance", false)
	check(signed.ID, account, "node", "stale", false)
	if _, err := pool.Exec(ctx, `UPDATE accounts SET abuse_hold_at=now() WHERE id=$1`, account); err != nil {
		t.Fatal(err)
	}
	check(signed.ID, account, "node", "instance", false)
	if _, err := pool.Exec(ctx, `UPDATE accounts SET abuse_hold_at=NULL WHERE id=$1`, account); err != nil {
		t.Fatal(err)
	}
	check(signed.ID, account, "node", "instance", true)
	if _, err := s.CloseSandbox(ctx, account, signed.ID); err != nil {
		t.Fatal(err)
	}
	check(signed.ID, account, "node", "instance", false)
}
