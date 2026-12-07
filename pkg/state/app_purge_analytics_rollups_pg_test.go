//go:build !no_pg

package state_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// A flush that starts while the app's purge is in progress waits for it, as
// the purge holds the app row FOR UPDATE from before it deletes rollups,
// then skips the gone app instead of writing rows that outlive the purge.
func TestPgRequestAnalyticsFlushWaitsOutPurgeInProgress(t *testing.T) {
	st, pool, ctx := pgStoreWithPool(t)
	acct, err := st.CreateAccount(ctx, "flush-purge-race@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := st.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "flush-purge-race", Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 5, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	purge, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = purge.Rollback(ctx) }()
	if _, err := purge.Exec(ctx, `SELECT 1 FROM apps WHERE id = $1 FOR UPDATE`, app.ID); err != nil {
		t.Fatal(err)
	}
	row := state.RequestAnalyticsRollup{AppID: uuid.MustParse(app.ID), AccountID: uuid.MustParse(acct.ID), DeploymentID: uuid.New(),
		BucketStart: time.Now().UTC().Truncate(time.Minute).Add(-5 * time.Minute), DimensionKind: "route", Dimension: "/", Method: "GET", Status: 200, Requests: 1}
	row.LatencyHist[0] = 1
	flushed := make(chan error, 1)
	go func() { flushed <- st.AddRequestAnalyticsRollups(ctx, []state.RequestAnalyticsRollup{row}, nil) }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var waiting bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND query LIKE '%request_analytics_minutes%')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case err := <-flushed:
			t.Fatalf("flush finished (%v) while the purge held the app row; it must wait", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("flush never waited on the purge's app row lock")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := purge.Exec(ctx, `DELETE FROM apps WHERE id = $1`, app.ID); err != nil {
		t.Fatal(err)
	}
	if err := purge.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-flushed; err != nil {
		t.Fatalf("flush after the purge: %v", err)
	}
	for _, table := range []string{"request_analytics_minutes", "request_analytics_hours"} {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE app_id = $1`, app.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("%s rows written for the purged app = %d, want 0", table, n)
		}
	}
}

// A flush apid still held when the app was purged writes nothing for it, so
// its rollups do not come back; live apps in the same flush still land.
func TestPgRequestAnalyticsFlushSkipsPurgedApp(t *testing.T) {
	st, pool, ctx := pgStoreWithPool(t)
	acct, app, dep := seedLiveDeploy(t, st, ctx)
	at := time.Now().UTC().Truncate(time.Minute).Add(-5 * time.Minute)
	live, purged := uuid.MustParse(app), uuid.New()
	rows := make([]state.RequestAnalyticsRollup, 0, 2)
	for _, id := range []uuid.UUID{live, purged} {
		row := state.RequestAnalyticsRollup{AppID: id, AccountID: uuid.MustParse(acct), DeploymentID: uuid.MustParse(dep),
			BucketStart: at, DimensionKind: "route", Dimension: "/", Method: "GET", Status: 200, Requests: 1}
		row.LatencyHist[0] = 1
		rows = append(rows, row)
	}
	if err := st.AddRequestAnalyticsRollups(ctx, rows, nil); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordRequestAnalyticsRollupGaps(ctx, []state.RequestAnalyticsGap{{AppID: live, Minute: at}, {AppID: purged, Minute: at}}); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"request_analytics_minutes", "request_analytics_hours", "request_analytics_rollup_gaps"} {
		for id, want := range map[uuid.UUID]int{live: 1, purged: 0} {
			var n int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE app_id = $1`, id).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != want {
				t.Errorf("%s rows for app %s = %d, want %d", table, id, n, want)
			}
		}
	}
}

// The analytics rollups of a purged app's requests go with its raw
// telemetry. None of these tables has an FK to apps, so on production
// (2026-12-04) 37 purged apps' hourly rows outlived the purge until the
// retention sweep, up to 14 days on.
func TestPgDeleteAppPermanentlyRemovesAnalyticsRollups(t *testing.T) {
	st, pool, ctx := pgStoreWithPool(t)
	acct, app, _ := seedLiveDeploy(t, st, ctx)
	for _, table := range []string{"request_analytics_minutes", "request_analytics_hours"} {
		if _, err := pool.Exec(ctx, `INSERT INTO `+table+` (app_id, bucket_start, dimension_kind, dimension, method, status, deployment_id, account_id,
  requests, error_requests, cold_boots, request_time_ms, latency_max_ms, latency_hist)
VALUES ($1, date_trunc('hour', now()), 'route', '/', 'GET', 200, $2, $3, 1, 0, 0, 5, 5, array_fill(0::bigint, ARRAY[45]))`, app, uuid.NewString(), acct); err != nil {
			t.Fatalf("seed %s: %v", table, err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO request_analytics_rollup_gaps (app_id, bucket_start) VALUES ($1, date_trunc('minute', now()))`, app); err != nil {
		t.Fatalf("seed rollup gap: %v", err)
	}
	if _, err := st.ScheduleAppDeletion(ctx, app, time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := st.ClaimAppDeletion(ctx, app); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteAppPermanently(ctx, app); err != nil {
		t.Fatalf("DeleteAppPermanently: %v", err)
	}
	for _, table := range []string{"request_analytics_minutes", "request_analytics_hours", "request_analytics_rollup_gaps"} {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE app_id = $1`, app).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("%s rows of the purged app = %d, want 0", table, n)
		}
	}
}
