//go:build !no_pg

package state_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Hunt 34 H34-14: two deploys of one app 4 s apart. The first one's build
// creation updated its deployment, then (through the
// lifecycle_successor_deployments trigger) waited for the account row the
// second deploy held while it waited for that deployment. Postgres aborted
// the build creation and the deploy failed with "deadlock detected".
func TestPgCreateBuildWithIDWaitsForADeployHoldingTheAccount(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	acct, err := s.CreateAccount(ctx, "build-lock-order@example.com", api.PlanScale)
	if err != nil {
		t.Fatal(err)
	}
	app, err := s.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "build-lock-order", Status: state.AppActive, RAMMB: 256, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := s.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindTarball, SourcePath: "/var/spool/faas/lock-order.tar.gz", SourceBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	other, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Rollback(ctx) }()
	if _, err := other.Exec(ctx, `select 1 from accounts where id=$1 for no key update`, acct.ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.CreateBuildWithID(ctx, uuid.NewString(), dep.ID, state.DeploymentKindTarball, 1, "")
		done <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var waiting int
		if err := pool.QueryRow(ctx, `select count(*) from pg_stat_activity where datname=current_database() and wait_event_type='Lock'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("build creation never waited for the account the other deploy holds")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := other.Exec(ctx, `select 1 from deployments where id=$1 for update`, dep.ID); err != nil {
		t.Fatalf("the other deploy was aborted: %v", err)
	}
	if err := other.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("CreateBuildWithID: %v", err)
	}
	got, err := s.DeploymentByID(ctx, dep.ID)
	if err != nil || got.Status != state.DeployBuilding {
		t.Fatalf("deployment = %s (%v), want building", got.Status, err)
	}
}

func TestPgBuildAcceptanceCommitsSourceManifestAccess(t *testing.T) {
	s, ctx := pgStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	acct, err := s.CreateAccount(ctx, "build-manifest-access@example.com", api.PlanPro)
	must(err)
	app, err := s.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "build-manifest-access", RequireAuthn: true,
		PublicAuthMode: api.AppPublicAuthModeBearer, RAMMB: 256, MaxConcurrency: 1})
	must(err)
	deploy := func() state.Deployment {
		t.Helper()
		d, err := s.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindTarball, Status: state.DeployPending})
		must(err)
		return d
	}
	original := deploy()
	usedID := uuid.NewString()
	_, err = s.CreateBuildWithID(ctx, usedID, original.ID, original.Kind, 100, "")
	must(err)

	candidate := deploy()
	want := state.AppManifestAccess{PublicAuthMode: api.AppPublicAuthModeOpen, DeclaredAccess: api.ServiceAccessPublic}
	reports := 0
	source := state.ContextWithBuildManifestAccess(ctx, func(state.App) state.AppManifestAccess { return want },
		func(_ context.Context, changed state.App, _ state.AppManifestAccess, after state.AppManifestAccess) {
			reports++
			if changed.ID != app.ID || after != want {
				t.Fatalf("reported wrong build access: %s, %+v", changed.ID, after)
			}
		})
	if _, err := s.CreateBuildWithID(source, usedID, candidate.ID, candidate.Kind, 100, ""); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("queue with duplicate ID: %v, want a conflict", err)
	}
	current, err := s.AppByID(ctx, app.ID)
	must(err)
	if current.ManifestAccess() != app.ManifestAccess() || reports != 0 {
		t.Fatal("the rejected build changed app access or published a change")
	}
	pending, err := s.DeploymentByID(ctx, candidate.ID)
	must(err)
	if pending.Status != state.DeployPending {
		t.Fatalf("the rejected build left its deployment in %s", pending.Status)
	}
	_, err = s.CreateBuildWithID(source, uuid.NewString(), candidate.ID, candidate.Kind, 100, "")
	must(err)
	current, err = s.AppByID(ctx, app.ID)
	must(err)
	if current.ManifestAccess() != want || reports != 1 {
		t.Fatal("queue acceptance did not atomically change access and report it once")
	}
}
