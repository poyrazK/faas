// Package purchasestest opens a test database that holds the purchase tables
// and the columns they read from other tables.
package purchasestest

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
)

const parents = `CREATE TABLE accounts (id uuid PRIMARY KEY);
	CREATE TABLE orgs (id uuid PRIMARY KEY, personal_org boolean NOT NULL DEFAULT false, personal_owner_account_id uuid, deleted_pending boolean NOT NULL DEFAULT false);
	CREATE TABLE apps (id uuid PRIMARY KEY, org_id uuid);
	CREATE TABLE agents (id uuid PRIMARY KEY, app_id uuid, account_id uuid, name text, state text NOT NULL DEFAULT 'active');
	CREATE TABLE platform_tenants (id uuid PRIMARY KEY, account_id uuid);
	CREATE TABLE agent_run_approvals (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), run_id uuid NOT NULL, account_id uuid NOT NULL, expires_at timestamptz NOT NULL, released_at timestamptz);
	CREATE TABLE agent_run_approval_decisions (approval_id uuid PRIMARY KEY, account_id uuid NOT NULL, decision text NOT NULL);
	CREATE TABLE app_webhooks (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), account_id uuid NOT NULL, scope text NOT NULL DEFAULT 'account', enabled boolean NOT NULL DEFAULT true, event_filter text[] NOT NULL);
	CREATE TABLE app_webhook_deliveries (webhook_id uuid NOT NULL, app_id uuid, account_id uuid NOT NULL, event text NOT NULL, payload jsonb NOT NULL, source_event_id uuid);
	CREATE TABLE agent_runs (id uuid PRIMARY KEY, account_id uuid NOT NULL, agent_id uuid NOT NULL, tenant_id uuid, trigger text NOT NULL DEFAULT 'api',
		state text NOT NULL DEFAULT 'running', lease_token text, lease_expires_at timestamptz DEFAULT now()+interval '1 hour', cancel_requested_at timestamptz,
		input_untrusted boolean NOT NULL DEFAULT false, github_repository text, outcome_checks_skip text);
	CREATE TABLE agent_run_continuations (run_id uuid PRIMARY KEY, from_run_id uuid NOT NULL);
	CREATE TABLE agent_run_fanout_members (run_id uuid PRIMARY KEY, fanout_run_id uuid NOT NULL);
	CREATE TABLE agent_run_capability_summaries (run_id uuid PRIMARY KEY, taint_source text);`

// Open returns the database, or skips the test when there is none.
func Open(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := pgtest.Open(t)
	names, err := migrations.FS.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var up string
	for _, n := range names {
		if strings.HasSuffix(n.Name(), "_agent_payment_connections.sql") || strings.HasSuffix(n.Name(), "_agent_purchases.sql") {
			raw, err := migrations.FS.ReadFile(n.Name())
			if err != nil {
				t.Fatal(err)
			}
			one, _, _ := strings.Cut(string(raw), "-- +goose Down")
			up += one
		}
	}
	for _, q := range []string{parents, up, up} { // the second run proves replay
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	return pool
}

// Approval opens a run approval until the given time, in a run that is added
// if there is none.
func Approval(t *testing.T, pool *pgxpool.Pool, account, run uuid.UUID, until time.Time) uuid.UUID {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `INSERT INTO agent_runs (id,account_id,agent_id) VALUES ($1,$2,$2) ON CONFLICT DO NOTHING`, run, account); err != nil {
		t.Fatal(err)
	}
	var id uuid.UUID
	if err := pool.QueryRow(t.Context(), `INSERT INTO agent_run_approvals (run_id,account_id,expires_at) VALUES ($1,$2,$3) RETURNING id`, run, account, until).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// Decide records a person's answer to an approval, as apid does.
func Decide(t *testing.T, pool *pgxpool.Pool, approval, by uuid.UUID, decision string) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `INSERT INTO agent_run_approval_decisions VALUES ($1,$2,$3)`, approval, by, decision); err != nil {
		t.Fatal(err)
	}
}
