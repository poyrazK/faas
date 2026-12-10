package state_test

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

type interruptionStore interface {
	state.BuildInterruptionRecoveryStore
	CreateDeployment(context.Context, state.Deployment) (state.Deployment, error)
	CreateBuild(context.Context, string, state.DeploymentKind, int64, string) (state.Build, error)
	ClaimQueuedBuild(context.Context, string) (state.Build, error)
	BuildByID(context.Context, string) (state.Build, error)
	ListDeploymentLogs(context.Context, string, int64, int) ([]state.LogEntry, bool, error)
}

func TestInterruptedBuildRequeueAndNotice(t *testing.T) {
	t.Run("memstore", func(t *testing.T) {
		store := state.NewMemStore()
		app := seedMemAffinityApp(t, store)
		testInterruptedBuildRequeue(t, context.Background(), store, app.ID, nil)
	})
	t.Run("pgstore", func(t *testing.T) {
		store, pool, ctx := pgStoreWithPool(t)
		_, appID, _ := seedLiveDeploy(t, store, ctx)
		testInterruptedBuildRequeue(t, ctx, store, appID, func() {
			t.Helper()
			// Force the INSERT to fail after the UPDATE. Neither may commit.
			if _, err := pool.Exec(ctx, `alter table deployment_logs add constraint test_reject_interruption_notice check (line <> 'injected notice failure')`); err != nil {
				t.Fatal(err)
			}
		})
	})
}

func testInterruptedBuildRequeue(t *testing.T, ctx context.Context, store interruptionStore, appID string, injectFailure func()) {
	t.Helper()
	dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: appID, Kind: state.DeploymentKindTarball, Status: state.DeployPending})
	if err != nil {
		t.Fatal(err)
	}
	build, err := store.CreateBuild(ctx, dep.ID, state.DeploymentKindTarball, 1, "")
	if err != nil {
		t.Fatal(err)
	}
	claim, err := store.ClaimQueuedBuild(ctx, build.ID)
	if err != nil {
		t.Fatal(err)
	}
	if injectFailure != nil {
		injectFailure()
		if err := store.RequeueInterruptedBuild(ctx, claim, "injected notice failure"); err == nil || errors.Is(err, state.ErrNotFound) {
			t.Fatalf("want notice insert error, got %v", err)
		}
		running, err := store.BuildByID(ctx, build.ID)
		if err != nil || running.Status != state.BuildRunning || !running.StartedAt.Equal(claim.StartedAt) {
			t.Fatalf("log failure must leave the original claim untouched: %+v, %v", running, err)
		}
		if logs, _, err := store.ListDeploymentLogs(ctx, dep.ID, 0, 5); err != nil || len(logs) != 0 {
			t.Fatalf("failed write must not publish a notice: %v, %v", logs, err)
		}
	}
	const notice = "Builder interrupted; queued for retry."
	if err := store.RequeueInterruptedBuild(ctx, claim, notice); err != nil {
		t.Fatal(err)
	}
	queued, err := store.BuildByID(ctx, build.ID)
	if err != nil || queued.Status != state.BuildQueued || !queued.StartedAt.IsZero() || !queued.EnqueuedAt.Equal(claim.EnqueuedAt) {
		t.Fatalf("want original build queued at its original position: %+v, %v", queued, err)
	}
	if err := store.RequeueInterruptedBuild(ctx, claim, notice); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("stale claim must not create a second notice: %v", err)
	}
	logs, _, err := store.ListDeploymentLogs(ctx, dep.ID, 0, 5)
	if err != nil || len(logs) != 1 || logs[0].Stream != "build" || logs[0].Line != notice {
		t.Fatalf("want one durable build notice: %v, %v", logs, err)
	}
}
