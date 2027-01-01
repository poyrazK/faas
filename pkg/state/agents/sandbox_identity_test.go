package agents_test

import (
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

// adr: 20261223213000 — only the live session on its own node and instance
// resolves to an identity, and the switch, the account and closing all end it.
func TestSandboxIdentityBinding(t *testing.T) {
	pool := open(t)
	ctx := t.Context()
	s := agents.New(pool)
	set := func(on bool) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO runtime_config_entries (config_key, scope, scope_id, effective_value)
			VALUES ('sandbox_identity_enabled', 'global', '', to_jsonb($1::boolean))
			ON CONFLICT (config_key, scope, scope_id) DO UPDATE SET effective_value=excluded.effective_value`, on); err != nil {
			t.Fatal(err)
		}
		if got, err := s.SandboxIdentityEnabled(ctx); err != nil || got != on {
			t.Fatalf("switch = %v, %v; want %v", got, err, on)
		}
	}
	if on, err := s.SandboxIdentityEnabled(ctx); err != nil || on {
		t.Fatalf("unset switch = %v, %v", on, err)
	}
	set(true)
	sb := admitSandbox(t, s, agents.SandboxAdmission{Identity: "ci-runner"})
	plain := admitSandbox(t, s, agents.SandboxAdmission{})
	if sb.Identity != "ci-runner" || plain.Identity != "" {
		t.Fatalf("identities = %q, %q", sb.Identity, plain.Identity)
	}
	check := func(id, account, node, instance, want string) {
		t.Helper()
		got, err := s.SandboxIdentityBinding(ctx, account, id, node, instance)
		if got != want || (want == "") != errors.Is(err, agents.ErrNotFound) {
			t.Fatalf("binding(%s, %s, %s) = %q, %v; want %q", account, node, instance, got, err, want)
		}
	}
	check(sb.ID, account, "node", "instance", "")
	for id, instance := range map[string]string{sb.ID: "instance", plain.ID: "instance-2"} {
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
	check(sb.ID, account, "node", "instance", "ci-runner")
	check(plain.ID, account, "node", "instance-2", "")
	check(sb.ID, other, "node", "instance", "")
	check(sb.ID, account, "other-node", "instance", "")
	check(sb.ID, account, "node", "stale", "")
	set(false)
	check(sb.ID, account, "node", "instance", "")
	set(true)
	if _, err := pool.Exec(ctx, `UPDATE accounts SET abuse_hold_at=now() WHERE id=$1`, account); err != nil {
		t.Fatal(err)
	}
	check(sb.ID, account, "node", "instance", "")
	if _, err := pool.Exec(ctx, `UPDATE accounts SET abuse_hold_at=NULL WHERE id=$1`, account); err != nil {
		t.Fatal(err)
	}
	check(sb.ID, account, "node", "instance", "ci-runner")
	if _, err := s.CloseSandbox(ctx, account, sb.ID); err != nil {
		t.Fatal(err)
	}
	check(sb.ID, account, "node", "instance", "")
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET identity_name='ci:admin' WHERE id=$1`, plain.ID); err == nil {
		t.Fatal("the database took a name with a colon")
	}
}
