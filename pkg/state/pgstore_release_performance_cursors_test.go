package state_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPgReleasePerformanceHistoryRejectsForeignCursors(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	account, err := store.CreateAccount(ctx, "history-cursors@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "history-cursors"})
	if err != nil {
		t.Fatal(err)
	}
	deployment := func(digest string) state.Deployment {
		t.Helper()
		dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: digest})
		if err != nil {
			t.Fatal(err)
		}
		return dep
	}
	baseline, target := deployment("sha256:baseline"), deployment("sha256:target")
	snapshot, foreignSnapshot := uuid.NewString(), uuid.NewString()
	stage, foreignStage, promotion := uuid.NewString(), uuid.NewString(), uuid.NewString()
	start := time.Now().UTC().Add(-time.Minute)
	if _, err := pool.Exec(ctx, `
		INSERT INTO release_performance_snapshots
			(id, app_id, baseline_deployment_id, target_deployment_id, observed_at, evidence)
		VALUES ($1, $3, $4, $5, $6, '{}'), ($2, $3, $5, $4, $6, '{}')`,
		snapshot, foreignSnapshot, app.ID, baseline.ID, target.ID, start); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO deployment_rollout_stages
			(id, app_id, scope, baseline_id, target_id, step, target_percent, started_at, ended_at)
		VALUES ($1, $3, 'default', $4, $5, 1, 10, $6, $7),
		       ($2, $3, 'default', $5, $4, 1, 10, $6, $7)`,
		stage, foreignStage, app.ID, baseline.ID, target.ID, start, start.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO deployment_full_traffic_intervals
			(id, app_id, scope, deployment_id, started_at, ended_at, last_stage_id, baseline_id)
		VALUES ($1, $2, 'default', $3, $4, $5, $6, $7)`,
		promotion, app.ID, target.ID, start.Add(time.Second), start.Add(2*time.Second), stage, baseline.ID); err != nil {
		t.Fatal(err)
	}

	rows, err := store.ListReleasePerformanceSnapshots(ctx, app.ID, target.ID, snapshot, 10)
	if err != nil || len(rows) != 0 {
		t.Fatalf("valid terminal snapshot cursor = %+v, %v", rows, err)
	}
	for _, invalid := range []string{foreignSnapshot, uuid.NewString()} {
		if _, err := store.ListReleasePerformanceSnapshots(ctx, app.ID, target.ID, invalid, 10); !errors.Is(err, state.ErrInvalidArgument) {
			t.Fatalf("invalid snapshot cursor %s = %v", invalid, err)
		}
	}

	stages, err := store.ListReleasePerformanceRolloutHistory(ctx, app.ID, target.ID, stage, 10)
	if err != nil || len(stages) != 1 || stages[0].ID != promotion {
		t.Fatalf("valid stage cursor = %+v, %v, want following promotion", stages, err)
	}
	stages, err = store.ListReleasePerformanceRolloutHistory(ctx, app.ID, target.ID, promotion, 10)
	if err != nil || len(stages) != 0 {
		t.Fatalf("valid terminal promotion cursor = %+v, %v", stages, err)
	}
	for _, invalid := range []string{foreignStage, uuid.NewString()} {
		if _, err := store.ListReleasePerformanceRolloutHistory(ctx, app.ID, target.ID, invalid, 10); !errors.Is(err, state.ErrInvalidArgument) {
			t.Fatalf("invalid rollout cursor %s = %v", invalid, err)
		}
	}
}
