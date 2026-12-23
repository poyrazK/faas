package state_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type releaseRunTestStore interface {
	state.Store
	state.AppTaskStore
	state.ReleaseRunStore
}

func TestReleaseRunsCrossedByMem(t *testing.T) { releaseRunsSuite(t, state.NewMemStore()) }

// TestReleaseRunsCrossedByPG also checks the served path: the cut-off is the
// target's serving_ended_at once it has one.
func TestReleaseRunsCrossedByPG(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	fx := releaseRunsSuite(t, s)
	if _, err := pool.Exec(ctx, `UPDATE deployments SET serving_ended_at = $2 WHERE id = $1`, fx.target.ID, fx.succeededAt.Add(fx.failedAt.Sub(fx.succeededAt)/2)); err != nil {
		t.Fatal(err)
	}
	runs, err := s.ReleaseRunsCrossedBy(ctx, fx.app.ID, fx.target.ID)
	if err != nil || len(runs) != 1 || runs[0].DeploymentID != fx.failed.ID {
		t.Fatalf("runs after the target served between the two admissions = %+v, %v; want only the failed release", runs, err)
	}
}

// TestReleaseRunReplacingPG pins the 2026-11-16 amendment of
// ADR-20261023181931: the release that replaced a target is the newest
// release task before the target stopped serving whose deployment still
// served then. One that never served, or that was rolled back to the target
// before it stopped serving, is not it.
func TestReleaseRunReplacingPG(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	fx := releaseRunsSuite(t, s)
	if _, ok, err := s.ReleaseRunReplacing(ctx, fx.app.ID, fx.target.ID); err != nil || ok {
		t.Fatalf("a target that never stopped serving: ok=%v err=%v, want none", ok, err)
	}
	ended := fx.failedAt.Add(time.Second)
	set := func(id string, status string, servingEnded *time.Time) {
		t.Helper()
		if _, err := pool.Exec(ctx, `UPDATE deployments SET status = $2, serving_ended_at = $3 WHERE id = $1`, id, status, servingEnded); err != nil {
			t.Fatal(err)
		}
	}
	later := ended.Add(time.Second)
	set(fx.target.ID, "superseded", &ended)
	set(fx.succeeded.ID, "superseded", &later)
	set(fx.failed.ID, "failed", nil)
	run, ok, err := s.ReleaseRunReplacing(ctx, fx.app.ID, fx.target.ID)
	if err != nil || !ok || run.DeploymentID != fx.succeeded.ID || !run.StartedAt.Equal(fx.succeededAt) || run.Revision != fx.succeeded.Revision {
		t.Fatalf("replacing = %+v ok=%v err=%v, want the succeeded release (the failed one never served)", run, ok, err)
	}
	set(fx.succeeded.ID, "live", nil)
	if run, ok, err := s.ReleaseRunReplacing(ctx, fx.app.ID, fx.target.ID); err != nil || !ok || run.DeploymentID != fx.succeeded.ID {
		t.Fatalf("replacing a live successor = %+v ok=%v err=%v", run, ok, err)
	}
	earlier := ended.Add(-time.Millisecond)
	set(fx.succeeded.ID, "superseded", &earlier)
	if run, ok, err := s.ReleaseRunReplacing(ctx, fx.app.ID, fx.target.ID); err != nil || ok {
		t.Fatalf("a release rolled back to the target before it stopped serving = %+v ok=%v err=%v, want none", run, ok, err)
	}
}

