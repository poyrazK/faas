//go:build !no_pg

package apidserver

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func TestPGHandler_DebugRouteLatencyDiscovery(t *testing.T) {
	e := setupPGHandler(t, api.PlanPro)
	ctx := t.Context()
	app := seedPGApp(t, e, "latency-discovery")
	create := func() state.Deployment {
		t.Helper()
		release, err := e.store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage,
			ImageDigest: "sha256:" + uuid.NewString(), TrafficPercent: 100})
		if err != nil {
			t.Fatal(err)
		}
		return release
	}
	baseline, current := create(), create()
	if err := e.store.MarkDeploymentLive(ctx, current.ID); err != nil {
		t.Fatal(err)
	}
	end := api.DebugRouteRecoveryWindowEnd(time.Now())
	start := end.Add(-api.AppHealthMetricsWindow)
	if _, err := e.pool.Exec(ctx, `UPDATE deployments SET rollout_completed_at=$2 WHERE id=$1`, current.ID, start.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `
		INSERT INTO request_analytics_coverage_intervals (node_name, covered_since, covered_until)
		SELECT node_name, $1, $2 FROM (
			SELECT 'latency-discovery-fixture' AS node_name
			UNION SELECT name FROM compute_nodes WHERE active
		) AS nodes`, end.Add(-30*time.Minute), end); err != nil {
		t.Fatal(err)
	}
	insert := func(release state.Deployment, at time.Time, selector api.DebugRouteSelector, count, latency, status int32, cold ...bool) {
		t.Helper()
		err := e.store.InsertRequestTelemetry(ctx, sqlc.InsertRequestTelemetryParams{
			AccountID: state.NewPgtypeUUID(uuid.MustParse(e.acct.ID)), AppID: state.NewPgtypeUUID(uuid.MustParse(app.ID)),
			DeploymentID: state.NewPgtypeUUID(uuid.MustParse(release.ID)), Route: selector.Method + " " + selector.Path,
			Method: selector.Method, Count: count, LatencyMs: latency, Status: status, ReceivedAt: state.NewPgtypeTime(at), ColdBoot: len(cold) > 0 && cold[0],
			UaFamily: "__unknown__", ReferrerHost: "__none__", Country: "__unknown__",
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	chosen := api.DebugRouteSelector{Method: "POST", Path: "/checkout"}
	other := api.DebugRouteSelector{Method: "POST", Path: "/quote"}
	stable := api.DebugRouteSelector{Method: "GET", Path: "/quote"}
	startupMix := api.DebugRouteSelector{Method: "GET", Path: "/inventory"}
	zeroRouteP95 := api.DebugRouteSelector{Method: "GET", Path: "/fast-route"}
	startupAlternative := api.DebugRouteSelector{Method: "GET", Path: "/startup-alternative"}
	sparseCold := api.DebugRouteSelector{Method: "GET", Path: "/sparse-cold"}
	startupTail := api.DebugRouteSelector{Method: "GET", Path: "/startup-tail"}
	lowVolume := api.DebugRouteSelector{Method: "GET", Path: "/low-volume"}
	sparse := api.DebugRouteSelector{Method: "GET", Path: "/sparse"}
	insert(current, start.Add(-time.Minute), chosen, 112, 180, 200)
	insert(current, start.Add(time.Minute), chosen, 120, 1200, 200)
	insert(current, start.Add(2*time.Minute), chosen, 1, 1400, 200)
	insert(current, start.Add(2*time.Minute+time.Second), chosen, 1, 90, 200, true)
	insert(current, start.Add(2*time.Minute+3*time.Second), chosen, 1, 1300, 200, true)
	insert(current, start.Add(2*time.Minute+2*time.Second), chosen, 1, 180, 200)
	insert(current, start.Add(3*time.Minute), chosen, 1, 1600, 503)
	insert(current, end, chosen, 1000, 10000, 200)
	insert(current, start.Add(-time.Minute), other, 120, 20, 200)
	insert(current, start.Add(time.Minute), other, 120, 500, 200)
	insert(current, start.Add(2*time.Minute), other, 1, 5000, 200)
	insert(current, start.Add(-6*time.Minute), stable, 108, 180, 200)
	insert(current, start.Add(-time.Minute), stable, 108, 180, 200)
	insert(current, start.Add(time.Minute), stable, 112, 216, 200)
	insert(current, start.Add(-time.Minute), startupMix, 9700, 170, 200)
	insert(current, start.Add(-time.Minute), startupMix, 300, 1180, 200, true)
	insert(current, start.Add(time.Minute), startupMix, 8800, 175, 200)
	insert(current, start.Add(time.Minute), startupMix, 1000, 980, 200, true)
	insert(current, start.Add(2*time.Minute), startupMix, 200, 1195, 200, true)
	insert(current, start.Add(time.Minute), startupTail, 120, 175, 200)
	insert(current, start.Add(time.Minute), startupTail, 1, 220, 200)
	insert(current, start.Add(time.Minute), startupTail, 120, 1500, 200, true)
	insert(current, start.Add(time.Minute), startupTail, 1, 1600, 200, true)
	insert(current, start.Add(time.Minute), startupTail, 1, 1700, 200, true)
	insert(current, start.Add(time.Minute), startupTail, 1, 1390, 200, true)
	insert(current, start.Add(time.Minute), startupTail, 1, 1495, 200, true)
	insert(current, start.Add(time.Minute), lowVolume, 6, 1100, 200, true)
	insert(current, start.Add(time.Minute), lowVolume, 1, 1100, 200, true)
	grouped := api.DebugRouteSelector{Method: "POST", Path: "/grouped"}
	insert(current, start.Add(time.Minute), grouped, 130, 1700, 200)
	insert(current, start.Add(-time.Minute), sparse, 12, 50, 200)
	insert(current, start.Add(time.Minute), sparse, 120, 6500, 200)
	if _, err := e.pool.Exec(ctx, `UPDATE request_telemetry SET wake_id='fixture-wake'
		WHERE app_id=$1::text::uuid AND cold_boot AND (latency_ms=90 OR route='GET /inventory'
		    OR (route='GET /startup-tail' AND latency_ms IN (1390,1600)))`, app.ID); err != nil {
		t.Fatal(err)
	}

	const endpoint = "/v1/apps/latency-discovery/debug/requests/route-discovery?"
	readAt := func(until time.Time, selector *api.DebugRouteSelector, group string) api.DebugRouteDiscovery {
		t.Helper()
		params := url.Values{"until": {until.Format(time.RFC3339)}, "signal": {"latency"}}
		if selector != nil {
			params.Set("method", selector.Method)
			params.Set("path", selector.Path)
		}
		if group != "" {
			params.Set("startup_group", group)
		}
		rec := e.do(t, http.MethodGet, endpoint+params.Encode(), nil, nil)
		var out api.DebugRouteDiscovery
		if err := json.Unmarshal(rec.Body.Bytes(), &out); rec.Code != http.StatusOK || err != nil {
			t.Fatalf("latency discovery failed: %d %v %s", rec.Code, err, rec.Body)
		}
		return out
	}
	read := func(selector *api.DebugRouteSelector) api.DebugRouteDiscovery {
		return readAt(end, selector, "")
	}
	if out := readAt(start, nil, "cold-start"); out.StartupGroup != "cold-start" || out.Coverage != "observed_only" ||
		out.Latency != nil || out.Reason != "latency_samples_insufficient" {
		t.Fatalf("cold-start discovery used warm requests to satisfy the minimum: %+v", out)
	}
	if out := readAt(end, nil, "cold-start"); out.StartupGroup != "cold-start" || out.Coverage != "observed_only" ||
		out.Latency != nil || out.Reason != "no_latency_regression" {
		t.Fatalf("cold-start discovery used the aggregate regression to select a route: %+v", out)
	}
	insert(current, start.Add(-time.Minute), zeroRouteP95, 9699, 0, 200)
	insert(current, start.Add(-time.Minute), zeroRouteP95, 1, 900, 200)
	insert(current, start.Add(-time.Minute), zeroRouteP95, 297, 900, 200, true)
	insert(current, start.Add(-time.Minute), zeroRouteP95, 1, 895, 200, true)
	insert(current, start.Add(-time.Minute), zeroRouteP95, 1, 905, 200, true)
	insert(current, start.Add(-time.Minute), zeroRouteP95, 1, 910, 200, true)
	insert(current, start.Add(time.Minute), zeroRouteP95, 9799, 0, 200)
	insert(current, start.Add(2*time.Minute), zeroRouteP95, 1, 7000, 200)
	insert(current, start.Add(time.Minute), zeroRouteP95, 197, 1400, 200, true)
	insert(current, start.Add(2*time.Minute), zeroRouteP95, 1, 1600, 200, true)
	insert(current, start.Add(2*time.Minute+time.Second), zeroRouteP95, 1, 1700, 200, true)
	insert(current, start.Add(2*time.Minute+2*time.Second), zeroRouteP95, 1, 1100, 200, true)
	if _, err := e.pool.Exec(ctx, `UPDATE request_telemetry SET wake_id='fixture-wake'
		WHERE app_id=$1::text::uuid AND route='GET /fast-route' AND cold_boot AND latency_ms IN (905,910,1600)`, app.ID); err != nil {
		t.Fatal(err)
	}
	insert(current, start.Add(-time.Minute), startupAlternative, 9700, 185, 200)
	insert(current, start.Add(-time.Minute), startupAlternative, 300, 100, 200, true)
	insert(current, start.Add(time.Minute), startupAlternative, 9798, 185, 200)
	insert(current, start.Add(2*time.Minute), startupAlternative, 1, 300, 200)
	insert(current, start.Add(2*time.Minute+time.Second), startupAlternative, 1, 0, 200)
	insert(current, start.Add(time.Minute), startupAlternative, 199, 575, 200, true)
	insert(current, start.Add(2*time.Minute), startupAlternative, 1, 700, 200, true)
	insert(current, start.Add(-time.Minute), sparseCold, 9901, 185, 200)
	insert(current, start.Add(-time.Minute), sparseCold, 99, 100, 200, true)
	insert(current, start.Add(time.Minute), sparseCold, 9800, 185, 200)
	insert(current, start.Add(time.Minute), sparseCold, 200, 9000, 200, true)
	if out := readAt(end, nil, "cold-start"); out.StartupGroup != "cold-start" || out.Latency == nil ||
		out.Latency.Route != zeroRouteP95 || out.Latency.Baseline.P95MS != 0 || out.Latency.Current.P95MS != 0 ||
		out.Latency.Baseline.RequestCount != 10000 || out.Latency.Current.RequestCount != 10000 {
		t.Fatalf("did not select the largest eligible absolute cold-start increase with route-wide context: %+v %+v", out, out.Latency)
	}
	for _, route := range []*api.DebugRouteSelector{nil, &zeroRouteP95} {
		out := readAt(end, route, "cold-start")
		finding := out.Latency
		if out.StartupGroup != "cold-start" || finding == nil || finding.Sample == nil || finding.Sample.LatencyMS != 1600 ||
			finding.FasterSample == nil || finding.FasterSample.LatencyMS != 1100 || finding.Current.P95MS != 0 ||
			finding.ColdStartSample == nil || finding.Sample.RequestID != finding.ColdStartSample.RequestID {
			t.Fatalf("cold-start discovery did not pair group requests around group p95: %+v %+v", out, finding)
		}
		if sample := finding.BaselineSample; sample == nil || sample.LatencyMS != 905 || sample.DeploymentID != current.ID ||
			!sample.ReceivedAt.Equal(start.Add(-time.Minute)) {
			t.Fatalf("did not choose the nearest individual cold-start baseline request: %+v", sample)
		}
	}
	if out := readAt(end, &startupAlternative, "warm"); out.StartupGroup != "warm" || out.Latency == nil ||
		out.Latency.Sample == nil || out.Latency.Sample.LatencyMS != 300 ||
		out.Latency.FasterSample == nil || out.Latency.FasterSample.LatencyMS != 0 {
		t.Fatalf("warm comparison did not use warm requests, including measured zero latency: %+v %+v", out, out.Latency)
	}
	if out := read(&zeroRouteP95); out.Latency == nil || out.Latency.Sample == nil || out.Latency.Sample.LatencyMS != 7000 || out.Latency.BaselineSample != nil {
		t.Fatalf("route-wide comparison did not retain the slowest eligible request: %+v %+v", out, out.Latency)
	}
	if out := readAt(end, nil, "warm"); out.StartupGroup != "warm" || out.Latency == nil || out.Latency.Route != chosen {
		t.Fatalf("warm discovery selected a route using cold-start requests: %+v %+v", out, out.Latency)
	}
	adjacent := read(nil)
	f := adjacent.Latency
	if adjacent.Coverage != "observed_only" || f == nil || f.Route != chosen || f.BaselineBasis != "preceding_window" ||
		f.Baseline.P95MS != 180 || f.Current.P95MS != 1200 || f.Baseline.RequestCount != 112 || f.Current.RequestCount != 125 ||
		f.Baseline.DeploymentID != current.ID || !f.Baseline.WindowEnd.Equal(start) ||
		f.Sample == nil || f.Sample.Status != 200 || f.Sample.LatencyMS != 1400 || f.Sample.RequestID == "" ||
		f.FasterSample == nil || f.FasterSample.Status != 200 || f.FasterSample.LatencyMS != 180 ||
		f.FasterSample.DeploymentID != current.ID || !f.FasterSample.ReceivedAt.Equal(start.Add(2*time.Minute+2*time.Second)) {
		t.Fatalf("wrong adjacent latency finding: %+v %+v", adjacent, f)
	}
	if sample := f.ColdStartSample; sample == nil || sample.RequestID == f.Sample.RequestID || sample.DeploymentID != current.ID ||
		sample.LatencyMS != 90 || !sample.ReceivedAt.Equal(start.Add(2*time.Minute+time.Second)) {
		t.Fatalf("cold-start sample did not select the retained row with a wake: %+v", sample)
	}
	wakeRequest := e.do(t, http.MethodGet, "/v1/apps/latency-discovery/debug/requests/"+f.ColdStartSample.RequestID+"/evidence", nil, nil)
	var wakeEvidence api.DebugRequestEvidenceResponse
	if err := json.Unmarshal(wakeRequest.Body.Bytes(), &wakeEvidence); wakeRequest.Code != http.StatusOK || err != nil ||
		!wakeEvidence.Request.ColdBoot || wakeEvidence.Request.WakeID != "fixture-wake" || wakeEvidence.Request.Count != 1 {
		t.Fatalf("cold-start sample did not resolve to its recorded wake: %d %v %s", wakeRequest.Code, err, wakeRequest.Body)
	}
	if startup := f.StartupBreakdown; startup == nil || startup.Warm.Baseline.RequestCount != 112 || startup.Warm.Current.RequestCount != 123 ||
		startup.ColdStart.Baseline.RequestCount != 0 || startup.ColdStart.Current.RequestCount != 2 ||
		startup.ColdStart.Baseline.P95MS != nil || startup.ColdStart.Current.P95MS != nil {
		t.Fatalf("zero and sparse cold-start windows did not preserve counts: %+v", startup)
	}
	mixed := read(&startupMix).Latency
	if mixed == nil || mixed.StartupBreakdown == nil || mixed.ColdStartSample != nil || mixed.Baseline.P95MS != 170 || mixed.Current.P95MS != 980 {
		t.Fatalf("wrong aggregate p95 for the changing startup mix: %+v", mixed)
	}
	for _, side := range []struct {
		window api.DebugRouteLatencyCohortWindow
		count  int64
		p95    int
	}{
		{mixed.StartupBreakdown.Warm.Baseline, 9700, 170},
		{mixed.StartupBreakdown.Warm.Current, 8800, 175},
		{mixed.StartupBreakdown.ColdStart.Baseline, 300, 1180},
		{mixed.StartupBreakdown.ColdStart.Current, 1200, 1195},
	} {
		if side.window.RequestCount != side.count || side.window.P95MS == nil || *side.window.P95MS != side.p95 {
			t.Fatalf("wrong route startup cohort window: %+v, want %d requests and p95 %d", side.window, side.count, side.p95)
		}
	}
	if out := read(&other); out.Latency == nil || out.Latency.Route != other ||
		out.Latency.Baseline.P95MS != 20 || out.Latency.Current.P95MS != 500 || out.Latency.Current.RequestCount != 121 ||
		out.Latency.Sample == nil || out.Latency.Sample.LatencyMS != 5000 || out.Latency.FasterSample != nil {
		t.Fatalf("exact comparison used another route: %+v %+v", out, out.Latency)
	}
	if out := read(&stable); out.Latency == nil || out.Latency.Route != stable || out.Reason != "" ||
		out.Latency.Baseline.P95MS != 180 || out.Latency.Current.P95MS != 216 || out.Latency.Current.RequestCount != 112 {
		t.Fatalf("comparison within the baseline range did not return its measured windows: %+v %+v", out, out.Latency)
	}
	if out := read(&zeroRouteP95); out.Latency == nil || out.Latency.Route != zeroRouteP95 || out.Reason != "" ||
		out.Latency.Baseline.P95MS != 0 || out.Latency.Current.P95MS != 0 || out.Latency.StartupBreakdown == nil ||
		out.Latency.StartupBreakdown.ColdStart.Baseline.P95MS == nil || *out.Latency.StartupBreakdown.ColdStart.Baseline.P95MS != 900 ||
		out.Latency.StartupBreakdown.ColdStart.Current.P95MS == nil || *out.Latency.StartupBreakdown.ColdStart.Current.P95MS != 1400 {
		t.Fatalf("exact comparison lost cold-start measurements on a zero route-wide p95: %+v %+v", out, out.Latency)
	}
	if out := read(&sparse); out.Latency != nil || out.Reason != "latency_samples_insufficient" {
		t.Fatalf("sparse route borrowed other requests or produced a comparison: %+v", out)
	}
	if rec := e.do(t, http.MethodGet, endpoint+url.Values{"until": {end.Format(time.RFC3339)}, "signal": {"latency"}, "path": {"/quote"}}.Encode(), nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("route comparison accepted a missing method: %d %s", rec.Code, rec.Body)
	}
	measureWindow := func(selector api.DebugRouteSelector, group, minutes string) api.DebugRouteRecoveryEvidence {
		t.Helper()
		q := url.Values{"signal": {"latency"}, "method": {selector.Method}, "path": {selector.Path}, "until": {end.Format(time.RFC3339)}}
		if group != "" {
			q.Set("startup_group", group)
		}
		if minutes != "" {
			q.Set("window_minutes", minutes)
		}
		rec := e.do(t, http.MethodGet, "/v1/apps/latency-discovery/debug/requests/route-recovery?"+q.Encode(), nil, nil)
		var out api.DebugRouteRecoveryEvidence
		if err := json.Unmarshal(rec.Body.Bytes(), &out); rec.Code != http.StatusOK || err != nil {
			t.Fatalf("latency measurement failed: %d %v %s", rec.Code, err, rec.Body)
		}
		return out
	}
	measureForGroup := func(selector api.DebugRouteSelector, group string) api.DebugRouteRecoveryEvidence {
		t.Helper()
		return measureWindow(selector, group, "")
	}
	measure := func(selector api.DebugRouteSelector) api.DebugRouteRecoveryEvidence {
		t.Helper()
		return measureForGroup(selector, "")
	}
	if out := measure(chosen); out.Route != chosen || out.Coverage != "observed_only" || out.Latency == nil ||
		*out.Latency != f.Current || out.RequestCount != 125 || out.ServerErrors != 1 ||
		out.LatencySample == nil || *out.LatencySample != *f.Sample {
		t.Fatalf("exact-route p95 differs from discovery: %+v %+v", out, out.Latency)
	}
	if out := measure(startupMix); out.Latency == nil || out.StartupBreakdown == nil || out.Latency.RequestCount != 10000 ||
		out.StartupBreakdown.Warm.RequestCount != 8800 || out.StartupBreakdown.Warm.P95MS == nil || *out.StartupBreakdown.Warm.P95MS != 175 ||
		out.StartupBreakdown.ColdStart.RequestCount != 1200 || out.StartupBreakdown.ColdStart.P95MS == nil || *out.StartupBreakdown.ColdStart.P95MS != 1195 {
		t.Fatalf("post-change startup cohorts differ from discovery: %+v %+v", out, out.StartupBreakdown)
	}
	if out := measure(lowVolume); out.Latency == nil || out.StartupBreakdown == nil || out.StartupBreakdown.Warm.RequestCount != 0 ||
		out.StartupBreakdown.ColdStart.RequestCount != 7 || out.StartupBreakdown.ColdStart.P95MS != nil ||
		out.StartupSamples == nil || *out.StartupSamples != (api.DebugRouteLatencyStartupSamples{}) {
		t.Fatalf("sparse comparison window lost startup counts: %+v %+v", out, out.StartupBreakdown)
	}
	if out := measure(startupTail); out.StartupGroup != "" || out.StartupComparisonSample != nil || out.StartupSamples == nil ||
		out.StartupSamples.Warm == nil || out.StartupSamples.Warm.LatencyMS != 220 ||
		out.StartupSamples.ColdStart == nil || out.StartupSamples.ColdStart.LatencyMS != 1600 ||
		out.LatencySample == nil || out.LatencySample.LatencyMS != 1700 {
		t.Fatalf("startup samples did not use each group's p95 and recorded wake: %+v %+v", out, out.StartupSamples)
	}
	if out := measureForGroup(startupTail, "cold-start"); out.StartupGroup != "cold-start" ||
		out.StartupComparisonSample == nil || out.StartupComparisonSample.DeploymentID != current.ID ||
		out.StartupComparisonSample.LatencyMS != 1495 || out.StartupComparisonSample.Status != http.StatusOK ||
		out.StartupSamples == nil || out.StartupSamples.ColdStart == nil || out.StartupSamples.ColdStart.LatencyMS != 1600 {
		t.Fatalf("selected cold-start request did not use the retained sample nearest p95: %+v", out)
	}
	if out := measureForGroup(startupTail, "warm"); out.StartupGroup != "warm" ||
		out.StartupComparisonSample == nil || out.StartupComparisonSample.LatencyMS != 220 {
		t.Fatalf("warm comparison picked a different startup group or weighted row: %+v", out)
	}
	if out := measureForGroup(lowVolume, "cold-start"); out.StartupGroup != "cold-start" || out.StartupComparisonSample != nil {
		t.Fatalf("sparse startup group yielded a comparison sample: %+v", out)
	}
	for _, pair := range [][2]string{{"latency", "invalid"}, {"errors", "cold-start"}} {
		q := url.Values{"signal": {pair[0]}, "startup_group": {pair[1]}, "method": {"GET"}, "path": {"/startup-tail"}, "until": {end.Format(time.RFC3339)}}
		if rec := e.do(t, http.MethodGet, "/v1/apps/latency-discovery/debug/requests/route-recovery?"+q.Encode(), nil, nil); rec.Code != http.StatusBadRequest {
			t.Fatalf("recovery accepted invalid group selection %v: %d %s", pair, rec.Code, rec.Body)
		}
	}
	if out := measure(grouped); out.Latency == nil || out.Latency.P95MS != 1700 || out.Latency.RequestCount != 130 || out.LatencySample != nil {
		t.Fatalf("aggregate rows yielded a request handoff: %+v %+v", out, out.Latency)
	}
	if out := measure(api.DebugRouteSelector{Method: "POST", Path: "/quiet"}); out.Coverage != "observed_only" ||
		out.Latency == nil || out.Latency.DeploymentID != current.ID || out.Latency.RequestCount != 0 || out.Latency.P95MS != 0 ||
		out.StartupBreakdown == nil || out.StartupBreakdown.Warm.RequestCount != 0 || out.StartupBreakdown.ColdStart.RequestCount != 0 {
		t.Fatalf("empty route window did not retain observed coverage: %+v %+v", out, out.Latency)
	}
	request := e.do(t, http.MethodGet, "/v1/apps/latency-discovery/debug/requests/"+f.Sample.RequestID+"/evidence", nil, nil)
	var evidence api.DebugRequestEvidenceResponse
	if err := json.Unmarshal(request.Body.Bytes(), &evidence); request.Code != http.StatusOK || err != nil ||
		evidence.Request.Route != "POST /checkout" || evidence.Request.LatencyMS != 1400 || evidence.Request.Status != 200 || evidence.Request.Count != 1 {
		t.Fatalf("slow example did not resolve to the selected request: %d %v %s", request.Code, err, request.Body)
	}
	assertUnconfirmedLatency := func() {
		t.Helper()
		for _, out := range []api.DebugRouteDiscovery{read(nil), read(&chosen), readAt(end, nil, "cold-start")} {
			if out.Reason != "serving_period_unconfirmed" || out.Coverage != "unavailable" || out.Latency != nil {
				t.Fatalf("latency discovery used an unconfirmed serving period: %+v", out)
			}
		}
	}
	withdrawing := create()
	handoff, err := json.Marshal(state.ServiceRolloutHandoff{
		Action: state.ServiceRolloutActionAbort, Phase: state.ServiceRolloutPhaseRouting,
		PredecessorDeploymentID: current.ID, MissingGateways: []string{"pending-gateway"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE deployments SET status='live', rollout_state='rolling_out',
		traffic_percent=0, service_rollout_handoff=$2 WHERE id=$1`, withdrawing.ID, handoff); err != nil {
		t.Fatal(err)
	}
	assertUnconfirmedLatency()
	if _, err := e.pool.Exec(ctx, `UPDATE deployments SET status='failed' WHERE id=$1`, withdrawing.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE deployments SET promoted_at=$2, rollout_completed_at=$3 WHERE id=$1`,
		current.ID, start.Add(2*time.Minute), start.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	assertUnconfirmedLatency()

	quietStartup := api.DebugRouteSelector{Method: "GET", Path: "/quiet-startup"}
	extendedStart := end.Add(-15 * time.Minute)
	insert(current, start, quietStartup, 120, 180, http.StatusOK)
	insert(current, start, quietStartup, 25, 50, http.StatusOK, true)
	insert(current, end.Add(-10*time.Minute), quietStartup, 50, 950, http.StatusOK, true)
	insert(current, extendedStart, quietStartup, 26, 950, http.StatusOK, true)
	insert(current, extendedStart.Add(time.Second), quietStartup, 1, 900, http.StatusOK, true)
	insert(current, extendedStart, quietStartup, 5, 2000, http.StatusOK, true)
	insert(current, extendedStart.Add(-time.Microsecond), quietStartup, 50, 5000, http.StatusOK, true)
	insert(current, end, quietStartup, 50, 5000, http.StatusOK, true)
	if _, err := e.pool.Exec(ctx, `UPDATE deployments SET rollout_state='complete', rollout_completed_at=$2, promoted_at=$2 WHERE id=$1`,
		current.ID, extendedStart); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		minutes  string
		requests int64
	}{
		{minutes: "5", requests: 25},
		{minutes: "10", requests: 75},
	} {
		out := measureWindow(quietStartup, "cold-start", tc.minutes)
		if out.Coverage != "observed_only" || out.Latency == nil || out.Latency.RequestCount < 100 || out.StartupBreakdown == nil ||
			out.StartupBreakdown.ColdStart.RequestCount != tc.requests || out.StartupBreakdown.ColdStart.P95MS != nil {
			t.Fatalf("window %sm treated route volume as comparable cold starts: %+v %+v", tc.minutes, out, out.StartupBreakdown)
		}
	}
	if out := measureWindow(quietStartup, "cold-start", "15"); out.Coverage != "observed_only" || out.Latency == nil ||
		out.Latency.RequestCount != 227 || out.Latency.P95MS != 950 || !out.WindowStart.Equal(extendedStart) || !out.Latency.WindowStart.Equal(extendedStart) ||
		out.StartupBreakdown == nil || out.StartupBreakdown.ColdStart.RequestCount != 107 || out.StartupBreakdown.ColdStart.P95MS == nil ||
		*out.StartupBreakdown.ColdStart.P95MS != 950 || out.StartupComparisonSample == nil || out.StartupComparisonSample.LatencyMS != 900 ||
		!out.StartupComparisonSample.ReceivedAt.Equal(extendedStart.Add(time.Second)) {
		t.Fatalf("extended latency lost its weighted p95, exact interval, or retained startup sample: %+v %+v", out, out.StartupBreakdown)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE deployments SET promoted_at=$2 WHERE id=$1`, current.ID, extendedStart.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if out := measureWindow(quietStartup, "cold-start", "15"); out.Coverage != "unavailable" ||
		out.Reason != "serving_period_unconfirmed" || out.Latency != nil || out.StartupComparisonSample != nil {
		t.Fatalf("extended latency crossed the serving period: %+v", out)
	}

	// Keep the rollout baseline ahead of the current release's extended fixture.
	rolloutStart, rolloutEnd := extendedStart.Add(-2*time.Minute), end.Add(-8*time.Minute)
	if _, err := e.pool.Exec(ctx, `UPDATE deployments SET rollout_state='complete', rollout_started_at=$2,
		rollout_completed_at=$3, promoted_at=$3 WHERE id=$1`, current.ID, rolloutStart, rolloutEnd); err != nil {
		t.Fatal(err)
	}
	insert(baseline, rolloutStart.Add(-time.Minute), chosen, 150, 180, 200)
	rolled := read(nil)
	if f := rolled.Latency; f == nil || f.BaselineBasis != "before_rollout" || f.Baseline.DeploymentID != baseline.ID ||
		f.Current.DeploymentID != current.ID || !f.Baseline.WindowEnd.Equal(rolloutStart) || f.Baseline.RequestCount != 150 {
		t.Fatalf("wrong before-rollout finding: %+v", f)
	}
	if out := read(&chosen); out.Latency == nil || out.Latency.BaselineBasis != "before_rollout" || out.Latency.Baseline.DeploymentID != baseline.ID {
		t.Fatalf("exact route comparison did not use the recorded rollout: %+v %+v", out, out.Latency)
	}
	insert(baseline, start.Add(time.Minute), chosen, 1, 180, 200)
	if out := read(nil); out.Latency != nil || out.Reason != "split_traffic" {
		t.Fatalf("split traffic yielded a latency result: %+v", out)
	}
	if out := read(&chosen); out.Latency != nil || out.Reason != "split_traffic" {
		t.Fatalf("split traffic yielded an exact latency comparison: %+v", out)
	}
	if out := measureForGroup(chosen, "warm"); out.Latency != nil || out.LatencySample != nil || out.StartupBreakdown != nil ||
		out.StartupGroup != "" || out.StartupComparisonSample != nil || out.Reason != "split_traffic" {
		t.Fatalf("split traffic yielded a post-change latency measurement: %+v", out)
	}
}

func TestPGHandler_DebugRouteRecovery(t *testing.T) {
	e := setupPGHandler(t, api.PlanPro)
	ctx := t.Context()
	app := seedPGApp(t, e, "route-recovery")
	createRelease := func() state.Deployment {
		t.Helper()
		d, err := e.store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage,
			ImageDigest: "sha256:" + uuid.NewString(), TrafficPercent: 100})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	serving, other := createRelease(), createRelease()
	if err := e.store.MarkDeploymentLive(ctx, serving.ID); err != nil {
		t.Fatal(err)
	}
	until := api.DebugRouteRecoveryWindowEnd(time.Now())
	start := until.Add(-api.AppHealthMetricsWindow)
	// The migrations seed a local compute node that can overlap the test window.
	if _, err := e.pool.Exec(ctx, `
		INSERT INTO request_analytics_coverage_intervals (node_name, covered_since, covered_until)
		SELECT node_name, $1, $2 FROM (
			SELECT 'route-recovery-fixture' AS node_name
			UNION SELECT name FROM compute_nodes WHERE active
		) AS nodes`, start.Add(-30*time.Minute), until); err != nil {
		t.Fatal(err)
	}
	insert := func(d state.Deployment, method, route string, status, count int32, at time.Time, pinned, refusal bool, cold ...bool) {
		t.Helper()
		if err := e.store.InsertRequestTelemetry(ctx, sqlc.InsertRequestTelemetryParams{
			AccountID: state.NewPgtypeUUID(uuid.MustParse(e.acct.ID)), AppID: state.NewPgtypeUUID(uuid.MustParse(app.ID)),
			DeploymentID: state.NewPgtypeUUID(uuid.MustParse(d.ID)), Route: route, Method: method, Status: status, Count: count,
			ReceivedAt: state.NewPgtypeTime(at), DeploymentPinned: pinned, PlatformRefusal: refusal, ColdBoot: len(cold) > 0 && cold[0],
			UaFamily: "__unknown__", ReferrerHost: "__none__", Country: "__unknown__",
		}); err != nil {
			t.Fatal(err)
		}
	}
	insert(serving, "POST", "POST /checkout", 200, 80, start, false, false)
	insert(serving, "POST", "POST /checkout", 503, 7, start.Add(time.Minute), false, false)
	insert(serving, "POST", "POST /checkout", 500, 99, until, false, false)
	insert(serving, "POST", "POST /checkout", 500, 99, start.Add(-time.Second), false, false)
	insert(serving, "GET", "GET /checkout", 503, 99, start, false, false)
	insert(serving, "GET", "__route_other__", 503, 99, start, false, false)
	insert(serving, "POST", "POST /checkout/other", 503, 99, start, false, false)
	insert(other, "POST", "POST /checkout", 503, 99, start, false, false)
	insert(serving, "POST", "POST /checkout", 503, 99, start, true, false)
	insert(serving, "POST", "POST /checkout", 503, 99, start, false, true)
	insert(serving, "PATCH", "PATCH /sparse", 200, 24, start, false, false)
	insert(serving, "PATCH", "PATCH /sparse", 503, 1, start, false, false)
	insert(serving, "PUT", "PUT /busy", 200, 2000, start, false, false)
	insert(serving, "PUT", "PUT /busy", 503, 50, start, false, false)

	params := url.Values{"method": {"POST"}, "path": {"/checkout"}, "until": {until.Format(time.RFC3339)}}
	const endpoint = "/v1/apps/route-recovery/debug/requests/route-recovery?"
	read := func() api.DebugRouteRecoveryEvidence {
		t.Helper()
		rec := e.do(t, http.MethodGet, endpoint+params.Encode(), nil, nil)
		var out api.DebugRouteRecoveryEvidence
		if err := json.Unmarshal(rec.Body.Bytes(), &out); rec.Code != http.StatusOK || err != nil {
			t.Fatalf("read route recovery: %d %v %s", rec.Code, err, rec.Body)
		}
		return out
	}
	discover := func() api.DebugRouteDiscovery {
		t.Helper()
		rec := e.do(t, http.MethodGet, "/v1/apps/route-recovery/debug/requests/route-discovery?"+url.Values{"until": {until.Format(time.RFC3339)}}.Encode(), nil, nil)
		var out api.DebugRouteDiscovery
		if err := json.Unmarshal(rec.Body.Bytes(), &out); rec.Code != http.StatusOK || err != nil {
			t.Fatalf("read route discovery: %d %v %s", rec.Code, err, rec.Body)
		}
		return out
	}
	if _, err := e.pool.Exec(ctx, `UPDATE deployments SET rollout_completed_at=$2 WHERE id=$1`, serving.ID, start.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if out := read(); out.Reason != "serving_period_unconfirmed" || out.Coverage != "unavailable" || out.RequestCount != 0 {
		t.Fatalf("route recovery used a partial window across an ordinary rollout: %+v", out)
	}
	if out := discover(); out.Reason != "serving_period_unconfirmed" || out.Coverage != "unavailable" || len(out.Findings) != 0 {
		t.Fatalf("route discovery used a partial window across an ordinary rollout: %+v", out)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE deployments SET rollout_completed_at=$2 WHERE id=$1`, serving.ID, start); err != nil {
		t.Fatal(err)
	}
	evidence := read()
	if evidence.AppID != app.ID || evidence.Scope != api.DefaultEnvScope || evidence.Coverage != "observed_only" ||
		evidence.RequestCount != 87 || evidence.ServerErrors != 7 || evidence.Example == nil || evidence.Example.Status != 503 ||
		evidence.Example.DeploymentID != serving.ID || !evidence.Example.ReceivedAt.Equal(start.Add(time.Minute)) || len(evidence.FailureSamples) != 0 {
		t.Fatalf("incorrect scoped counts or request example: %+v", evidence)
	}
	if rec := e.do(t, http.MethodGet, "/v1/apps/route-recovery/debug/requests/"+evidence.Example.RequestID+"/evidence", nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("example did not resolve: %d %s", rec.Code, rec.Body)
	}
	found := discover()
	want := []api.DebugRouteFinding{
		{Route: api.DebugRouteSelector{Method: "POST", Path: "/checkout/other"}, RequestCount: 99, ServerErrors: 99, Reason: "http_5xx_threshold_met"},
		{Route: api.DebugRouteSelector{Method: "POST", Path: "/checkout"}, RequestCount: 87, ServerErrors: 7, Reason: "http_5xx_threshold_met"},
		{Route: api.DebugRouteSelector{Method: "GET", Path: "/checkout"}, RequestCount: 99, ServerErrors: 99, Reason: "route_attribution_incomplete"},
		{Route: api.DebugRouteSelector{Method: "PATCH", Path: "/sparse"}, RequestCount: 25, ServerErrors: 1, Reason: "insufficient_traffic"},
	}
	if found.Coverage != "observed_only" || !found.AttributionIncomplete || found.Truncated || len(found.Findings) != len(want) {
		t.Fatalf("unexpected route discovery: %+v", found)
	}
	for i, row := range found.Findings {
		if row != want[i] {
			t.Fatalf("discovery row %d = %+v, want %+v", i, row, want[i])
		}
	}
	for i := 0; i < api.DebugRouteFailureSampleLimit+2; i++ {
		insert(serving, "POST", "POST /checkout", 504, 1, start.Add(time.Duration(i+1)*time.Second), false, false)
	}
	insert(serving, "POST", "POST /checkout", 503, 1, until, false, false)
	insert(serving, "POST", "POST /checkout", 503, 1, until.Add(-time.Second), true, false)
	insert(serving, "POST", "POST /checkout", 503, 1, until.Add(-time.Second), false, true)
	insert(other, "POST", "POST /checkout", 503, 1, until.Add(-time.Second), false, false)
	insert(serving, "POST", "POST /checkout/other", 503, 1, until.Add(-time.Second), false, false)
	sampled := read()
	if len(sampled.FailureSamples) != api.DebugRouteFailureSampleLimit ||
		sampled.RequestCount != 94 || sampled.ServerErrors != 14 || sampled.Example == nil || sampled.Example.Status != 503 {
		t.Fatalf("incorrect weighted counts, example, or sample limit: %+v", sampled)
	}
	seen := map[string]bool{}
	for i, sample := range sampled.FailureSamples {
		wantAt := start.Add(time.Duration(api.DebugRouteFailureSampleLimit+2-i) * time.Second)
		if sample.RequestID == "" || seen[sample.RequestID] || sample.DeploymentID != serving.ID || sample.Status != 504 || !sample.ReceivedAt.Equal(wantAt) {
			t.Fatalf("unexpected request in sampled failures: %+v", sample)
		}
		seen[sample.RequestID] = true
		rec := e.do(t, http.MethodGet, "/v1/apps/route-recovery/debug/requests/"+sample.RequestID+"/evidence", nil, nil)
		var exact api.DebugRequestEvidenceResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &exact); rec.Code != http.StatusOK || err != nil ||
			exact.Request.ID != sample.RequestID || exact.Request.Count != 1 || exact.Request.Route != "POST /checkout" {
			t.Fatalf("sample did not resolve to a single request: %d %v %s", rec.Code, err, rec.Body)
		}
	}
	rolloutStart, rolloutEnd := until.Add(-14*time.Minute+35*time.Second), until.Add(-12*time.Minute+20*time.Second)
	if _, err := e.pool.Exec(ctx, `UPDATE deployments SET rollout_started_at=$2, rollout_completed_at=$3, rollout_state='complete' WHERE id=$1`,
		serving.ID, rolloutStart, rolloutEnd); err != nil {
		t.Fatal(err)
	}
	beforeEnd, afterStart := until.Add(-14*time.Minute), until.Add(-11*time.Minute)
	insert(other, "POST", "POST /checkout", 200, 112, beforeEnd.Add(-3*time.Minute), false, false)
	insert(serving, "POST", "POST /checkout", 503, 90, beforeEnd, false, false)
	insert(other, "POST", "POST /checkout", 503, 19, afterStart.Add(-time.Second), false, false)
	insert(serving, "POST", "POST /checkout", 200, 88, afterStart, false, false)
	insert(serving, "POST", "POST /checkout", 503, 12, afterStart.Add(2*time.Minute), false, false)
	insert(other, "POST", "POST /checkout", 503, 99, afterStart.Add(time.Minute), true, false)
	insert(other, "POST", "POST /checkout", 503, 99, afterStart.Add(api.AppHealthMetricsWindow), false, false)
	if out := read(); out.RolloutComparison != nil {
		t.Fatalf("comparison returned without opt-in: %+v", out)
	}
	params.Set("compare_rollout", "true")
	compared := read()
	c := compared.RolloutComparison
	if c == nil || c.Reason != "" || c.CompletedAt == nil || !c.CompletedAt.Equal(rolloutEnd) || c.DeploymentID != serving.ID ||
		c.Before == nil || c.Before.DeploymentID != other.ID || c.Before.RequestCount != 112 || c.Before.ServerErrors != 0 ||
		!c.Before.WindowEnd.Equal(beforeEnd) || c.After == nil || !c.After.WindowStart.Equal(afterStart) ||
		c.After.DeploymentID != serving.ID || c.After.RequestCount != 100 || c.After.ServerErrors != 12 ||
		compared.RequestCount != sampled.RequestCount || compared.ServerErrors != sampled.ServerErrors {
		t.Fatalf("incorrect historical rollout counts: %+v comparison=%+v", compared, c)
	}
	insert(serving, "POST", "POST /checkout", 200, 1, beforeEnd.Add(-time.Minute), false, false)
	if c := read().RolloutComparison; c == nil || c.Reason != "split_traffic" || c.Before != nil || c.After == nil || c.After.ServerErrors != 12 {
		t.Fatalf("split traffic should preserve only the unambiguous window: %+v", c)
	}
	params.Del("compare_rollout")

	const quietRoute = "PATCH /quiet-expanded"
	oldest := until.Add(-15 * time.Minute)
	insert(serving, "PATCH", quietRoute, 200, 21, oldest, false, false)
	insert(serving, "PATCH", quietRoute, 200, 21, oldest.Add(5*time.Minute), false, false)
	insert(serving, "PATCH", quietRoute, 200, 19, start, false, false)
	insert(serving, "PATCH", quietRoute, 503, 1, start.Add(time.Minute), false, false)
	insert(serving, "PATCH", quietRoute, 503, 99, oldest.Add(-time.Microsecond), false, false)
	insert(serving, "PATCH", quietRoute, 503, 99, until, false, false)
	insert(other, "PATCH", quietRoute, 503, 99, oldest, true, false)
	insert(other, "PATCH", quietRoute, 503, 99, oldest, false, true)
	params.Set("method", "PATCH")
	params.Set("path", "/quiet-expanded")
	params.Set("window_minutes", "10")
	if out := read(); out.Coverage != "observed_only" || out.RequestCount != 41 || out.ServerErrors != 1 ||
		!out.WindowStart.Equal(until.Add(-10*time.Minute)) || !out.WindowEnd.Equal(until) {
		t.Fatalf("incorrect extended route evidence: %+v", out)
	}
	params.Set("window_minutes", "15")
	if out := read(); out.Coverage != "unavailable" || out.Reason != "serving_period_unconfirmed" || out.Example != nil {
		t.Fatalf("extended evidence crossed the recorded serving boundary: %+v", out)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE deployments SET rollout_completed_at=$2, promoted_at=$3 WHERE id=$1`,
		serving.ID, oldest.Add(-time.Minute), oldest.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if out := read(); out.Reason != "serving_period_unconfirmed" {
		t.Fatalf("extended evidence crossed a later traffic promotion: %+v", out)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE deployments SET promoted_at=$2 WHERE id=$1`, serving.ID, oldest); err != nil {
		t.Fatal(err)
	}
	if out := read(); out.Coverage != "observed_only" || out.RequestCount != 62 || out.ServerErrors != 1 || !out.WindowStart.Equal(oldest) ||
		len(out.FailureSamples) != 1 || out.FailureSamples[0].DeploymentID != serving.ID {
		t.Fatalf("extended evidence did not count its exact half-open interval: %+v", out)
	}
	params.Del("window_minutes")
	if _, err := e.pool.Exec(ctx, `UPDATE deployments SET promoted_at=$2 WHERE id=$1`, serving.ID, start.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if out := read(); out.Coverage != "unavailable" || out.Reason != "serving_period_unconfirmed" || out.RequestCount != 0 {
		t.Fatalf("default evidence crossed the latest full-traffic promotion: %+v", out)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE deployments SET promoted_at=$2 WHERE id=$1`, serving.ID, start); err != nil {
		t.Fatal(err)
	}
	if out := read(); out.Coverage != "observed_only" || out.RequestCount != 20 || out.ServerErrors != 1 {
		t.Fatalf("default evidence rejected a promotion at the window start: %+v", out)
	}
	for _, tc := range []struct {
		phase       string
		completedAt *time.Time
		confirmed   bool
	}{
		{phase: state.ServiceRolloutPhaseRouting},
		{phase: state.ServiceRolloutPhaseComplete, completedAt: new(start.Add(time.Second))},
		{phase: state.ServiceRolloutPhaseComplete, completedAt: &start, confirmed: true},
	} {
		handoff, err := json.Marshal(state.ServiceRolloutHandoff{
			Action: state.ServiceRolloutActionPromote, Phase: tc.phase, CompletedAt: tc.completedAt,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.pool.Exec(ctx, `UPDATE deployments SET service_rollout_handoff=$2 WHERE id=$1`, serving.ID, handoff); err != nil {
			t.Fatal(err)
		}
		out := read()
		if tc.confirmed {
			if out.Coverage != "observed_only" || out.RequestCount != 20 || out.ServerErrors != 1 {
				t.Fatalf("default evidence rejected a handoff completed at the window start: %+v", out)
			}
		} else if out.Reason != "serving_period_unconfirmed" || out.RequestCount != 0 {
			t.Fatalf("default evidence crossed the service promotion handoff: %+v", out)
		}
	}
	if _, err := e.pool.Exec(ctx, `UPDATE deployments SET promoted_at=$2, service_rollout_handoff='{}'::jsonb WHERE id=$1`, serving.ID, oldest); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE deployments SET traffic_percent=75 WHERE id=$1`, serving.ID); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		phase        string
		acknowledged *time.Time
		confirmed    bool
	}{
		{phase: state.ServiceRolloutPhaseRouting},
		{phase: state.ServiceRolloutPhaseDraining, acknowledged: new(start.Add(time.Second))},
		{phase: state.ServiceRolloutPhaseDraining, acknowledged: &start, confirmed: true},
	} {
		handoff, err := json.Marshal(state.ServiceRolloutHandoff{
			Action: state.ServiceRolloutActionPromote, Phase: tc.phase, AcknowledgedAt: tc.acknowledged,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.pool.Exec(ctx, `UPDATE deployments SET status='live', rollout_state='rolling_out', traffic_percent=25, service_rollout_handoff=$2 WHERE id=$1`, other.ID, handoff); err != nil {
			t.Fatal(err)
		}
		out := read()
		if len(out.ServingDeploymentIDs) != 2 || (tc.confirmed && (out.Coverage != "observed_only" || out.RequestCount != 20)) ||
			(!tc.confirmed && (out.Reason != "serving_period_unconfirmed" || out.RequestCount != 0)) {
			t.Fatalf("route evidence used the wrong window for a service traffic split (%s): %+v", tc.phase, out)
		}
		discovery := discover()
		if len(discovery.ServingDeploymentIDs) != 2 ||
			(tc.confirmed && (discovery.Coverage != "observed_only" || len(discovery.Findings) == 0)) ||
			(!tc.confirmed && (discovery.Reason != "serving_period_unconfirmed" || len(discovery.Findings) != 0)) {
			t.Fatalf("route discovery used the wrong window for a service traffic split (%s): %+v", tc.phase, discovery)
		}
	}
	if _, err := e.pool.Exec(ctx, `UPDATE deployments SET traffic_percent=100 WHERE id=$1`, serving.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE deployments SET status=$2, traffic_percent=$3, rollout_state=$4, service_rollout_handoff='{}'::jsonb WHERE id=$1`,
		other.ID, string(other.Status), other.TrafficPercent, state.NormalizeRolloutState(other.RolloutState)); err != nil {
		t.Fatal(err)
	}
	params.Set("window_minutes", "15")
	insert(other, "PATCH", quietRoute, 503, 1, oldest.Add(time.Second), false, false)
	if out := read(); out.Coverage != "unavailable" || out.Reason != "split_traffic" || out.Example != nil {
		t.Fatalf("extended evidence ignored traffic from another release: %+v", out)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO request_analytics_coverage_gaps (node_name, app_id, gap_from, gap_until)
		VALUES ('route-recovery-fixture', $1, $2, $3)`, app.ID, oldest.Add(time.Second), oldest.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if out := read(); out.Coverage != "unavailable" || out.Reason != "telemetry_incomplete" || out.Example != nil {
		t.Fatalf("extended evidence crossed a known telemetry gap: %+v", out)
	}
	for _, bad := range []string{"0", "11", "35", "garbage"} {
		params.Set("window_minutes", bad)
		if rec := e.do(t, http.MethodGet, endpoint+params.Encode(), nil, nil); rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid window_minutes %q: %d %s", bad, rec.Code, rec.Body)
		}
	}
	params.Set("window_minutes", "15")
	params.Set("signal", "latency")
	if out := read(); out.Coverage != "unavailable" || out.Reason != "telemetry_incomplete" || out.Latency != nil {
		t.Fatalf("extended latency crossed a telemetry gap: %+v", out)
	}
	params.Del("signal")
	retentionCutoff := time.Duration(api.MustLimitsFor(api.PlanPro).DebugTelemetryRetentionDays) * 24 * time.Hour
	params.Set("until", until.Add(-retentionCutoff+10*time.Minute).Format(time.RFC3339))
	if rec := e.do(t, http.MethodGet, endpoint+params.Encode(), nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("extended evidence exceeded retention: %d %s", rec.Code, rec.Body)
	}
	params.Del("window_minutes")
	params.Set("until", until.Format(time.RFC3339))
	params.Set("method", "POST")

	// A closer warm, collapsed, pinned, or differently scoped success
	// cannot displace the nearby individual success with matching boot state.
	const pairRoute = "POST /checkout/pair"
	failedAt := start.Add(2 * time.Minute)
	successfulAt := failedAt.Add(-8 * time.Second)
	insert(serving, "POST", pairRoute, 503, 1, failedAt, false, false, true)
	insert(serving, "POST", pairRoute, 503, 6, failedAt.Add(time.Minute), false, false)
	insert(serving, "POST", pairRoute, 200, 1, failedAt.Add(-time.Second), false, false)
	insert(serving, "POST", pairRoute, 200, 12, failedAt.Add(time.Second), false, false, true)
	insert(serving, "POST", pairRoute, 202, 1, failedAt.Add(time.Second), true, false, true)
	insert(serving, "POST", pairRoute, 206, 1, failedAt.Add(time.Second), false, true, true)
	insert(other, "POST", pairRoute, 200, 1, failedAt.Add(time.Second), false, false, true)
	insert(serving, "POST", "POST /another-route", 200, 1, failedAt.Add(time.Second), false, false, true)
	insert(serving, "POST", pairRoute, 201, 1, successfulAt, false, false, true)
	insert(serving, "POST", pairRoute, 204, 1, failedAt.Add(20*time.Second), false, false, true)
	params.Set("path", "/checkout/pair")
	if out := read(); out.SuccessfulSample != nil {
		t.Fatalf("successful sample returned without opt-in: %+v", out)
	}
	params.Set("compare_success", "true")
	paired := read()
	if s := paired.SuccessfulSample; s == nil || len(paired.FailureSamples) != 1 ||
		s.FailureRequestID != paired.FailureSamples[0].RequestID || s.RequestID == "" ||
		s.DeploymentID != serving.ID || s.Status != 201 || !s.ReceivedAt.Equal(successfulAt) {
		t.Fatalf("incorrect same-release success sample: %+v", paired.SuccessfulSample)
	}
	rec := e.do(t, http.MethodGet, "/v1/apps/route-recovery/debug/requests/"+paired.SuccessfulSample.RequestID+"/evidence", nil, nil)
	var successfulEvidence api.DebugRequestEvidenceResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &successfulEvidence); rec.Code != http.StatusOK || err != nil ||
		successfulEvidence.Request.Status != 201 || successfulEvidence.Request.Count != 1 || !successfulEvidence.Request.ColdBoot ||
		successfulEvidence.Request.Route != pairRoute {
		t.Fatalf("successful request did not resolve as an exact pair: %d %v %s", rec.Code, err, rec.Body)
	}
	t.Run("runtime evidence follows the scoped sample", func(t *testing.T) {
		const route = "POST /runtime"
		for i := 1; i <= 3; i++ {
			insert(serving, "POST", route, 503, 1, start.Add(time.Duration(i)*time.Second), false, false)
		}
		if _, err := e.pool.Exec(ctx, `UPDATE request_telemetry SET instance_id='runtime-one'
			WHERE app_id=$1 AND route=$2`, app.ID, route); err != nil {
			t.Fatal(err)
		}
		eventStore := state.NewPgStore(e.pool)
		writeEvent := func(kind, appID, release, instance string, at time.Time) {
			t.Helper()
			payload, _ := json.Marshal(map[string]any{"app_id": appID, "deployment_id": release, "instance_id": instance, "peak_mb": 257, "plan_mb": 256, "reason": "private"})
			if err := eventStore.AppendEventAt(ctx, "schedd", kind, nil, payload, at); err != nil {
				t.Fatal(err)
			}
		}
		const oom = "instances.workload_oom_failed"
		writeEvent(oom, app.ID, serving.ID, "runtime-one", start)
		writeEvent(oom, uuid.NewString(), serving.ID, "runtime-one", failedAt)
		writeEvent(oom, app.ID, other.ID, "runtime-one", failedAt)
		writeEvent(oom, app.ID, serving.ID, "unrelated", failedAt)
		writeEvent(oom, app.ID, serving.ID, "runtime-one", until)
		writeEvent("liveness_failed", app.ID, serving.ID, "runtime-one", failedAt)
		params.Set("path", "/runtime")
		defer params.Set("path", "/checkout/pair")
		if len(read().RuntimeEvents) != 0 {
			t.Fatal("runtime events exposed without opt-in")
		}
		params.Set("include_runtime", "true")
		defer params.Del("include_runtime")
		got := read().RuntimeEvents
		if len(got) != 1 || got[0].Kind != oom || got[0].InstanceID != "runtime-one" || !got[0].At.Equal(start) || got[0].PeakMB != 257 || got[0].PlanMB != 256 {
			t.Fatalf("wrong runtime observations: %+v", got)
		}
		writeEvent("instances.liveness_failed", app.ID, serving.ID, "runtime-one", failedAt)
		if rows := read().RuntimeEvents; len(rows) != 2 || rows[0].Kind != "instances.liveness_failed" {
			t.Fatalf("missing liveness event: %+v", rows)
		}
	})
	serviceCandidate := createRelease()
	handoff, err := json.Marshal(state.ServiceRolloutHandoff{
		Action: state.ServiceRolloutActionAbort, Phase: state.ServiceRolloutPhaseRouting,
		PredecessorDeploymentID: serving.ID, MissingGateways: []string{"pending-gateway"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE deployments SET status = 'live', rollout_state = 'rolling_out',
		traffic_percent = 0, service_rollout_handoff = $2 WHERE id = $1`, serviceCandidate.ID, handoff); err != nil {
		t.Fatal(err)
	}
	if out := read(); out.Reason != "serving_period_unconfirmed" || out.RequestCount != 0 {
		t.Fatalf("route verification used traffic before service abort acknowledgement: %+v", out)
	}
	params.Set("window_minutes", "10")
	if out := read(); out.Reason != "serving_period_unconfirmed" || out.RequestCount != 0 {
		t.Fatalf("extended verification used traffic before service abort acknowledgement: %+v", out)
	}
	params.Del("window_minutes")
	healthResponse := e.do(t, http.MethodGet, "/v1/apps/route-recovery/health", nil, nil)
	var health api.AppHealthResponse
	if err := json.Unmarshal(healthResponse.Body.Bytes(), &health); healthResponse.Code != http.StatusOK || err != nil || health.Requests == nil || health.Requests.Known {
		t.Fatalf("app health used request evidence during the service abort: %d %v %s", healthResponse.Code, err, healthResponse.Body)
	}
	var waitingForAbort bool
	for _, check := range health.Checks {
		if check.Code == "requests" && check.Reason == "serving_period_unconfirmed" {
			waitingForAbort = true
		}
	}
	if !waitingForAbort {
		t.Fatalf("app health did not identify the pending service abort: %+v", health)
	}
	ack := time.Now().UTC()
	if _, err := e.store.UpdateServiceRolloutHandoff(ctx, serviceCandidate.ID, state.ServiceRolloutHandoff{
		Action: state.ServiceRolloutActionAbort, Phase: state.ServiceRolloutPhaseDraining,
		PredecessorDeploymentID: serving.ID, AcknowledgedAt: &ack,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.AbortServiceRollout(ctx, serviceCandidate.ID, "fixture"); err != nil {
		t.Fatal(err)
	}
	stable, err := e.store.DeploymentByID(ctx, serving.ID)
	if err != nil || stable.PromotedAt == nil || stable.PromotedAt.Before(ack.Truncate(time.Microsecond)) {
		t.Fatalf("service restoration did not advance its serving timestamp after acknowledgement: %+v %v", stable.PromotedAt, err)
	}
	if out := read(); out.Reason != "serving_period_unconfirmed" || out.RequestCount != 0 {
		t.Fatalf("route verification used traffic from before service abort completion: %+v", out)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE deployments SET traffic_percent = 80 WHERE id = $1`, serving.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE deployments SET status = 'live', rollout_state = 'rolling_out', traffic_percent = 20 WHERE id = $1`, other.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.store.UpdateDeploymentStatus(ctx, other.ID, state.DeployFailed, "canary failed"); err != nil {
		t.Fatal(err)
	}
	deployment := e.do(t, http.MethodGet, "/v1/deployments/"+serving.ID, nil, nil)
	var restored api.DeploymentResponse
	if err := json.Unmarshal(deployment.Body.Bytes(), &restored); deployment.Code != http.StatusOK || err != nil ||
		restored.TrafficPercent != 100 || restored.PromotedAt == nil || !restored.PromotedAt.After(until) {
		t.Fatalf("automatic fallback did not expose the new serving time: %d %v %s", deployment.Code, err, deployment.Body)
	}
	if out := read(); out.Reason != "serving_period_unconfirmed" || out.RequestCount != 0 {
		t.Fatalf("default evidence crossed automatic fallback: %+v", out)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE deployments SET promoted_at = $2 WHERE id = $1`, serving.ID, oldest); err != nil {
		t.Fatal(err)
	}
	params.Set("path", "/checkout")
	params.Del("compare_success")
	insert(serving, "POST", "__route_other__", 503, 2, start, false, false)
	if out := read(); out.Coverage != "unavailable" || out.Reason != "route_attribution_incomplete" || out.Example != nil || len(out.FailureSamples) != 0 {
		t.Fatalf("unclassified route traffic did not block verification: %+v", out)
	}
	for _, row := range discover().Findings {
		if row.Route.Method == "POST" && row.Reason != "route_attribution_incomplete" {
			t.Fatalf("discovery graded a method with unknown attribution: %+v", row)
		}
	}
	if _, err := e.pool.Exec(ctx, "INSERT INTO request_analytics_coverage_gaps (node_name, app_id, gap_from, gap_until) VALUES ('route-recovery-fixture', $1, $2, $3)", app.ID, start, until); err != nil {
		t.Fatal(err)
	}
	if out := read(); out.Coverage != "unavailable" || out.Reason != "telemetry_incomplete" || out.Example != nil {
		t.Fatalf("an app telemetry gap did not block verification: %+v", out)
	}
	if out := discover(); out.Coverage != "unavailable" || out.Reason != "telemetry_incomplete" || len(out.Findings) != 0 {
		t.Fatalf("discovery presented findings despite a telemetry gap: %+v", out)
	}
	retention := time.Duration(api.MustLimitsFor(api.PlanPro).DebugTelemetryRetentionDays) * 24 * time.Hour
	params.Set("until", until.Add(-retention).Format(time.RFC3339))
	expired := e.do(t, http.MethodGet, endpoint+params.Encode(), nil, nil)
	var problem api.Problem
	if err := json.Unmarshal(expired.Body.Bytes(), &problem); expired.Code != http.StatusBadRequest || err != nil ||
		problem.LimitKind != "debug_route_retention_seconds" || problem.Limit == nil || *problem.Limit != int64(retention/time.Second) ||
		problem.Observed == nil || *problem.Observed <= *problem.Limit {
		t.Fatalf("expired window did not report retention: %d %v %s", expired.Code, err, expired.Body)
	}
	params.Set("until", until.Add(time.Second).Format(time.RFC3339))
	if rec := e.do(t, http.MethodGet, endpoint+params.Encode(), nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("open minute accepted: %d %s", rec.Code, rec.Body)
	}
}
