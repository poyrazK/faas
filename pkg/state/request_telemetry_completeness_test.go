package state_test

import (
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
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
	const staleBacklog = `WITH reporting AS (
		UPDATE request_telemetry_coverage SET source_at=$1, received_at=$1, app_scoped=true, pending_count=1
		RETURNING node_name
	)
	INSERT INTO request_telemetry_app_gaps(node_name,app_id,last_gap_at,pending_count,pending_since,dropped_total,updated_at)
	SELECT node_name,$2::uuid,$1,1,$3::timestamptz,0,$1 FROM reporting`
	if _, err := pool.Exec(ctx, staleBacklog, until.Add(-time.Second), app.ID, from.Add(15*time.Minute)); err != nil {
		t.Fatal(err)
	}
	gaps, err = store.RequestTelemetryCaptureCompleteness(ctx, app.ID, from, until)
	if err != nil || !slices.Equal(gaps, []string{"telemetry_coverage_unknown"}) {
		t.Fatalf("expired watermark with backlog: gaps %v err %v, want telemetry_coverage_unknown", gaps, err)
	}
	gaps, err = store.RequestTelemetryCompleteness(ctx, app.ID, from, until)
	if err != nil || !slices.Equal(gaps, []string{"telemetry_coverage_unknown", "telemetry_ingestion_pending"}) {
		t.Fatalf("live verdict with expired watermark: gaps %v err %v, want unknown coverage and pending ingestion", gaps, err)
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

func TestRouteReleaseTelemetryCompletenessUsesAdmissionWindowPG(t *testing.T) {
	store, pool, ctx, _, app, _, _, _ := routeRemovalFixture(t)
	admissionUntil := time.Now().UTC().Truncate(time.Minute).Add(-time.Hour)
	from := admissionUntil.Add(-2 * time.Minute)
	completionUntil := admissionUntil.Add(api.CustomerRequestEnvelopeTimeout)
	joinedAt := admissionUntil.Add(time.Minute)
	if _, err := pool.Exec(ctx, `INSERT INTO compute_nodes(name,target_url,vpcpus,mem_mb,max_concurrency,admission_ceiling_mb,created_at)
 VALUES('late-gateway','unix:///run/test.sock',2,1024,10,512,$1)`, joinedAt); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO request_analytics_coverage_watermarks(node_name,registered_at,previous_source_at,source_at)
 VALUES('late-gateway',$1,$1,$2)`, joinedAt, completionUntil); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO request_analytics_coverage_intervals(node_name,covered_since,covered_until)
 VALUES('late-gateway',$1,$2)`, joinedAt, completionUntil); err != nil {
		t.Fatal(err)
	}

	gaps, err := store.RouteReleaseTelemetryCompleteness(ctx, app.ID, from, admissionUntil, completionUntil)
	if err != nil || len(gaps) != 0 {
		t.Fatalf("gateway joined after admission: gaps %v err %v, want none", gaps, err)
	}
	gaps, err = store.RequestTelemetryCompleteness(ctx, app.ID, from, completionUntil)
	if err != nil || !slices.Contains(gaps, "telemetry_coverage_unknown") {
		t.Fatalf("ordinary window includes the late gateway: gaps %v err %v, want telemetry_coverage_unknown", gaps, err)
	}
	if tag, err := pool.Exec(ctx, `INSERT INTO request_analytics_coverage_gaps(node_name,app_id,gap_from,gap_until)
 SELECT node_name,$1,$3,$4 FROM request_analytics_coverage_intervals WHERE source_kind='raw' AND covered_since<=$2 LIMIT 1`,
		app.ID, from, joinedAt, joinedAt.Add(time.Minute)); err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("record delivery loss on a participating gateway: %v (%v)", tag, err)
	}
	gaps, err = store.RouteReleaseTelemetryCompleteness(ctx, app.ID, from, admissionUntil, completionUntil)
	if err != nil || !slices.Contains(gaps, "telemetry_window_incomplete") {
		t.Fatalf("delivery loss after admission closed: gaps %v err %v, want telemetry_window_incomplete", gaps, err)
	}
}

