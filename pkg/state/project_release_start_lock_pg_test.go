//go:build !no_pg

package state_test

// adr: 20261223170000 — a release and a deploy finish under steady traffic.

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

// holdJournalLocks takes the locks of a request journal insert that has not
// committed: its foreign-key checks lock the apps and then the namespace.
func holdJournalLocks(t *testing.T, pool *pgxpool.Pool, account string, apps ...string) pgx.Tx {
	t.Helper()
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	if _, err := tx.Exec(t.Context(), `SELECT 1 FROM apps WHERE id::text = ANY($1::text[]) FOR KEY SHARE`, apps); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), `SELECT 1 FROM resource_namespaces WHERE id = $1 FOR KEY SHARE`, account); err != nil {
		t.Fatal(err)
	}
	return tx
}

// finishesUnderJournal fails, naming the blocked statements, when run waits for
// the journal's locks.
func finishesUnderJournal(t *testing.T, pool *pgxpool.Pool, name string, run func(context.Context) error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- run(ctx) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("%s while requests are journaled: %v", name, err)
		}
	case <-time.After(10 * time.Second):
		var waiting string
		_ = pool.QueryRow(context.WithoutCancel(ctx), `SELECT coalesce(string_agg(left(query, 200), E'\n'), '') FROM pg_stat_activity
			WHERE datname = current_database() AND cardinality(pg_blocking_pids(pid)) > 0`).Scan(&waiting)
		cancel()
		<-done
		t.Fatalf("%s waited for a request journal insert:\n%s", name, waiting)
	}
}

// A release writes every app of the project in one transaction. When one of
// its app locks excluded foreign-key checks, a journal insert naming two of
// the apps deadlocked with it, and under steady traffic the next insert did it
// again: the start failed after two seconds or hung until the client left.
func TestPgProjectReleaseStartFinishesUnderTraffic(t *testing.T) {
	ctx, pool := t.Context(), pgtest.OpenMigrated(t)
	store := state.NewPgStore(pool)
	api := newReleaseStartFixture(t, store)
	web := api
	var err error
	if web.app, err = store.CreateApp(ctx, state.App{AccountID: api.acct.ID, OrgID: api.app.OrgID, ProjectID: api.project.ID, Slug: "start-web",
		WorkloadName: "start-web", RAMMB: 256, Manifest: state.AppManifest{RevisionPinTTLSeconds: 3600}}); err != nil {
		t.Fatal(err)
	}
	web.source = web.deploy(t, "default", false)
	web.variable(t, "default", "MODE", "web")
	web.secret(t, "default", "TOKEN", "hash-2", "sealed-2")
	plan := api.plan(t)

	journal := holdJournalLocks(t, pool, api.acct.ID, api.app.ID, web.app.ID)
	finishesUnderJournal(t, pool, "copying the values", func(ctx context.Context) error {
		_, err := store.CopyProjectReleaseStartValues(ctx, api.acct.ID, api.project.ID, plan, false)
		return err
	})
	if err := journal.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	members := []state.ProjectReleaseMember{
		{AppID: api.app.ID, DeploymentID: api.deploy(t, "production", true).ID},
		{AppID: web.app.ID, DeploymentID: web.deploy(t, "production", true).ID},
	}
	holdJournalLocks(t, pool, api.acct.ID, api.app.ID, web.app.ID)
	finishesUnderJournal(t, pool, "publishing the release", func(ctx context.Context) error {
		_, err := store.PublishFirstProjectRelease(ctx, api.acct.ID, api.project.ID, plan.Hash, 3600, members)
		return err
	})
}