func TestDatabaseSwitchRejectsNewMigrationAtAdmissionAndCutover(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	fx := releaseRunsSuite(t, store)
	if err := store.MarkDeploymentLive(ctx, fx.succeeded.ID); err != nil {
		t.Fatal(err)
	}

	planHash := func() string {
		t.Helper()
		runs, err := store.DatabaseSwitchReleaseRuns(ctx, fx.app.ID, fx.target.ID, api.DefaultEnvScope)
		if err != nil || len(runs) == 0 {
			t.Fatalf("read release review: %+v %v", runs, err)
		}
		return state.DatabaseSwitchReleaseReviewHash(runs)
	}
	sw := state.DatabaseSwitch{
		ID: uuid.NewString(), AppID: fx.app.ID, AccountID: fx.app.AccountID, Scope: api.DefaultEnvScope,
		FromDeploymentID: fx.succeeded.ID, TargetDeploymentID: fx.target.ID, UndoneDeploymentIDs: []string{fx.succeeded.ID, fx.failed.ID},
		SourceDatabaseID: uuid.NewString(), TargetDatabaseID: uuid.NewString(), TargetName: "review-copy", RestorePoint: fx.succeededAt,
	}
	stale := planHash()
	fx.release("", 40*time.Second, state.AppTaskFailed)
	reserve := func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "INSERT INTO release_database_switch_recoveries "+
			"(switch_id,subject_id,source_id,source_provider_id,source_resource_id,target_id,target_resource_id,restore_point,plan_hash,capacity_mode,grace_seconds) "+
			"VALUES ($1,$2,$3,'source','source',$4,'',$5,$6,'plan',0)", sw.ID, sw.AccountID, sw.SourceDatabaseID, sw.TargetDatabaseID, sw.RestorePoint, stale)
		return err
	}
	if _, err := store.CreateReservedDatabaseSwitch(ctx, sw, stale, func(pgx.Tx) error {
		t.Fatal("stale approval reserved a database")
		return nil
	}); !errors.Is(err, state.ErrDatabaseSwitchReviewChanged) {
		t.Fatalf("stale admission returned %v", err)
	}

	var err error
	sw, err = store.CreateReservedDatabaseSwitch(ctx, sw, planHash(), reserve)
	if err != nil {
		t.Fatal(err)
	}
	// A migration can start and fail during restore without promoting its code.
	fx.release("", 50*time.Second, state.AppTaskFailed)
	legacy, err := pool.Exec(ctx, "UPDATE release_database_switches SET lease_token='legacy-worker',lease_until=clock_timestamp()+interval '1 minute' WHERE id=$1", sw.ID)
	if err != nil || legacy.RowsAffected() != 0 {
		t.Fatalf("legacy claim was not skipped: %v %v", legacy, err)
	}
	if _, err := pool.Exec(ctx, "UPDATE release_database_switches SET phase=$2 WHERE id=$1", sw.ID, state.DatabaseSwitchSwitching); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	due, err := store.ClaimDueDatabaseSwitches(ctx, uuid.NewString(), now, now.Add(time.Minute), 1)
	if err != nil || len(due) != 1 || due[0].ID != sw.ID {
		t.Fatalf("upgraded worker could not lease reserved switch: %+v %v", due, err)
	}
	sw = due[0]
	if err := store.MarkDeploymentLive(state.WithDatabaseSwitchLease(ctx, sw), sw.TargetDeploymentID); !errors.Is(err, state.ErrDatabaseSwitchReviewChanged) {
		t.Fatalf("stale promotion returned %v", err)
	}
	live, err := store.LiveDeploymentForScope(ctx, sw.AppID, sw.Scope)
	if err != nil || live.ID != sw.FromDeploymentID {
		t.Fatalf("stale promotion changed live release to %s: %v", live.ID, err)
	}

	// Confirm a fresh review in this fixture, then exercise the real publication.
	if _, err := pool.Exec(ctx, "UPDATE release_database_switch_recoveries SET release_review_hash=$2 WHERE switch_id=$1", sw.ID, planHash()); err != nil {
		t.Fatal(err)
	}
	writeCtx := state.WithDatabaseSwitchLease(ctx, sw)
	if err := store.MarkDeploymentLive(writeCtx, sw.TargetDeploymentID); err != nil {
		t.Fatal(err)
	}
	if owns, err := store.OwnsDatabaseSwitchPromotion(ctx, sw); err != nil || !owns {
		t.Fatalf("switch-owned promotion is missing its receipt: %v %v", owns, err)
	}
	if _, err := pool.Exec(ctx, "UPDATE deployments SET promoted_at=clock_timestamp()+interval '1 second' WHERE id=$1", sw.TargetDeploymentID); err != nil {
		t.Fatal(err)
	}
	if owns, err := store.OwnsDatabaseSwitchPromotion(ctx, sw); err != nil || owns {
		t.Fatalf("receipt accepted a different serving period of the same deployment: %v %v", owns, err)
	}
}

