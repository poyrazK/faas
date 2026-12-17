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
		testInterruptedBuildRequeue(t, context.Background(), store, app.ID, nil, nil)
	})
	t.Run("pgstore", func(t *testing.T) {
		store, pool, ctx := pgStoreWithPool(t)
		_, appID, _ := seedLiveDeploy(t, store, ctx)
		testInterruptedBuildRequeue(t, ctx, store, appID, store, func() func() {
			t.Helper()
			// A failed display-log insert must not strand the build.
			if _, err := pool.Exec(ctx, `alter table deployment_logs add constraint test_reject_interruption_notice check (line <> 'Builder interrupted; queued for retry.')`); err != nil {
				t.Fatal(err)
			}
			return func() {
				t.Helper()
				if _, err := pool.Exec(ctx, `alter table deployment_logs drop constraint test_reject_interruption_notice`); err != nil {
					t.Fatal(err)
				}
			}
		})
	})
}

func testInterruptedBuildRequeue(t *testing.T, ctx context.Context, store interruptionStore, appID string, projector state.BuildInterruptionNoticeProjector, injectFailure func() func()) {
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
	var restoreLogWrites func()
	if injectFailure != nil {
		restoreLogWrites = injectFailure()
	}
	const notice = "Builder interrupted; queued for retry."
	if err := store.RequeueInterruptedBuild(ctx, claim, notice); err != nil {
		t.Fatal(err)
	}
	queued, err := store.BuildByID(ctx, build.ID)
	if err != nil || queued.Status != state.BuildQueued || !queued.WasRequeued || !queued.StartedAt.IsZero() || !queued.EnqueuedAt.Equal(claim.EnqueuedAt) {
		t.Fatalf("want original build queued at its original position: %+v, %v", queued, err)
	}
	if err := store.RequeueInterruptedBuild(ctx, claim, notice); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("stale claim must not create a second notice: %v", err)
	}
	if projector != nil {
		if err := projector.ProjectBuildInterruptionNotices(ctx, dep.ID); err == nil {
			t.Fatal("want the injected log projection error")
		}
		stillQueued, err := store.BuildByID(ctx, build.ID)
		if err != nil || stillQueued.Status != state.BuildQueued {
			t.Fatalf("notice projection failure must not affect requeue: %+v, %v", stillQueued, err)
		}
		if logs, _, err := store.ListDeploymentLogs(ctx, dep.ID, 0, 5); err != nil || len(logs) != 0 {
			t.Fatalf("failed projection must not publish a notice: %v, %v", logs, err)
		}
		restoreLogWrites()
		// A normal global retry pass must recover the original durable
		// receipt. Running the pass again must not duplicate its log row.
		for range 2 {
			if err := projector.ProjectBuildInterruptionNotices(ctx, ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	logs, _, err := store.ListDeploymentLogs(ctx, dep.ID, 0, 5)
	if err != nil || len(logs) != 1 || logs[0].Stream != "build" || logs[0].Line != notice {
		t.Fatalf("want one durable build notice: %v, %v", logs, err)
	}
}
