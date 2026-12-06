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
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='starting',
		lease_token='test', lease_expires_at=now()+interval '1 minute' WHERE id=$1`, sb.ID); err != nil {
		t.Fatal(err)
	}
	check(account, "node", "instance", "", agents.ErrNotFound)
	if err := s.MarkSandboxPlaced(ctx, sb.ID, "test", "node", "instance"); err != nil {
		t.Fatal(err)
	}
	check(account, "node", "instance", appID, nil)
	check(account, "node", "stale-instance", "", agents.ErrNotFound)
	check(account, "other-node", "instance", "", agents.ErrNotFound)
	if err := s.MarkSandboxReady(ctx, sb.ID, "test", "node", "instance"); err != nil {
		t.Fatal(err)
	}
	check(account, "node", "instance", appID, nil)
	check(account, "node", "stale-instance", "", agents.ErrNotFound)
	check(account, "other-node", "instance", "", agents.ErrNotFound)
	check(other, "node", "instance", "", agents.ErrNotFound)

	for _, tc := range []struct {
		status string
		held   bool
		appID  string
	}{
		{status: "active", held: true},
		{status: "suspended"},
		{status: "deleted_pending"},
		{status: "past_due", appID: appID},
		{status: "active", appID: appID},
	} {
		if _, err := pool.Exec(ctx, `UPDATE accounts SET status=$2,
			abuse_hold_at=CASE WHEN $3::boolean THEN now() END WHERE id=$1`, account, tc.status, tc.held); err != nil {
			t.Fatal(err)
		}
		check(account, "node", "instance", tc.appID, nil)
	}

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

func TestSandboxCLIKeyBoundGrant(t *testing.T) {
	pool := open(t)
	ctx := t.Context()
	s := agents.New(pool)
	const appID = "12345678-1111-1111-1111-111111111111"
	const personal = "12345678-2222-2222-2222-222222222222"
	const keyID = "12345678-3333-3333-3333-333333333333"
	if _, err := pool.Exec(ctx, `INSERT INTO orgs (id, personal_org, personal_owner_account_id) VALUES ($1, true, $2)`, personal, account); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO apps (id, account_id, slug, org_id) VALUES ($1, $2, 'mine', $3)`, appID, account, personal); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO api_keys (id, account_id, org_id, scopes) VALUES ($1, $2, $3, ARRAY['apps:read', 'deploy:write'])`, keyID, account, personal); err != nil {
		t.Fatal(err)
	}
	sb := admitSandbox(t, s, agents.SandboxAdmission{CLIApp: "mine", CLIAppIssuerKeyID: keyID})
	if !sb.CLIAppLinked {
		t.Fatal("the sandbox did not expose its link to the control plane")
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='ready', node_id='node', instance_id='instance',
		lease_token='test', lease_expires_at=now()+interval '1 minute' WHERE id=$1`, sb.ID); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		app, err := s.SandboxCLIBinding(ctx, account, sb.ID, "node", "instance")
		if err != nil || app.ID != want {
			t.Fatalf("binding = %+v, %v; want app %q", app, err, want)
		}
	}
	check(appID)
	for _, tc := range []struct{ update, want string }{
		{`UPDATE api_keys SET status='grace', expires_at=now()+interval '1 hour' WHERE id=$1`, appID},
		{`UPDATE api_keys SET expires_at=now()-interval '1 second' WHERE id=$1`, ""},
		{`UPDATE api_keys SET status='revoked', expires_at=NULL WHERE id=$1`, ""},
		{`DELETE FROM api_keys WHERE id=$1`, ""},
	} {
		if _, err := pool.Exec(ctx, tc.update, keyID); err != nil {
			t.Fatal(err)
		}
		check(tc.want)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_cli_apps SET issuer_key_id=NULL, issued_by_account_session=false WHERE sandbox_id=$1`, sb.ID); err != nil {
		t.Fatal(err)
	}
	check("")
}

func TestSandboxCLIPersistentPauseRetry(t *testing.T) {
	pool := open(t)
	ctx := context.Background()
	s := agents.New(pool)
	const appID = "12345678-1111-1111-1111-111111111111"
	if _, err := pool.Exec(ctx, `INSERT INTO apps (id, account_id, slug) VALUES ($1, $2, 'mine')`, appID, account); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{agents.SandboxEphemeral, agents.SandboxPersistent} {
		t.Run(kind, func(t *testing.T) {
			sb := admitSandbox(t, s, agents.SandboxAdmission{Kind: kind, CLIApp: "mine", PersistentMax: 2})
			if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='ready', node_id='node', instance_id='instance',
				lease_token='test', lease_expires_at=now()+interval '1 minute', expires_at=now()-interval '1 second',
				pause_requested_at=CASE WHEN kind='persistent' THEN now() END WHERE id=$1`, sb.ID); err != nil {
				t.Fatal(err)
			}
			app, err := s.SandboxCLIBinding(ctx, account, sb.ID, "node", "instance")
			if kind == agents.SandboxEphemeral {
				if !errors.Is(err, agents.ErrNotFound) {
					t.Fatalf("expired ephemeral binding = %+v, %v", app, err)
				}
				return
			}
			if err != nil || app.ID != appID {
				t.Fatalf("persistent binding while waiting to pause = %+v, %v", app, err)
			}
			if err := s.BeginSandboxPause(ctx, sb.ID, "test"); err != nil {
				t.Fatal(err)
			}
			if _, err := s.SandboxCLIBinding(ctx, account, sb.ID, "node", "instance"); !errors.Is(err, agents.ErrNotFound) {
				t.Fatalf("pausing sandbox retained CLI access: %v", err)
			}
			if err := s.CancelSandboxPause(ctx, sb.ID, "test", false); err != nil {
				t.Fatal(err)
			}
			app, err = s.SandboxCLIBinding(ctx, account, sb.ID, "node", "instance")
			if err != nil || app.ID != appID {
				t.Fatalf("binding after a refused pause = %+v, %v", app, err)
			}
			if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET lease_expires_at=now()-interval '1 second' WHERE id=$1`, sb.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := s.SandboxCLIBinding(ctx, account, sb.ID, "node", "instance"); !errors.Is(err, agents.ErrNotFound) {
				t.Fatalf("expired lease retained CLI access: %v", err)
			}
		})
	}
}
