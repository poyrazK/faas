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
	timeouts := `INSERT INTO native_postgres_binding_timeouts(binding_id,statement_timeout_ms,lock_timeout_ms,idle_in_transaction_session_timeout_ms,revision)
		VALUES($1,$2,0,0,1) ON CONFLICT(binding_id) DO UPDATE SET statement_timeout_ms=excluded.statement_timeout_ms`
	exec(timeouts, source, 30000)
	if _, got := one(); got.Blocked != state.ReleaseStartBindingTimeouts {
		t.Fatalf("binding with timeouts = %+v", got)
	}
	exec(timeouts, source, 0) // turned off again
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

	// The new login does not touch the snapshots of the serving deployment.
	snapshot, err := f.store.CreateSnapshot(ctx, state.Snapshot{DeploymentID: f.source.ID, FCVersion: "1.10.0", StorageKey: "snap/release-start", MemBytes: 1, DiskBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	stale := func() (stale bool) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT stale FROM snapshots WHERE id=$1`, snapshot.ID).Scan(&stale); err != nil {
			t.Fatal(err)
		}
		return stale
	}
	// The copy is live by now; a real start makes the login before it.
	exec(`UPDATE deployments SET status='superseded' WHERE id=$1`, candidate.ID)
	if err := f.store.PutManagedPostgresSecret(ctx, state.AppSecret{AccountID: f.acct.ID, AppID: f.app.ID, Scope: "production", Key: "DATABASE_URL", Ciphertext: []byte("sealed"), Kid: "kid",
		ManagedPostgresBindingID: production, ManagedCredentialRef: "ref-" + production, ManagedCredentialGeneration: 1}); err != nil {
		t.Fatal(err)
	}
	if stale() {
		t.Fatal("a production login made the default snapshot stale")
	}
	if err := f.store.DeleteManagedPostgresSecret(ctx, "ref-"+production); err != nil || stale() {
		t.Fatalf("deleting a production login: %v, default snapshot stale %v", err, stale())
	}
	exec(`UPDATE deployments SET status='live' WHERE id=$1`, candidate.ID)

	// A failed start marks its bindings for deletion; one that lost to another
	// start leaves the bindings that release uses.
	bindingState := func() (got string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT state FROM managed_postgres_bindings WHERE id=$1`, production).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	discard := func() error {
		return f.starts.DiscardProjectReleaseStartValues(ctx, f.acct.ID, f.project.ID, state.ProjectReleaseStartCopy{Bindings: []string{production}})
	}
	if err := discard(); err != nil || bindingState() != "deleting" {
		t.Fatalf("discard = %v, binding %s", err, bindingState())
	}
	exec(`UPDATE managed_postgres_bindings SET state='ready' WHERE id=$1`, production)
	if err := publish(); err != nil {
		t.Fatalf("publish: %v", err)
	}
	if err := discard(); !errors.Is(err, state.ErrConflict) || bindingState() != "ready" {
		t.Fatalf("discard after a release = %v, binding %s", err, bindingState())
	}
}

func TestPgProjectReleaseStartBuckets(t *testing.T) {
	projectReleaseStartBuckets(t, state.NewPgStore(pgtest.OpenMigrated(t)))
}

func TestPgProjectReleaseStartSyncs(t *testing.T) {
	projectReleaseStartSyncs(t, state.NewPgStore(pgtest.OpenMigrated(t)))
}
