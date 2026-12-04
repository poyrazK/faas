package state_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPgDirectReleaseHandoffRequiresBothFullTrafficWindows(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	_, app, baseline, target := healthFixture(t, store)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	handoff := time.Now().UTC().Truncate(time.Minute).Add(-time.Hour + 10*time.Second)
	baselineEnd := handoff.Truncate(time.Minute)
	targetEnd := baselineEnd.Add(31 * time.Minute)
	_, err := pool.Exec(ctx, `
		INSERT INTO deployment_first_traffic (deployment_id, recorded_at, entered_at_full_traffic, serving_before)
		VALUES ($1, $2, true, jsonb_build_array(jsonb_build_object('deployment_id', $3::text, 'traffic_percent', 100)))
		ON CONFLICT (deployment_id) DO UPDATE SET recorded_at=excluded.recorded_at,
			entered_at_full_traffic=true, serving_before=excluded.serving_before`, target.ID, handoff, baseline.ID)
	check(err)
	firstInterval, secondInterval := uuid.NewString(), uuid.NewString()
	_, err = pool.Exec(ctx, `
		INSERT INTO deployment_full_traffic_intervals (id, app_id, scope, deployment_id, started_at, ended_at)
		VALUES ($1, $3, 'production', $4, $6, $7), ($2, $3, 'production', $5, $7, $8)`,
		firstInterval, secondInterval, app.ID, baseline.ID, target.ID, baselineEnd.Add(-29*time.Minute), handoff, handoff.Add(time.Minute))
	check(err)

	due := func(want int) []state.ReleasePerformanceHandoff {
		t.Helper()
		rows, err := store.ListDueReleasePerformanceHandoffs(ctx, handoff.Add(-time.Minute), targetEnd, state.ReleasePerformanceHandoff{}, 16)
		check(err)
		if len(rows) != want {
			t.Fatalf("eligible handoffs = %+v, want %d", rows, want)
		}
		return rows
	}
	coverage, err := store.ReadDirectReleaseHandoffCoverage(ctx, app.ID, target.ID)
	check(err)
	if coverage.BaselineCovered || coverage.TargetCovered {
		t.Fatalf("short windows = %+v", coverage)
	}
	due(0)
	summary := api.ReleasePerformanceSnapshotSummary{ID: uuid.NewString(), ObservedAt: time.Now().UTC(),
		EvidenceStatus: api.ReleasePerformanceEvidenceAvailable}
	claimed := state.ReleasePerformanceHandoff{AppID: app.ID, BaselineID: baseline.ID, TargetID: target.ID, RecordedAt: handoff}
	check(store.SaveAutomaticReleasePerformanceSnapshot(ctx, claimed, summary, []byte(`{}`)))
	if _, err := store.ReadReleasePerformanceSnapshot(ctx, app.ID, summary.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("interrupted capture write = %v", err)
	}

	_, err = pool.Exec(ctx, "UPDATE deployment_full_traffic_intervals SET ended_at=$2 WHERE id=$1", secondInterval, targetEnd)
	check(err)
	due(0)
	_, err = pool.Exec(ctx, "UPDATE deployment_full_traffic_intervals SET started_at=$2 WHERE id=$1", firstInterval, baselineEnd.Add(-30*time.Minute))
	check(err)
	rows := due(1)
	check(store.SaveAutomaticReleasePerformanceSnapshot(ctx, rows[0], summary, []byte(`{}`)))
	if _, err := store.ReadReleasePerformanceSnapshot(ctx, app.ID, summary.ID); err != nil {
		t.Fatalf("verified capture write = %v", err)
	}
}

func TestPgManualReleaseSnapshotPersistsEvidenceStatus(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)
	_, app, baseline, target := healthFixture(t, store)
	for _, status := range []string{api.ReleasePerformanceEvidenceInsufficient, api.ReleasePerformanceEvidenceAvailable} {
		summary := api.ReleasePerformanceSnapshotSummary{
			ID: uuid.NewString(), BaselineDeploymentID: baseline.ID, TargetDeploymentID: target.ID,
			ObservedAt: time.Now().UTC(), EvidenceStatus: status,
		}
		row, created, err := store.SaveReleasePerformanceSnapshot(ctx, app.ID, summary, []byte(`{}`))
		if err != nil || !created || row.EvidenceStatus != status || row.CaptureSource != api.ReleasePerformanceCaptureManual {
			t.Fatalf("saved snapshot = %+v, created=%t, err=%v, want manual %s", row, created, err, status)
		}
	}
}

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
