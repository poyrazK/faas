//go:build !no_pg

package state_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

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
