package state_test

import (
	"slices"
	"testing"
	"time"
)

// Historical analytics uses retained interval evidence; missing proof remains
// unknown rather than assigning a current restart to an older window.
func TestRequestTelemetryCompletenessPG(t *testing.T) {
	store, pool, ctx, _, app, _, _, _ := routeRemovalFixture(t)
	now := time.Now().UTC()
	from, until := now.Add(-time.Hour), now.Add(-2*time.Minute)

	if _, err := pool.Exec(ctx, "INSERT INTO request_analytics_rollup_audit(app_id,audited_since) VALUES($1,$2)", app.ID, from.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	gaps, err := store.RequestTelemetryCompleteness(ctx, app.ID, from, until)
	if err != nil || len(gaps) != 0 {
		t.Fatalf("healthy coverage: gaps %v err %v, want none", gaps, err)
	}
	// Seed a heartbeat just short of the recent window, then advance it
	// through the same writer used by gateways.
	if _, err := pool.Exec(ctx, "DELETE FROM request_analytics_coverage_intervals"); err != nil {
		t.Fatal(err)
	}
	recentUntil := time.Now().UTC()
	if _, err := pool.Exec(ctx, "UPDATE request_telemetry_coverage SET source_at=$1, received_at=$1", recentUntil.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	gaps, err = store.RequestTelemetryCaptureCompleteness(ctx, app.ID, from, recentUntil)
	if err != nil || !slices.Equal(gaps, []string{"telemetry_ingestion_pending"}) {
		t.Fatalf("fresh lagging watermark: gaps %v err %v, want telemetry_ingestion_pending", gaps, err)
	}
	gaps, err = store.RequestTelemetryCompleteness(ctx, app.ID, from, recentUntil)
	if err != nil || !slices.Equal(gaps, []string{"telemetry_coverage_unknown"}) {
		t.Fatalf("live verdict: gaps %v err %v, want telemetry_coverage_unknown", gaps, err)
	}
	const heartbeat = `SELECT record_telemetry_coverage(
		node_name,boot_id,sequence+1,true,10000,0,0,clock_timestamp(),false,0,'[]',false
	) FROM request_telemetry_coverage`
	if _, err := pool.Exec(ctx, heartbeat); err != nil {
		t.Fatal(err)
	}
	gaps, err = store.RequestTelemetryCaptureCompleteness(ctx, app.ID, from, recentUntil)
	if err != nil || len(gaps) != 0 {
		t.Fatalf("advanced watermark: gaps %v err %v, want none", gaps, err)
	}
	// The same gap in a settled window is past the writer's continuity
	// grace. A returning gateway starts a new interval at its receipt.
	if _, err := pool.Exec(ctx, "DELETE FROM request_analytics_coverage_intervals"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE request_telemetry_coverage SET source_at=$1, received_at=$1", until.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	gaps, err = store.RequestTelemetryCaptureCompleteness(ctx, app.ID, from, until)
	if err != nil || !slices.Equal(gaps, []string{"telemetry_coverage_unknown"}) {
		t.Fatalf("expired watermark: gaps %v err %v, want telemetry_coverage_unknown", gaps, err)
	}
	if _, err := pool.Exec(ctx, heartbeat); err != nil {
		t.Fatal(err)
	}
	gaps, err = store.RequestTelemetryCaptureCompleteness(ctx, app.ID, from, until)
	if err != nil || !slices.Equal(gaps, []string{"telemetry_coverage_unknown"}) {
		t.Fatalf("new interval after silence: gaps %v err %v, want telemetry_coverage_unknown", gaps, err)
	}
	// A gateway that became healthy inside the window may have lost rows
	// before it did.
	if _, err := pool.Exec(ctx, "DELETE FROM request_analytics_coverage_intervals"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE request_telemetry_coverage SET healthy_since=$1, source_at=$2", from.Add(time.Second), until.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	gaps, err = store.RequestTelemetryCaptureCompleteness(ctx, app.ID, from, until)
	if err != nil || !slices.Equal(gaps, []string{"telemetry_coverage_unknown"}) {
		t.Fatalf("restart inside the window: gaps %v err %v, want telemetry_coverage_unknown", gaps, err)
	}
	if _, err := store.RequestTelemetryCompleteness(ctx, "not-a-uuid", from, until); err == nil {
		t.Fatal("malformed app id accepted")
	}
}
