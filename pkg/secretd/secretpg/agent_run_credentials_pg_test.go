//go:build !no_pg

package secretpg_test

import (
	"errors"
	"os"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/secretd"
	"github.com/onebox-faas/faas/pkg/secretd/secretpg"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261226200000 §6 — a run is live only when it serves customers with a
// released version, only its holder may ask, and only a linked group answers.
func TestAgentRunCredentialStoreOnPostgres(t *testing.T) {
	pool := pgtest.Open(t)
	ctx := t.Context()
	schema, err := os.ReadFile("schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(string(schema))
	// Version 2 has the content of version 1; version 3 is another one.
	exec(`CREATE OR REPLACE FUNCTION agent_version_content(p_agent uuid, p_version integer) RETURNS integer LANGUAGE sql AS $$ SELECT CASE p_version WHEN 2 THEN 1 ELSE p_version END $$`)
	account, agent, run, app, project, group := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO agents(id,state) VALUES($1,'active')`, agent)
	exec(`INSERT INTO agent_versions(agent_id,version,egress) SELECT $1,v,jsonb_build_object('app_id',$2::text,'allow',jsonb_build_array('a.example.com')) FROM generate_series(1,3) v`, agent, app)
	exec(`INSERT INTO agent_versions(agent_id,version) VALUES($1,4)`, agent)
	exec(`INSERT INTO agent_rollouts(agent_id,to_version,state) VALUES($1,1,'completed'),($1,3,'reverted')`, agent)
	exec(`INSERT INTO agent_runs(id,account_id,agent_id,agent_version,trigger,state,lease_token,lease_expires_at) VALUES($1,$2,$3,1,'api','starting','lease',now()+interval '1 minute')`, run, account, agent)
	store := secretpg.New(pool, state.NewPgStore(pool))

	for _, tc := range []struct {
		set  string
		live bool
	}{
		{`trigger='api'`, true},
		{`agent_version=2`, true},
		{`trigger='dev'`, false},
		{`trigger='test'`, false},
		{`trigger='trigger',agent_version=3`, false},
	} {
		exec(`UPDATE agent_runs SET ` + tc.set)
		got, err := store.AgentRunEgress(ctx, run, "lease")
		if err != nil || got.Live != tc.live || got.AccountID != account || got.Egress.AppID != app || len(got.Egress.Allow) != 1 {
			t.Fatalf("%s: %+v %v, want live %t", tc.set, got, err, tc.live)
		}
	}
	exec(`UPDATE agent_runs SET agent_version=1`)
	exec(`UPDATE agents SET state='paused'`)
	if got, err := store.AgentRunEgress(ctx, run, "lease"); err != nil || got.Live {
		t.Fatalf("an inactive agent: %+v %v", got, err)
	}
	if _, err := store.AgentRunEgress(ctx, run, "other"); !errors.Is(err, secretd.ErrNoAgentRunEgress) {
		t.Fatalf("another lease: %v", err)
	}
	for _, set := range []string{`agent_version=4`, `agent_version=1,state='succeeded'`, `state='running',lease_expires_at=now()-interval '1 second'`} {
		exec(`UPDATE agent_runs SET ` + set)
		if _, err := store.AgentRunEgress(ctx, run, "lease"); !errors.Is(err, secretd.ErrNoAgentRunEgress) {
			t.Fatalf("%s: %v", set, err)
		}
	}

	exec(`INSERT INTO apps(id,account_id,project_id,manifest) VALUES($1,$2,$3,'{}')`, app, account, project)
	exec(`INSERT INTO secret_groups(id,account_id,name) VALUES($1,$2,'payments')`, group, account)
	exec(`INSERT INTO secret_group_values(group_id,account_id,key,ciphertext) VALUES($1,$2,'KEY','sealed')`, group, account)
	linked := func(account, app, key string) error {
		_, blob, err := store.LinkedSecretGroupValueSealed(ctx, account, app, "payments", key)
		if err == nil && string(blob) != "sealed" {
			t.Fatalf("blob = %q", blob)
		}
		return err
	}
	if err := linked(account, app, "KEY"); !errors.Is(err, secretd.ErrUnknownGroupValue) {
		t.Fatalf("without a link: %v", err)
	}
	for _, column := range []string{"app_id", "project_id"} {
		target := map[string]string{"app_id": app, "project_id": project}[column]
		exec(`DELETE FROM secret_group_links`)
		exec(`INSERT INTO secret_group_links(group_id,account_id,`+column+`) VALUES($1,$2,$3)`, group, account, target)
		if err := linked(account, app, "KEY"); err != nil {
			t.Fatalf("linked by %s: %v", column, err)
		}
	}
	for _, args := range [][3]string{{account, app, "OTHER"}, {account, uuid.NewString(), "KEY"}, {uuid.NewString(), app, "KEY"}} {
		if err := linked(args[0], args[1], args[2]); !errors.Is(err, secretd.ErrUnknownGroupValue) {
			t.Fatalf("%v: %v", args, err)
		}
	}
}

func TestAgentRunCredentialQueriesOnMigratedSchema(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	store := secretpg.New(pool, state.NewPgStore(pool))
	if _, err := store.AgentRunEgress(t.Context(), uuid.NewString(), "lease"); !errors.Is(err, secretd.ErrNoAgentRunEgress) {
		t.Fatalf("run query: %v", err)
	}
	if _, _, err := store.LinkedSecretGroupValueSealed(t.Context(), uuid.NewString(), uuid.NewString(), "payments", "KEY"); !errors.Is(err, secretd.ErrUnknownGroupValue) {
		t.Fatalf("value query: %v", err)
	}
	var run bool
	if err := pool.QueryRow(t.Context(), `SELECT pg_get_constraintdef(oid) LIKE '%run%' FROM pg_constraint WHERE conname='sandbox_credential_seal_audit_created_by_run_check'`).Scan(&run); err != nil || !run {
		t.Fatalf("the audit refuses a run: %t %v", run, err)
	}
}
