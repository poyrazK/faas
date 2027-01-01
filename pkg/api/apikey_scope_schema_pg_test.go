//go:build !no_pg

package api

import (
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
)

func TestAPIKeyScopeSchemaParityAndQueueConsumeUpgrade(t *testing.T) {
	pool := pgtest.Open(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `CREATE TABLE api_keys(scopes text[] NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	read := func(name string) (string, string) {
		t.Helper()
		raw, err := migrations.FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		up, down, ok := strings.Cut(string(raw), "-- +goose Down")
		if !ok {
			t.Fatal("missing Down migration")
		}
		return up, down
	}
	old, _ := read("20261029085359401_api_key_agent_scope.sql")
	if _, err := pool.Exec(ctx, old); err != nil {
		t.Fatal(err)
	}
	insert := func(scope string) error {
		_, err := pool.Exec(ctx, `INSERT INTO api_keys(scopes) VALUES($1)`, []string{scope})
		return err
	}
	constraintFailure := func(err error) {
		t.Helper()
		var pgerr *pgconn.PgError
		if !errors.As(err, &pgerr) || pgerr.Code != "23514" {
			t.Fatalf("want CHECK rejection, got %v", err)
		}
	}
	constraintFailure(insert(ScopeQueuesConsume))
	up, down := read("20261114190000001_queue_consume_api_key_scope.sql")
	for range 2 {
		if _, err := pool.Exec(ctx, up); err != nil {
			t.Fatal(err)
		}
	}
	// v5 (ADR-20261117232109) adds data:read on top of v4.
	constraintFailure(insert(ScopeDataRead))
	upV5, downV5 := read("20261119170402100_api_key_data_read_scope.sql")
	for range 2 {
		if _, err := pool.Exec(ctx, upV5); err != nil {
			t.Fatal(err)
		}
	}
	// v6 (2026-11-29 async review) adds apps:invoke on top of v5.
	constraintFailure(insert(ScopeAppsInvoke))
	upV6, downV6 := read("20261130073623100_api_key_apps_invoke_scope.sql")
	for range 2 {
		if _, err := pool.Exec(ctx, upV6); err != nil {
			t.Fatal(err)
		}
	}
	// v7 (protected environment approvals) adds protected_environments:direct.
	constraintFailure(insert(ScopeProtectedEnvironmentDirect))
	upV7, downV7 := read("20261206125541200_api_key_protected_environments_scope.sql")
	for range 2 {
		if _, err := pool.Exec(ctx, upV7); err != nil {
			t.Fatal(err)
		}
	}
	// v8 (ADR-20261208082038) adds sandboxes:read and sandboxes:write.
	constraintFailure(insert(ScopeSandboxesWrite))
	upV8, downV8 := read("20261209132050100_api_key_sandboxes_scopes.sql")
	for range 2 {
		if _, err := pool.Exec(ctx, upV8); err != nil {
			t.Fatal(err)
		}
	}
	// v9 (ADR-20261223213000) adds sandboxes:identity.
	constraintFailure(insert(ScopeSandboxesIdentity))
	upV9, downV9 := read("20261225022833200_api_key_sandboxes_identity_scope.sql")
	for range 2 {
		if _, err := pool.Exec(ctx, upV9); err != nil {
			t.Fatal(err)
		}
	}
	// v10 (ADR-20261224104108) adds market:call.
	constraintFailure(insert(ScopeMarketCall))
	upV10, downV10 := read("20261227083456200_api_key_market_call_scope.sql")
	for range 2 {
		if _, err := pool.Exec(ctx, upV10); err != nil {
			t.Fatal(err)
		}
	}
	// v11 (ADR-20270101141700) adds build_cache:read and build_cache:write.
	constraintFailure(insert(ScopeBuildCacheWrite))
	upV11, downV11 := read("20270101141700200_api_key_build_cache_scopes.sql")
	for range 2 {
		if _, err := pool.Exec(ctx, upV11); err != nil {
			t.Fatal(err)
		}
	}
	for scope := range validScopes {
		if err := insert(scope); err != nil {
			t.Errorf("API accepts %s but migrated DB rejects it: %v", scope, err)
		}
	}
	constraintFailure(insert("not:a:scope"))
	if _, err := pool.Exec(ctx, `INSERT INTO api_keys(scopes) VALUES('{}')`); err == nil {
		t.Fatal("empty scope set accepted")
	}
	if _, err := pool.Exec(ctx, downV11); err == nil {
		t.Fatal("rollback allowed active build_cache keys")
	}
	if _, err := pool.Exec(ctx, `DELETE FROM api_keys WHERE scopes && ARRAY['build_cache:read', 'build_cache:write']`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, downV11); err != nil {
		t.Fatal(err)
	}
	constraintFailure(insert(ScopeBuildCacheWrite))
	if _, err := pool.Exec(ctx, downV10); err == nil {
		t.Fatal("rollback allowed active market:call keys")
	}
	if _, err := pool.Exec(ctx, `DELETE FROM api_keys WHERE scopes && ARRAY['market:call']`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, downV10); err != nil {
		t.Fatal(err)
	}
	constraintFailure(insert(ScopeMarketCall))
	if _, err := pool.Exec(ctx, downV9); err == nil {
		t.Fatal("rollback allowed active sandboxes:identity keys")
	}
	if _, err := pool.Exec(ctx, `DELETE FROM api_keys WHERE scopes && ARRAY['sandboxes:identity']`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, downV9); err != nil {
		t.Fatal(err)
	}
	constraintFailure(insert(ScopeSandboxesIdentity))
	if _, err := pool.Exec(ctx, downV8); err == nil {
		t.Fatal("rollback allowed active sandboxes keys")
	}
	if _, err := pool.Exec(ctx, `DELETE FROM api_keys WHERE scopes && ARRAY['sandboxes:read', 'sandboxes:write']`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, downV8); err != nil {
		t.Fatal(err)
	}
	constraintFailure(insert(ScopeSandboxesWrite))
	if _, err := pool.Exec(ctx, downV7); err == nil {
		t.Fatal("rollback allowed active protected_environments:direct keys")
	}
	if _, err := pool.Exec(ctx, `DELETE FROM api_keys WHERE scopes && ARRAY['protected_environments:direct']`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, downV7); err != nil {
		t.Fatal(err)
	}
	constraintFailure(insert(ScopeProtectedEnvironmentDirect))
	if _, err := pool.Exec(ctx, downV6); err == nil {
		t.Fatal("rollback allowed active apps:invoke keys")
	}
	if _, err := pool.Exec(ctx, `DELETE FROM api_keys WHERE scopes && ARRAY['apps:invoke']`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, downV6); err != nil {
		t.Fatal(err)
	}
	constraintFailure(insert(ScopeAppsInvoke))
	if _, err := pool.Exec(ctx, downV5); err == nil {
		t.Fatal("rollback allowed active data:read keys")
	}
	if _, err := pool.Exec(ctx, `DELETE FROM api_keys WHERE scopes && ARRAY['data:read']`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, downV5); err != nil {
		t.Fatal(err)
	}
	constraintFailure(insert(ScopeDataRead))
	if _, err := pool.Exec(ctx, down); err == nil {
		t.Fatal("rollback allowed active consume keys")
	}
	if _, err := pool.Exec(ctx, `DELETE FROM api_keys WHERE scopes && ARRAY['queues:consume']`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, down); err != nil {
		t.Fatal(err)
	}
	constraintFailure(insert(ScopeQueuesConsume))
	if err := insert(ScopeAgent); err != nil {
		t.Fatal("rollback lost previous agent scope", err)
	}
	if _, err := pool.Exec(ctx, up); err != nil {
		t.Fatal(err)
	}
	if err := insert(ScopeQueuesConsume); err != nil {
		t.Fatal(err)
	}
}