func TestRouteReleaseTelemetryCompletenessStartsAtGatewayRegistrationPG(t *testing.T) {
	store, pool, ctx, _, app, _, _, _ := routeRemovalFixture(t)
	from := time.Now().UTC().Truncate(time.Minute).Add(-time.Hour)
	admissionUntil := from.Add(10 * time.Minute)
	completionUntil := admissionUntil.Add(api.CustomerRequestEnvelopeTimeout)
	joinedAt := from.Add(time.Minute)
	const node = "new-gateway"
	productionMonitorExec(t, pool, `INSERT INTO compute_nodes(name,target_url,vpcpus,mem_mb,max_concurrency,admission_ceiling_mb,created_at)
		VALUES($1,'unix:///run/new-gateway.sock',2,1024,10,512,$2)`, node, joinedAt)
	productionMonitorExec(t, pool, `INSERT INTO request_analytics_coverage_watermarks(node_name,registered_at,previous_source_at,source_at)
		VALUES($1,$2,$2,$3)`, node, joinedAt, completionUntil)
	productionMonitorExec(t, pool, `INSERT INTO request_analytics_coverage_intervals(node_name,covered_since,covered_until)
		VALUES($1,$2,$3)`, node, joinedAt, completionUntil)
	check := func(want []string) {
		t.Helper()
		got, err := store.RouteReleaseTelemetryCompleteness(ctx, app.ID, from, admissionUntil, completionUntil)
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("coverage gaps = %v (%v), want %v", got, err, want)
		}
	}
	check(nil)
	gaps, err := store.RequestTelemetryCompleteness(ctx, app.ID, from, completionUntil)
	if err != nil || !slices.Contains(gaps, "telemetry_coverage_unknown") {
		t.Fatalf("ordinary analytics coverage = %v (%v), want unknown", gaps, err)
	}
	productionMonitorExec(t, pool, `UPDATE request_analytics_coverage_intervals SET covered_since=$2 WHERE node_name=$1`,
		node, joinedAt.Add(time.Minute))
	check([]string{"telemetry_coverage_unknown"})
	productionMonitorExec(t, pool, `UPDATE request_analytics_coverage_intervals SET covered_since=$2 WHERE node_name=$1`, node, joinedAt)
	// A previous registration under the same name keeps the earlier period relevant.
	productionMonitorExec(t, pool, `UPDATE request_analytics_coverage_watermarks SET registered_at=$2 WHERE node_name=$1`,
		node, from.Add(-time.Minute))
	check([]string{"telemetry_coverage_unknown"})
}

