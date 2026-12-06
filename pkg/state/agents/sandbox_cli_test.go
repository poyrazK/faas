package agents_test

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxCLIAppBinding(t *testing.T) {
	pool := open(t)
	ctx := context.Background()
	s := agents.New(pool)
	const appID = "12345678-1111-1111-1111-111111111111"
	const personal = "12345678-2222-2222-2222-222222222222"
	if _, err := pool.Exec(ctx, `INSERT INTO orgs (id, personal_org, personal_owner_account_id)
		VALUES ($1, true, $2)`, personal, account); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO apps (id, account_id, slug, org_id) VALUES
		($1, $2, 'mine', $3), (gen_random_uuid(), $2, 'company', $4),
		(gen_random_uuid(), $5, 'foreign', NULL)`, appID, account, personal, testOrg, other); err != nil {
		t.Fatal(err)
	}
	for _, admission := range []agents.SandboxAdmission{{CLIApp: "foreign"}, {CLIApp: "company"}, {CLIApp: "mine", TenantID: tenant}} {
		if _, err := s.CreateSandbox(ctx, sandboxAdmission(admission)); !errors.Is(err, agents.ErrSandboxCLIApp) {
			t.Fatalf("unexpected CLI app admission result for %+v: %v", admission, err)
		}
	}
	sb := admitSandbox(t, s, agents.SandboxAdmission{CLIApp: "mine"})
	check := func(account, node, instance string, wantID string, wantErr error) {
		t.Helper()
		app, err := s.SandboxCLIBinding(ctx, account, sb.ID, node, instance)
		if !errors.Is(err, wantErr) || app.ID != wantID {
			t.Fatalf("binding = %+v, %v; want app %q and error %v", app, err, wantID, wantErr)
		}
	}
	check(account, "node", "instance", "", agents.ErrNotFound)
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='ready', node_id='node', instance_id='instance',
		lease_token='test', lease_expires_at=now()+interval '1 minute' WHERE id=$1`, sb.ID); err != nil {
		t.Fatal(err)
	}
	check(account, "node", "instance", appID, nil)
	check(account, "node", "stale-instance", "", agents.ErrNotFound)
	check(account, "other-node", "instance", "", agents.ErrNotFound)
	check(other, "node", "instance", "", agents.ErrNotFound)

	// The grant follows the app identity on rename, then loses it on transfer.
	if _, err := pool.Exec(ctx, `UPDATE apps SET slug='renamed' WHERE id=$1`, appID); err != nil {
		t.Fatal(err)
	}
	result, err := s.SandboxCLIBinding(ctx, account, sb.ID, "node", "instance")
	if err != nil || result.Slug != "renamed" || result.ID != appID {
		t.Fatalf("renamed app: %+v, %v", result, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE apps SET org_id=$2 WHERE id=$1`, appID, testOrg); err != nil {
		t.Fatal(err)
	}
	check(account, "node", "instance", "", nil)
	if _, err := s.CloseSandbox(ctx, account, sb.ID); err != nil {
		t.Fatal(err)
	}
	check(account, "node", "instance", "", agents.ErrNotFound)
}
