package state_test

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/state"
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
	productionMonitorExec(t, pool, `INSERT INTO request_analytics_coverage_intervals(node_name,covered_since,covered_until,clean_start)
		VALUES($1,$2,$3,false),($1,$4,$5,true)`, node, from.Add(-time.Minute), delivered, started, until)

	checkWindow := func(label string, from, until time.Time, want ...string) {
		t.Helper()
		gaps, err := store.RequestAnalyticsCompleteness(ctx, app.ID, from, until)
		if err != nil || !slices.Equal(gaps, want) {
			t.Fatalf("%s: gaps = %v (%v), want %v", label, gaps, err, want)
		}
	}
	check := func(label string, want ...string) {
		t.Helper()
		checkWindow(label, from, until, want...)
	}
	setClean := func(clean any) {
		t.Helper()
		productionMonitorExec(t, pool, `UPDATE request_analytics_coverage_intervals SET clean_start=$2 WHERE node_name=$1 AND source_kind='raw' AND covered_until=$3`, node, clean, until)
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

	// The first gateway after the resume crashed, or lost requests it could not
	// name: the coverage that begins inside the grace hides that.
	for _, unclean := range []any{false, nil} {
		setClean(unclean)
		check("coverage after an unclean start", "telemetry_coverage_unknown")
	}
	setClean(true)

	// Windows that begin or end between the resume and the first heartbeat.
	between := resumed.Add(time.Second)
	checkWindow("window begins before the first heartbeat", between, until)
	checkWindow("window ends before the first heartbeat", from, between)
	setClean(false)
	checkWindow("window begins before an unclean start", between, until, "telemetry_coverage_unknown")
	checkWindow("window ends before an unclean start", from, between, "telemetry_coverage_unknown")
	setClean(true)

	loss := func(kind string, at time.Time) {
		t.Helper()
		productionMonitorExec(t, pool, `DELETE FROM request_analytics_coverage_gaps WHERE node_name=$1`, node)
		productionMonitorExec(t, pool, `INSERT INTO request_analytics_coverage_gaps(node_name,source_kind,app_id,gap_from,gap_until)
			VALUES($1,$2,$3,$4,$5)`, node, kind, app.ID, at, at.Add(time.Second))
	}
	loss("raw", started.Add(time.Minute))
	check("app loss after the restart", "telemetry_window_incomplete")

	// A counting gateway stops counting before its last heartbeat, so raw
	// delivery proves the period; the counts it lost are still missing.
	productionMonitorExec(t, pool, `INSERT INTO request_analytics_coverage_intervals(node_name,source_kind,covered_since,covered_until,clean_start)
		VALUES($1,'analytics',$2,$3,false),($1,'analytics',$4,$5,true)`, node, from.Add(-time.Minute), delivered.Add(-5*time.Second), started, until)
	check("raw loss the new gateway counted")
	loss("analytics", delivered.Add(-2*time.Second))
	check("analytics loss just before the drain", "telemetry_window_incomplete")
	productionMonitorExec(t, pool, `UPDATE request_analytics_coverage_intervals SET covered_until=$2 WHERE node_name=$1 AND source_kind='analytics' AND covered_until<$2`, node, delivered)
	check("analytics loss with analytics proof", "telemetry_window_incomplete")
	loss("raw", delivered.Add(-2*time.Second))
	check("raw loss with analytics proof")
}

// Only the first coverage of a gateway that replaced a cleanly stopped one is
// a clean start: not a crash's successor, a boot that lost requests it cannot
// name, or a reset within one boot. The first heartbeat leaves no interval, so
// the start must survive until the second.
func TestRequestAnalyticsCoverageCleanStartPG(t *testing.T) {
	store, pool, ctx, _, _, _, _, _ := routeRemovalFixture(t)
	const node = "clean-start-gateway"
	productionMonitorExec(t, pool, `INSERT INTO compute_nodes(name,target_url,vpcpus,mem_mb,max_concurrency,admission_ceiling_mb) VALUES($1,'unix:///run/test.sock',2,1024,10,512)`, node)
	var boot string
	var seq int64
	beat := func(stop bool, lost int64) {
		t.Helper()
		seq++
		if err := store.RecordTelemetryCoverage(ctx, state.TelemetryCoverage{NodeName: node, BootID: boot, Sequence: seq, Enabled: true,
			SamplingBasisPoints: 10000, SourceAt: time.Now().UTC(), AppScoped: true, DroppedTotal: lost, UnattributedDroppedTotal: lost,
			CleanStop: stop, Analytics: &state.AnalyticsCoverage{Counting: !stop, UnattributedDroppedTotal: lost}}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	start := func(lost int64) {
		t.Helper()
		boot, seq = uuid.NewString(), 0
		beat(false, lost)
		beat(false, lost)
	}
	// A release's restart takes longer than the silence grace.
	stop := func() {
		t.Helper()
		beat(true, 0)
		productionMonitorExec(t, pool, `UPDATE request_telemetry_coverage SET clean_stop_at=clean_stop_at-interval '1 minute' WHERE node_name=$1`, node)
	}
	want := func(label string, clean bool) {
		t.Helper()
		for _, kind := range []string{"raw", "analytics"} {
			var got *bool
			if err := pool.QueryRow(ctx, `SELECT clean_start FROM request_analytics_coverage_intervals WHERE node_name=$1 AND source_kind=$2
				ORDER BY covered_since DESC LIMIT 1`, node, kind).Scan(&got); err != nil || got == nil || *got != clean {
				t.Fatalf("%s: latest %s clean_start = %v (%v), want %v", label, kind, got, err, clean)
			}
		}
	}
	start(0)
	want("first gateway of the node", false)
	stop()
	start(0)
	want("after a clean stop", true)
	beat(false, 1)
	beat(false, 1)
	want("reset within the boot", false)
	start(0)
	want("after a crash", false)
	stop()
	start(1)
	want("lost requests it cannot name", false)
}

// Rows that arrive after their minute was taken for writing are not proven by
// that minute's row: their marker stays unsettled until it is completed.
func TestRequestAnalyticsLateMarkerIsNotSettledPG(t *testing.T) {
	for _, tc := range []struct {
		name         string
		minuteBefore bool
		late         bool
		want         bool
	}{
		{"minute written afterwards", false, false, false},
		{"minute already written", true, false, true},
		{"minute being written", false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, pool, ctx, account, app, baseline, _, _ := routeRemovalFixture(t)
			at := time.Now().UTC().Truncate(time.Minute).Add(-time.Hour)
			write := func() {
				t.Helper()
				productionMonitorExec(t, pool, `INSERT INTO request_analytics_minutes(app_id,bucket_start,dimension_kind,dimension,method,status,deployment_id,account_id,requests,error_requests,cold_boots,request_time_ms,latency_max_ms,latency_hist)
					VALUES($1,$2,'route','GET /','GET',200,$3,$4,1,0,0,1,1,array_fill(0::bigint,ARRAY[45]))`, app.ID, at, baseline.ID, account.ID)
			}
			if tc.minuteBefore {
				write()
			}
			if err := store.RecordRequestAnalyticsWindow(ctx, uuid.New(), uuid.MustParse(app.ID), at, "pending", tc.late); err != nil {
				t.Fatal(err)
			}
			if !tc.minuteBefore {
				write()
			}
			gaps, err := store.RequestAnalyticsCompleteness(ctx, app.ID, at, at.Add(time.Minute))
			if err != nil || slices.Contains(gaps, "telemetry_window_incomplete") != tc.want {
				t.Fatalf("gaps = %v (%v), want incomplete %v", gaps, err, tc.want)
			}
		})
	}
}
