//go:build !no_pg

package state_test

// adr: 20261223170000

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPgProjectReleaseStart(t *testing.T) {
	projectReleaseStart(t, state.NewPgStore(pgtest.OpenMigrated(t)))
}

// Every default Postgres binding needs a ready production one on the same
// database before the first release is published.
func TestPgProjectReleaseStartPostgresBindings(t *testing.T) {
	ctx, pool := t.Context(), pgtest.OpenMigrated(t)
	f := newReleaseStartFixture(t, state.NewPgStore(pool))
	databases := [2]string{uuid.NewString(), uuid.NewString()}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	for i, id := range databases {
		exec(`INSERT INTO managed_postgres_databases(id,account_id,name,region,postgres_major,service_class,availability,backend_id,backend_fingerprint) VALUES($1,$2,$3,'eu',17,'development','single_zone','test',$4)`,
			id, f.acct.ID, "db-"+string(rune('a'+i)), strings.Repeat("a", 64))
	}
	bind := func(database, scope, access string) string {
		t.Helper()
		id := uuid.NewString()
		exec(`INSERT INTO managed_postgres_bindings(id,account_id,database_account_id,database_id,app_id,scope,environment_key,access,state,provider_identity_id,credential_ref)
			VALUES($1,$2,$2,$3,$4,$5,'DATABASE_URL',$6,'ready',$7,$7)`, id, f.acct.ID, database, f.app.ID, scope, access, "ref-"+id)
		return id
	}
	remove := func(id string) {
		t.Helper()
		exec(`UPDATE managed_postgres_bindings SET state='deleted', deleted_at=now() WHERE id=$1`, id)
	}
	one := func() (state.ProjectReleaseStart, state.ProjectReleaseStartPostgres) {
		t.Helper()
		plan := f.plan(t)
		if len(plan.Apps) != 1 || len(plan.Apps[0].Postgres) != 1 || len(plan.Apps[0].Connections) != 0 {
			t.Fatalf("plan = %+v", plan)
		}
		return plan, plan.Apps[0].Postgres[0]
	}

	source := bind(databases[0], "default", "read_write")
	plan, got := one()
	if got != (state.ProjectReleaseStartPostgres{SourceID: source, DatabaseID: databases[0], EnvironmentKey: "DATABASE_URL", Access: "read_write"}) || plan.Apps[0].PostgresBindingCount != 2 {
		t.Fatalf("planned binding = %+v, count %d", got, plan.Apps[0].PostgresBindingCount)
	}
	if _, err := f.starts.CopyProjectReleaseStartValues(ctx, f.acct.ID, f.project.ID, plan, false); err != nil {
		t.Fatal(err)
	}
	candidate := f.deploy(t, "production", true)
	publish := func() error {
		_, err := f.starts.PublishFirstProjectRelease(ctx, f.acct.ID, f.project.ID, plan.Hash, 3600, []state.ProjectReleaseMember{{AppID: f.app.ID, DeploymentID: candidate.ID}})
		return err
	}
	refused := func(why, blocked string) {
		t.Helper()
		current, got := one()
		if got.Blocked != blocked || current.Hash != plan.Hash {
			t.Fatalf("%s: binding = %+v, same plan %v", why, got, current.Hash == plan.Hash)
		}
		if err := publish(); !errors.Is(err, state.ErrConflict) {
			t.Fatalf("publish with %s = %v, want ErrConflict", why, err)
		}
	}
	refused("no production binding", "")
	other := bind(databases[1], "production", "read_write")
	refused("another production database", state.ReleaseStartBindingDiffers)
	remove(other)
	other = bind(databases[0], "production", "read_only")
	refused("another production access", state.ReleaseStartBindingDiffers)
	remove(other)
	production := bind(databases[0], "production", "read_write")
	exec(`UPDATE managed_postgres_bindings SET state='provisioning' WHERE id=$1`, production)
	refused("a production binding that is not ready", state.ReleaseStartBindingNotReady)
	exec(`UPDATE managed_postgres_bindings SET state='ready' WHERE id=$1`, production)

	// The Data API's own login does not move.
	exec(`UPDATE managed_postgres_bindings SET access='data_api' WHERE id=ANY($1::uuid[])`, []string{source, production})
	if _, got := one(); got.Blocked != state.ReleaseStartBindingAccess {
		t.Fatalf("data API binding = %+v", got)
	}
	exec(`UPDATE managed_postgres_bindings SET access='read_write' WHERE id=ANY($1::uuid[])`, []string{source, production})
	if _, got := one(); got.ProductionID != production || got.Blocked != "" {
		t.Fatalf("paired binding = %+v", got)
	}
	if err := publish(); err != nil {
		t.Fatalf("publish: %v", err)
	}
}