type releaseRunFixture struct {
	release                   func(string, time.Duration, state.AppTaskStatus) state.Deployment
	app                       state.App
	target, succeeded, failed state.Deployment
	succeededAt, failedAt     time.Time
}

// releaseRunsSuite pins ADR-1448's crossing rule at the store: started
// release tasks of other deployments in the target's scope after the target
// was created (it never served), oldest first, failed ones included.
func releaseRunsSuite(t *testing.T, store releaseRunTestStore) releaseRunFixture {
	ctx := context.Background()
	account, err := store.CreateAccount(ctx, "release-runs-"+uuid.NewString()[:8]+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "release-runs-" + uuid.NewString()[:8], RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now().UTC().Truncate(time.Second).Add(time.Second)
	admitted := map[string]time.Time{}
	release := func(scope string, offset time.Duration, status state.AppTaskStatus) state.Deployment {
		t.Helper()
		d, err := store.CreateDeployment(ctx, state.Deployment{
			AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + uuid.NewString(),
			Status: state.DeploySnapshotting, Scope: scope,
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []state.DeploymentStatus{state.DeployBuilding, state.DeployImaging, state.DeploySnapshotting} {
			if err := store.UpdateDeploymentStatus(ctx, d.ID, s, ""); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.SetDeploymentRootfs(ctx, d.ID, "/tmp/r.ext4", "apps/release/"+d.ID+".ext4", 4096); err != nil {
			t.Fatal(err)
		}
		started := base.Add(offset)
		task, err := store.CreateAppTask(ctx, state.CreateAppTaskParams{
			AccountID: account.ID, AppID: app.ID, DeploymentID: d.ID,
			Kind: state.AppTaskKindRelease, Command: []string{"bin/migrate"}, CreatedAt: started.Add(-2 * time.Second),
		})
		if err != nil {
			t.Fatal(err)
		}
		claimed, err := store.ClaimNextAppTask(ctx, "schedd", started.Add(-time.Second), time.Minute)
		if err != nil || claimed.ID != task.ID {
			t.Fatalf("claim = %+v, %v", claimed, err)
		}
		running, err := store.MarkAppTaskRunning(ctx, task.ID, *claimed.LeaseToken, started)
		if err != nil || running.StartedAt == nil {
			t.Fatalf("running task: %+v %v", running, err)
		}
		admitted[d.ID] = *running.StartedAt
		finished := started.Add(time.Second)
		if authoritative := running.StartedAt.Add(time.Second); authoritative.After(finished) {
			finished = authoritative
		}
		exit := 0
		completion := state.CompleteAppTaskParams{
			ID: task.ID, LeaseToken: *claimed.LeaseToken, Status: status, ExitCode: &exit, FinishedAt: finished,
		}
		if status == state.AppTaskFailed {
			exit = 1
			code, message := "exit_nonzero", "migration failed"
			completion.FailureCode, completion.FailureMessage = &code, &message
		}
		if _, err := store.CompleteAppTask(ctx, completion); err != nil {
			t.Fatal(err)
		}
		got, err := store.DeploymentByID(ctx, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	release("", -10*time.Second, state.AppTaskSucceeded) // before the target existed
	target := release("", 5*time.Second, state.AppTaskSucceeded)
	succeeded := release("", 10*time.Second, state.AppTaskSucceeded)
	failed := release("", 20*time.Second, state.AppTaskFailed)
	release("staging", 30*time.Second, state.AppTaskSucceeded) // another scope

	runs, err := store.ReleaseRunsCrossedBy(ctx, app.ID, target.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 {
		t.Fatalf("runs = %+v, want the succeeded and the failed release", runs)
	}
	want := []struct {
		d      state.Deployment
		status state.AppTaskStatus
		at     time.Time
	}{{succeeded, state.AppTaskSucceeded, admitted[succeeded.ID]}, {failed, state.AppTaskFailed, admitted[failed.ID]}}
	for i, w := range want {
		r := runs[i]
		if r.DeploymentID != w.d.ID || r.Revision != w.d.Revision || r.Status != w.status || !r.StartedAt.Equal(w.at) {
			t.Fatalf("run %d = %+v, want %s rev %d %s at %s", i, r, w.d.ID, w.d.Revision, w.status, w.at)
		}
	}
	if runs, err := store.ReleaseRunsCrossedBy(ctx, app.ID, uuid.NewString()); err != nil || len(runs) != 0 {
		t.Fatalf("runs for an unknown target = %+v, %v; want none", runs, err)
	}
	if runs, err := store.ReleaseRunsCrossedBy(ctx, uuid.NewString(), target.ID); err != nil || len(runs) != 0 {
		t.Fatalf("runs for another app's target = %+v, %v; want none", runs, err)
	}
	return releaseRunFixture{release: release, app: app, target: target, succeeded: succeeded, failed: failed, succeededAt: admitted[succeeded.ID], failedAt: admitted[failed.ID]}
}

// TestReleaseMigrationDatabasesPG lists only live migration bindings that
// deliver into the scope, the databases a release task can change.
func TestReleaseMigrationDatabasesPG(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	account, err := store.CreateAccount(ctx, "release-dbs-"+uuid.NewString()[:8]+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "release-dbs-" + uuid.NewString()[:8], RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	database := func(name string) string {
		id := uuid.NewString()
		if _, err := pool.Exec(ctx, `INSERT INTO managed_postgres_databases(id,account_id,name,region,postgres_major,service_class,availability,backend_id,backend_fingerprint) VALUES($1,$2,$3,'eu',17,'development','single_zone','test',$4)`,
			id, account.ID, name, strings.Repeat("a", 64)); err != nil {
			t.Fatal(err)
		}
		return id
	}
	bind := func(databaseID, scope, access, key string, deleted bool) {
		id := uuid.NewString()
		if _, err := pool.Exec(ctx, `INSERT INTO managed_postgres_bindings(id,account_id,database_id,app_id,scope,environment_key,access) VALUES($1,$2,$3,$4,$5,$6,$7)`,
			id, account.ID, databaseID, app.ID, scope, key, access); err != nil {
			t.Fatal(err)
		}
		if err := store.PutManagedPostgresSecret(ctx, state.AppSecret{AccountID: account.ID, AppID: app.ID, Scope: scope, Key: key,
			ManagedPostgresBindingID: id, ManagedCredentialRef: "private-ref-" + id, ManagedCredentialGeneration: 1,
			Kid: "kid", Ciphertext: []byte("private-ciphertext"), ValueHash: "0123456789abcdef"}); err != nil {
			t.Fatal(err)
		}
		if deleted {
			if _, err := pool.Exec(ctx, `UPDATE managed_postgres_bindings SET state = 'deleted', deleted_at = now() WHERE id = $1`, id); err != nil {
				t.Fatal(err)
			}
		}
	}
	orders, audit, staging, gone := database("orders"), database("audit"), database("staging-db"), database("gone")
	bind(orders, "default", "migration", "MIGRATION_DATABASE_URL", false)
	bind(orders, "default", "read_write", "DATABASE_URL", false)
	bind(audit, "default", "read_write", "AUDIT_DATABASE_URL", false)
	bind(staging, "staging", "migration", "MIGRATION_DATABASE_URL", false)
	bind(gone, "default", "migration", "OLD_MIGRATION_DATABASE_URL", true)

	got, err := store.ReleaseMigrationDatabases(ctx, app.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != orders || got[0].Name != "orders" {
		t.Fatalf("migration databases = %+v, want only orders", got)
	}
}