// A deploy holds its account and then waits for its app. A journal insert
// holds the app and then checks the account, so the account lock must let that
// check through.
func TestPgDeployAccountLockAdmitsJournal(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	store := state.NewPgStore(pool)
	f := newReleaseStartFixture(t, store)
	next := f.deploy(t, "production", true)
	holdJournalLocks(t, pool, f.acct.ID)
	finishesUnderJournal(t, pool, "a deployment status change", func(ctx context.Context) error {
		return store.UpdateDeploymentStatus(ctx, next.ID, state.DeploySuperseded, "")
	})
	idle := 120
	finishesUnderJournal(t, pool, "an app update", func(ctx context.Context) error {
		_, err := store.UpdateApp(ctx, f.app.ID, state.UpdateAppParams{IdleTimeoutS: &idle, SetIdleTimeout: true})
		return err
	})
}

// Another write to the app that commits after the change took its snapshot,
// such as an earlier start's cleanup, makes Postgres refuse the change. It must
// start over, not fail the release start or leave a copy running.
func TestPgReleaseCopyChangesRetrySerialization(t *testing.T) {
	ctx, pool := t.Context(), pgtest.OpenMigrated(t)
	store := state.NewPgStore(pool)
	f := newReleaseStartFixture(t, store)
	dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: f.app.ID, Scope: "production", Kind: state.DeploymentKindImage,
		ImageDigest: f.source.ImageDigest, TrafficPercentExplicit: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []struct {
		name string
		want state.DeploymentStatus
		run  func(context.Context) error
	}{
		{"mark live", state.DeployLive, func(ctx context.Context) error { return store.MarkDeploymentLiveDark(ctx, dep.ID) }},
		{"retire", state.DeploySuperseded, func(ctx context.Context) error {
			return store.UpdateDeploymentStatus(ctx, dep.ID, state.DeploySuperseded, "")
		}},
	} {
		other, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = other.Rollback(context.Background()) }()
		if tag, err := other.Exec(ctx, `UPDATE app_binding_promotion_revisions SET app_id = app_id WHERE app_id = $1`, f.app.ID); err != nil || tag.RowsAffected() != 1 {
			t.Fatalf("hold the app's revision: %v %v", tag, err)
		}
		done := make(chan error, 1)
		go func() { done <- change.run(ctx) }()
		waitBlocked(t, pool, done)
		if err := other.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatalf("%s after a concurrent write: %v", change.name, err)
		}
		if got, err := store.DeploymentByID(ctx, dep.ID); err != nil || got.Status != change.want {
			t.Fatalf("%s: status %s %v, want %s", change.name, got.Status, err, change.want)
		}
	}
}

func waitBlocked(t *testing.T, pool *pgxpool.Pool, done <-chan error) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		select {
		case err := <-done:
			t.Fatalf("the change did not meet the concurrent write: %v", err)
		default:
		}
		var blocked bool
		if err := pool.QueryRow(t.Context(), `SELECT EXISTS(SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND cardinality(pg_blocking_pids(pid)) > 0)`).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			return
		}
	}
	t.Fatal("the change never waited for the concurrent write")
}

// TestReleaseTriggersLockAppsWithoutKeyLock keeps the triggers a release fires
// on FOR NO KEY UPDATE: a later redefinition copied from an older body would
// bring the deadlock back.
func TestReleaseTriggersLockAppsWithoutKeyLock(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	names := []string{"app_runtime_config_change_lock_app", "reject_pinned_release_secret_mutation", "guard_route_removal_traffic",
		"guard_production_lifecycle", "guard_staged_github_job", "guard_environment_secret_reference_baseline"}
	var relaxed int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_proc p JOIN pg_namespace s ON s.oid=p.pronamespace
		WHERE s.nspname=current_schema() AND p.proname=ANY($1) AND p.prosrc ~* 'from apps\M[^;]*for no key update'
		AND p.prosrc !~* 'from apps\M[^;]*for update'`, names).Scan(&relaxed); err != nil {
		t.Fatal(err)
	}
	if relaxed != len(names) {
		t.Fatalf("%d of %d release triggers lock the app FOR NO KEY UPDATE", relaxed, len(names))
	}
}