func TestRouteReleaseTelemetryCompletenessAcceptsCleanDrainPG(t *testing.T) {
	store, pool, ctx, _, app, _, _, _ := routeRemovalFixture(t)
	admissionUntil := time.Now().UTC().Truncate(time.Minute).Add(-time.Hour)
	from := admissionUntil.Add(-2 * time.Minute)
	completionUntil := admissionUntil.Add(api.CustomerRequestEnvelopeTimeout)
	drainedAt := admissionUntil.Add(7 * time.Minute)
	stoppedAt := drainedAt.Add(time.Minute)
	const node = "retired-gateway"
	productionMonitorExec(t, pool, `INSERT INTO compute_nodes(name,target_url,vpcpus,mem_mb,max_concurrency,admission_ceiling_mb,
		lifecycle,created_at,drain_completed_at)
		VALUES($1,'unix:///run/retired-gateway.sock',2,1024,10,512,'maintenance',$2,$3)`, node, from.Add(-time.Hour), drainedAt)
	productionMonitorExec(t, pool, `INSERT INTO request_telemetry_coverage(node_name,boot_id,sequence,enabled,sampling_basis_points,
		dropped_total,pending_count,source_at,received_at,healthy_since)
		VALUES($1,gen_random_uuid(),1,true,10000,0,0,$2,$2,$3)`, node, stoppedAt, from.Add(-time.Minute))

	check := func(label string, want ...string) {
		t.Helper()
		gaps, err := store.RouteReleaseTelemetryCompleteness(ctx, app.ID, from, admissionUntil, completionUntil)
		if err != nil || !slices.Equal(gaps, want) {
			t.Fatalf("%s: gaps = %v (%v), want %v", label, gaps, err, want)
		}
	}
	check("unverified stop", "telemetry_coverage_unknown")
	productionMonitorExec(t, pool, "UPDATE request_telemetry_coverage SET clean_stop_at=$2,pending_count=1 WHERE node_name=$1", node, stoppedAt)
	check("backlog at stop", "telemetry_coverage_unknown")
	productionMonitorExec(t, pool, "UPDATE request_telemetry_coverage SET pending_count=0,clean_stop_at=NULL WHERE node_name=$1", node)
	productionMonitorExec(t, pool, "UPDATE compute_nodes SET lifecycle='active' WHERE name=$1", node)
	productionMonitorExec(t, pool, "UPDATE request_telemetry_coverage SET clean_stop_at=$2 WHERE node_name=$1", node, stoppedAt)
	check("node still active", "telemetry_coverage_unknown")
	productionMonitorExec(t, pool, "UPDATE compute_nodes SET lifecycle='maintenance',drain_completed_at=$2 WHERE name=$1", node, stoppedAt.Add(time.Minute))
	productionMonitorExec(t, pool, "UPDATE request_telemetry_coverage SET clean_stop_at=$2 WHERE node_name=$1", node, stoppedAt)
	check("stop before drain", "telemetry_coverage_unknown")
	productionMonitorExec(t, pool, "UPDATE compute_nodes SET drain_completed_at=$2 WHERE name=$1", node, drainedAt)
	productionMonitorExec(t, pool, "UPDATE request_telemetry_coverage SET clean_stop_at=$2 WHERE node_name=$1", node, stoppedAt)

	check("verified clean drain")
	gaps, err := store.RequestTelemetryCompleteness(ctx, app.ID, from, completionUntil)
	if err != nil || !slices.Contains(gaps, "telemetry_coverage_unknown") {
		t.Fatalf("ordinary windows should still require full coverage: %v (%v)", gaps, err)
	}

	laterFrom, laterUntil := stoppedAt.Add(time.Minute), stoppedAt.Add(3*time.Minute)
	checkLater := func() {
		t.Helper()
		gaps, err := store.RouteReleaseTelemetryCompleteness(ctx, app.ID, laterFrom, laterUntil, laterUntil.Add(api.CustomerRequestEnvelopeTimeout))
		if err != nil || len(gaps) != 0 {
			t.Fatalf("release admitted while the gateway was drained: gaps = %v (%v)", gaps, err)
		}
	}
	checkLater()
	productionMonitorExec(t, pool, "UPDATE compute_nodes SET lifecycle='unavailable' WHERE name=$1", node)
	checkLater()

	productionMonitorExec(t, pool, "UPDATE compute_nodes SET lifecycle='active' WHERE name=$1", node)
	productionMonitorExec(t, pool, `UPDATE request_telemetry_coverage SET boot_id=gen_random_uuid(),clean_stop_at=NULL,
		healthy_since=transaction_timestamp(),source_at=transaction_timestamp(),received_at=transaction_timestamp()
		WHERE node_name=$1`, node)
	check("historical coverage after reactivation")
	checkLater()
	var resumedAt time.Time
	if err := pool.QueryRow(ctx, "SELECT resumed_at FROM request_analytics_clean_drains WHERE node_name=$1 AND drained_at=$2",
		node, drainedAt).Scan(&resumedAt); err != nil || resumedAt.Before(laterUntil) {
		t.Fatalf("reactivation did not close the historical drain: %s (%v)", resumedAt, err)
	}

	productionMonitorExec(t, pool, `INSERT INTO request_analytics_coverage_gaps(node_name,app_id,gap_from,gap_until)
		VALUES($1,$2,$3,$4)`, node, app.ID, admissionUntil.Add(time.Minute), drainedAt)
	check("app loss before drain", "telemetry_window_incomplete")
}

