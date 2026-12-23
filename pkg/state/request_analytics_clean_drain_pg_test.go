package state_test

import (
	"slices"
	"testing"
	"time"
)

// A release drains a node, stops its gateway after a full delivery and starts
// a new one a minute or two later. Analytics over that release is complete;
// raw completeness still asks for unbroken coverage (ADR-20261103113952
// amendment 7).
func TestRequestAnalyticsCompletenessSpansCleanDrainsPG(t *testing.T) {
	store, pool, ctx, _, app, _, _, _ := routeRemovalFixture(t)
	until := time.Now().UTC().Truncate(time.Minute).Add(-10 * time.Minute)
	from := until.Add(-30 * time.Minute)
	drained := from.Add(10 * time.Minute)
	delivered, resumed := drained.Add(8*time.Second), drained.Add(2*time.Minute)
	started := resumed.Add(2 * time.Second)
	const node = "released-gateway"
	productionMonitorExec(t, pool, `INSERT INTO request_analytics_rollup_audit(app_id,audited_since) VALUES($1,$2)`, app.ID, from.Add(-time.Hour))
	// Raw evidence only: a gateway without analytics counting.
	productionMonitorExec(t, pool, `INSERT INTO request_analytics_coverage_intervals(node_name,covered_since,covered_until)
		VALUES($1,$2,$3),($1,$4,$5)`, node, from.Add(-time.Minute), delivered, started, until)

	check := func(label string, want ...string) {
		t.Helper()
		gaps, err := store.RequestAnalyticsCompleteness(ctx, app.ID, from, until)
		if err != nil || !slices.Equal(gaps, want) {
			t.Fatalf("%s: gaps = %v (%v), want %v", label, gaps, err, want)
		}
	}
	setStart := func(at time.Time) {
		t.Helper()
		productionMonitorExec(t, pool, `UPDATE request_analytics_coverage_intervals SET covered_since=$2 WHERE node_name=$1 AND covered_until=$3`, node, at, until)
	}
	check("stop without a recorded drain", "telemetry_coverage_unknown")

	productionMonitorExec(t, pool, `INSERT INTO request_analytics_clean_drains(node_name,drained_at,delivered_until,resumed_at)
		VALUES($1,$2,$3,$4)`, node, drained, delivered, resumed)
	check("clean drain")
	gaps, err := store.RequestTelemetryCompleteness(ctx, app.ID, from, until)
	if err != nil || !slices.Contains(gaps, "telemetry_coverage_unknown") {
		t.Fatalf("raw completeness over a drain: gaps = %v (%v), want telemetry_coverage_unknown", gaps, err)
	}

	setStart(resumed.Add(31 * time.Second))
	check("gateway started past the grace", "telemetry_coverage_unknown")
	setStart(started)

	productionMonitorExec(t, pool, `UPDATE request_analytics_coverage_intervals SET covered_until=$2 WHERE node_name=$1 AND covered_until=$3`,
		node, delivered.Add(-time.Second), delivered)
	check("coverage ends before the delivery cutoff", "telemetry_coverage_unknown")
	productionMonitorExec(t, pool, `UPDATE request_analytics_coverage_intervals SET covered_until=$2 WHERE node_name=$1 AND covered_until=$3`,
		node, delivered, delivered.Add(-time.Second))

	productionMonitorExec(t, pool, `INSERT INTO request_analytics_coverage_gaps(node_name,app_id,gap_from,gap_until)
		VALUES($1,$2,$3,$4)`, node, app.ID, started.Add(time.Minute), started.Add(2*time.Minute))
	check("app loss after the restart", "telemetry_window_incomplete")
}
