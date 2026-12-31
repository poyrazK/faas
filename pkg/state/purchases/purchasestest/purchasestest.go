// Package purchasestest opens a test database that holds the purchase tables
// and the columns they read from other tables.
package purchasestest

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
)

const parents = `CREATE TABLE accounts (id uuid PRIMARY KEY);
	CREATE TABLE orgs (id uuid PRIMARY KEY, personal_org boolean NOT NULL DEFAULT false, personal_owner_account_id uuid, deleted_pending boolean NOT NULL DEFAULT false);
	CREATE TABLE apps (id uuid PRIMARY KEY, org_id uuid);
	CREATE TABLE agents (id uuid PRIMARY KEY, app_id uuid);
	CREATE TABLE platform_tenants (id uuid PRIMARY KEY);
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