func TestRouteReleaseTelemetryCompletenessSpansCleanRestartsPG(t *testing.T) {
	store, pool, ctx, _, app, _, _, _ := routeRemovalFixture(t)
	from := time.Now().UTC().Truncate(time.Minute).Add(-time.Hour)
	admissionUntil := from.Add(10 * time.Minute)
	completionUntil := admissionUntil.Add(api.CustomerRequestEnvelopeTimeout)
	firstDrained, firstDelivered, firstResumed := from.Add(2*time.Minute), from.Add(3*time.Minute), from.Add(5*time.Minute)
	secondDrained, secondDelivered, secondResumed := from.Add(7*time.Minute), from.Add(8*time.Minute), from.Add(9*time.Minute)
	const node = "restarting-gateway"
	productionMonitorExec(t, pool, `INSERT INTO request_analytics_clean_drains(node_name,drained_at,delivered_until,resumed_at)
		VALUES($1,$2,$3,$4),($1,$5,$6,$7)`, node, firstDrained, firstDelivered, firstResumed, secondDrained, secondDelivered, secondResumed)
	productionMonitorExec(t, pool, `INSERT INTO request_analytics_coverage_intervals(node_name,covered_since,covered_until)
		VALUES($1,$2,$3),($1,$4,$5),($1,$6,$7)`, node, from.Add(-time.Minute), firstDelivered, firstResumed, secondDelivered, secondResumed, completionUntil)

	check := func(label string, start time.Time, want ...string) {
		t.Helper()
		gaps, err := store.RouteReleaseTelemetryCompleteness(ctx, app.ID, start, admissionUntil, completionUntil)
		if err != nil || !slices.Equal(gaps, want) {
			t.Fatalf("%s: gaps = %v (%v), want %v", label, gaps, err, want)
		}
	}
	check("two verified restarts during admissions", from)
	check("canary began during a drain", from.Add(4*time.Minute))

	productionMonitorExec(t, pool, `UPDATE request_analytics_coverage_intervals SET covered_since=$3
		WHERE node_name=$1 AND covered_since=$2`, node, firstResumed, firstResumed.Add(time.Second))
	check("coverage starts late after the first restart", from, "telemetry_coverage_unknown")
	productionMonitorExec(t, pool, `UPDATE request_analytics_coverage_intervals SET covered_since=$2
		WHERE node_name=$1 AND covered_since=$3`, node, firstResumed, firstResumed.Add(time.Second))
	productionMonitorExec(t, pool, `INSERT INTO request_analytics_coverage_gaps(node_name,app_id,gap_from,gap_until)
		VALUES($1,$2,$3,$4)`, node, app.ID, firstResumed, secondDrained)
	check("app loss between clean drains", from, "telemetry_window_incomplete")
}

func TestRouteReleaseTelemetryCompletenessIgnoresPostDrainActivityPG(t *testing.T) {
	store, pool, ctx, _, app, _, _, _ := routeRemovalFixture(t)
	from := time.Now().UTC().Truncate(time.Minute).Add(-time.Hour)
	admissionUntil := from.Add(10 * time.Minute)
	completionUntil := admissionUntil.Add(api.CustomerRequestEnvelopeTimeout)
	drained, delivered, resumed := admissionUntil.Add(time.Minute), admissionUntil.Add(2*time.Minute), admissionUntil.Add(7*time.Minute)
	const node = "late-restart"
	productionMonitorExec(t, pool, `INSERT INTO compute_nodes(name,target_url,vpcpus,mem_mb,max_concurrency,admission_ceiling_mb,created_at)
		VALUES($1,'unix:///run/late-restart.sock',2,1024,10,512,$2)`, node, from.Add(-time.Hour))
	productionMonitorExec(t, pool, `INSERT INTO request_analytics_clean_drains(node_name,drained_at,delivered_until,resumed_at)
		VALUES($1,$2,$3,$4)`, node, drained, delivered, resumed)
	productionMonitorExec(t, pool, `INSERT INTO request_analytics_coverage_intervals(node_name,covered_since,covered_until)
		VALUES($1,$2,$3),($1,$4,$5)`, node, from.Add(-time.Minute), delivered, resumed, completionUntil)

	laterBacklog := resumed.Add(time.Minute)
	productionMonitorExec(t, pool, `INSERT INTO request_telemetry_app_gaps(node_name,app_id,last_gap_at,updated_at,pending_since,pending_count,dropped_total)
		VALUES($1,$2,$3,$3,$3,1,0)`, node, app.ID, laterBacklog)
	productionMonitorExec(t, pool, `INSERT INTO request_analytics_coverage_gaps(node_name,app_id,gap_from,gap_until)
		VALUES($1,$2,$3,$4)`, node, app.ID, laterBacklog, laterBacklog.Add(time.Minute))
	gaps, err := store.RouteReleaseTelemetryCompleteness(ctx, app.ID, from, admissionUntil, completionUntil)
	if err != nil || len(gaps) != 0 {
		t.Fatalf("post-drain activity changed the canary's evidence: gaps = %v (%v)", gaps, err)
	}

	productionMonitorExec(t, pool, `UPDATE request_telemetry_app_gaps SET pending_since=$3 WHERE node_name=$1 AND app_id=$2`,
		node, app.ID, drained)
	productionMonitorExec(t, pool, `UPDATE request_analytics_coverage_gaps SET gap_from=$3 WHERE node_name=$1 AND app_id=$2`,
		node, app.ID, drained)
	gaps, err = store.RouteReleaseTelemetryCompleteness(ctx, app.ID, from, admissionUntil, completionUntil)
	if want := []string{"telemetry_ingestion_pending", "telemetry_window_incomplete"}; err != nil || !slices.Equal(gaps, want) {
		t.Fatalf("activity before the delivery cutoff: gaps = %v (%v), want %v", gaps, err, want)
	}
}
