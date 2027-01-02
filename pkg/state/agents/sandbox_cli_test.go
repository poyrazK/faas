package agents_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func setSandboxCLIAppGrants(t *testing.T, pool *pgxpool.Pool, enabled bool) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `INSERT INTO runtime_config_entries (config_key, scope, scope_id, effective_value)
		VALUES ('sandbox_cli_app_grants_enabled', 'global', '', to_jsonb($1::boolean))
		ON CONFLICT (config_key, scope, scope_id) DO UPDATE SET effective_value=excluded.effective_value`, enabled); err != nil {
		t.Fatal(err)
	}
}

func TestSandboxCLIAppBinding(t *testing.T) {
	pool := open(t)
	setSandboxCLIAppGrants(t, pool, true)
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
	setSandboxCLIAppGrants(t, pool, true)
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
	if !sb.RequiresAppRead {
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
	setSandboxCLIAppGrants(t, pool, true)
	ctx := context.Background()
	s := agents.New(pool)
	const appID = "12345678-1111-1111-1111-111111111111"
	if _, err := pool.Exec(ctx, `INSERT INTO apps (id, account_id, slug) VALUES ($1, $2, 'mine')`, appID, account); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{agents.SandboxEphemeral, agents.SandboxPersistent} {
		t.Run(kind, func(t *testing.T) {
			sb, err := s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{Kind: kind, CLIApp: "mine", PersistentMax: 2}))
			if err != nil {
				t.Fatal(err)
			}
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
			if err := s.BeginSandboxPause(ctx, sb.ID, "test", false); err != nil {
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

func TestSandboxCLIProtectionSurvivesPurgeAndCopies(t *testing.T) {
	pool := open(t)
	ctx := t.Context()
	s := agents.New(pool)
	const appID = "12345678-1111-1111-1111-111111111111"
	if _, err := pool.Exec(ctx, `INSERT INTO apps (id, account_id, slug) VALUES ($1, $2, 'mine')`, appID, account); err != nil {
		t.Fatal(err)
	}
	admission := sandboxAdmission(agents.SandboxAdmission{CLIApp: "mine"})
	if _, err := s.CreateSandbox(ctx, admission); !errors.Is(err, agents.ErrSandboxCLIAppGrantsDisabled) {
		t.Fatalf("create before activation = %v", err)
	}
	setSandboxCLIAppGrants(t, pool, true)
	sb := admitSandbox(t, s, admission)
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='ready', node_id='node', instance_id='instance',
		lease_token='test', lease_expires_at=now()+interval '1 minute' WHERE id=$1`, sb.ID); err != nil {
		t.Fatal(err)
	}
	setSandboxCLIAppGrants(t, pool, false)
	if app, err := s.SandboxCLIBinding(ctx, account, sb.ID, "node", "instance"); err != nil || app.ID != "" {
		t.Fatalf("binding while disabled = %+v, %v", app, err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM apps WHERE id=$1`, appID); err != nil {
		t.Fatal(err)
	}
	parent, err := s.Sandbox(ctx, account, sb.ID)
	if err != nil || !parent.RequiresAppRead {
		t.Fatalf("sandbox after app purge = %+v, %v", parent, err)
	}
	forks, err := s.ForkSandbox(ctx, agents.SandboxForkAdmission{AccountID: account, SourceID: sb.ID, Count: 1,
		Kind: sb.Kind, QueuedMax: 10, ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil || len(forks) != 1 || !forks[0].RequiresAppRead {
		t.Fatalf("fork protection = %+v, %v", forks, err)
	}
	snapshot, err := reserve(t, s, sb.ID, 1024, 2048, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteSandboxSnapshot(ctx, snapshot.ID, 1, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	restore := sandboxAdmission(agents.SandboxAdmission{WorkspaceSnapshotID: snapshot.ID})
	if _, err := s.CreateSandbox(ctx, restore); !errors.Is(err, agents.ErrSandboxAppReadRequired) {
		t.Fatalf("restore without app read scope = %v", err)
	}
	restore.AppReadAllowed = true
	child := admitSandbox(t, s, restore)
	if !child.RequiresAppRead {
		t.Fatalf("restored sandbox lost protection: %+v", child)
	}
}

func TestSandboxCLIBackfillsPriorCopies(t *testing.T) {
	pool := open(t)
	ctx := t.Context()
	s := agents.New(pool)
	parent := admitSandbox(t, s, agents.SandboxAdmission{})
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='ready' WHERE id=$1`, parent.ID); err != nil {
		t.Fatal(err)
	}
	forks, err := s.ForkSandbox(ctx, agents.SandboxForkAdmission{AccountID: account, SourceID: parent.ID, Count: 1,
		Kind: parent.Kind, QueuedMax: 10, ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil || len(forks) != 1 {
		t.Fatalf("fork setup = %+v, %v", forks, err)
	}
	snapshot, err := reserve(t, s, forks[0].ID, 1024, 2048, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteSandboxSnapshot(ctx, snapshot.ID, 1, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	restored := admitSandbox(t, s, agents.SandboxAdmission{WorkspaceSnapshotID: snapshot.ID})
	if _, err := pool.Exec(ctx, `WITH app AS (INSERT INTO apps (account_id, slug) VALUES ($2, 'prior') RETURNING id)
		INSERT INTO sandbox_cli_apps (sandbox_id, app_id) SELECT $1, id FROM app`, parent.ID, account); err != nil {
		t.Fatal(err)
	}
	raw, err := migrations.FS.ReadFile("20261206202656400_sandbox_app_read_backfill.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := pgtest.ExecMigration(ctx, t, pool, string(raw), true); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{parent.ID, forks[0].ID, restored.ID} {
		sb, err := s.Sandbox(ctx, account, id)
		if err != nil || !sb.RequiresAppRead {
			t.Fatalf("backfilled sandbox %s = %+v, %v", id, sb, err)
		}
	}
	_, err = s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{WorkspaceSnapshotID: snapshot.ID}))
	if !errors.Is(err, agents.ErrSandboxAppReadRequired) {
		t.Fatalf("restore from backfilled snapshot = %v", err)
	}
}
