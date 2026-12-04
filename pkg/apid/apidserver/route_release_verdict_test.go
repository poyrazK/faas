package apidserver

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func TestRouteReleaseVerdictComparesOnlyCoveredSamples(t *testing.T) {
	threshold := int64(500)
	budget := api.RouteMonitorRoute{Max5xxRateBPS: &threshold, MaxP95MS: 120}
	now := time.Date(2026, 12, 1, 11, 1, 0, 0, time.UTC)
	start := pgtype.Timestamptz{Time: now, Valid: true}
	for _, tc := range []struct {
		name                   string
		baselineErrors, errors int64
		requests, minutes      int64
		weightedSupport        int64
		p95                    int32
		sessionsOnly           bool
		unattributed           bool
		routeUnknown           bool
		scopeUnknown           bool
		status, reason         string
	}{
		{name: "5xx exceeds limit and worsened", baselineErrors: 3, errors: 8, requests: 100, minutes: 2, p95: 112, status: routeVerdictRegressed, reason: "candidate_exceeds_budget_and_worsened"},
		{name: "p95 exceeds limit and worsened", baselineErrors: 3, errors: 3, requests: 100, minutes: 2, p95: 160, status: routeVerdictRegressed, reason: "candidate_exceeds_budget_and_worsened"},
		{name: "both at or below limits", baselineErrors: 3, errors: 5, requests: 100, minutes: 2, p95: 120, status: routeVerdictWithin, reason: "within_budget"},
		{name: "candidate improves but remains over budget", baselineErrors: 9, errors: 8, requests: 100, minutes: 2, p95: 110, status: routeVerdictUnknown, reason: "candidate_exceeds_budget_without_regression"},
		{name: "too few latency samples", baselineErrors: 3, errors: 1, requests: 40, minutes: 2, p95: 120, status: routeVerdictUnknown, reason: "insufficient_requests"},
		{name: "stream failure still regresses", baselineErrors: 3, errors: 8, requests: 100, minutes: 2, sessionsOnly: true, status: routeVerdictRegressed, reason: "candidate_exceeds_budget_and_worsened"},
		{name: "healthy streams supply no latency evidence", baselineErrors: 3, errors: 1, requests: 100, minutes: 2, sessionsOnly: true, status: routeVerdictUnknown, reason: "insufficient_latency_shared_minutes"},
		{name: "one request dominates the weights", weightedSupport: 10, errors: 46, requests: 501, minutes: 2, p95: 300, status: routeVerdictUnknown, reason: "insufficient_weighted_support"},
		{name: "cutover in one minute", baselineErrors: 3, errors: 8, requests: 100, minutes: 1, p95: 180, status: routeVerdictUnknown, reason: "insufficient_shared_minutes"},
		{name: "unattributed traffic", baselineErrors: 3, errors: 8, requests: 100, minutes: 2, p95: 180, unattributed: true, status: routeVerdictUnknown, reason: "telemetry_unattributed"},
		{name: "unclassified requests", requests: 100, minutes: 2, p95: 120, routeUnknown: true, status: routeVerdictUnknown, reason: "telemetry_route_unknown"},
		{name: "ambiguous production cutover", requests: 100, minutes: 2, p95: 120, scopeUnknown: true, status: routeVerdictUnknown, reason: "telemetry_scope_unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := api.RouteReleaseVerdict{Status: routeVerdictUnknown, Signals: newRouteVerdictSignals(budget)}
			end := pgtype.Timestamptz{Time: now.Add(time.Duration(tc.minutes) * time.Minute), Valid: true}
			support := tc.weightedSupport
			if support == 0 {
				support = tc.requests
			}
			rows := []sqlc.ReadRouteReleaseOverlapRow{
				{DeploymentID: "candidate", ServerErrorRatePct: requestErrorRatePct(tc.requests, tc.errors), Requests: tc.requests, WeightedSampleRequests: support, P95Ms: tc.p95, SharedMinutes: tc.minutes,
					SharedFrom: start, SharedUntil: end, Unattributed: tc.unattributed, RouteUnknown: tc.routeUnknown, AmbiguousScope: tc.scopeUnknown},
				{DeploymentID: "baseline", ServerErrorRatePct: float64(tc.baselineErrors), Requests: 100, WeightedSampleRequests: 100, P95Ms: 110,
					SharedMinutes: tc.minutes, SharedFrom: start, SharedUntil: end, Unattributed: tc.unattributed},
			}
			if !tc.sessionsOnly {
				for i := range rows {
					rows[i].LatencyRequests = rows[i].Requests
					rows[i].WeightedLatencySampleRequests = rows[i].WeightedSampleRequests
					rows[i].LatencySharedMinutes = rows[i].SharedMinutes
					rows[i].LatencyUnattributed = rows[i].Unattributed
					rows[i].LatencyRouteUnknown = rows[i].RouteUnknown
					rows[i].LatencyAmbiguousScope = rows[i].AmbiguousScope
				}
			}
			evaluateRouteReleaseVerdict(&out, rows, "baseline", "candidate")
			if out.Status != tc.status || out.Reason != tc.reason || out.SharedMinutes != tc.minutes {
				t.Fatalf("bad verdict: %+v", out)
			}
			if (tc.unattributed || tc.routeUnknown || tc.scopeUnknown) && (out.BaselineRequests != nil || out.Signals[0].Candidate != nil) {
				t.Fatalf("uncertain telemetry exposed as proven: %+v", out)
			}
			if tc.errors == 8 && tc.baselineErrors == 3 && tc.minutes == 2 && !tc.unattributed {
				errors := out.Signals[0]
				if errors.Threshold != 5 || errors.Baseline == nil || *errors.Baseline != 3 ||
					errors.Candidate == nil || *errors.Candidate != 8 || errors.Delta == nil || *errors.Delta != 5 {
					t.Fatalf("missing threshold or observed change: %+v", errors)
				}
			}
		})
	}
}

func TestRouteReleaseVerdictSettledWholeMinutes(t *testing.T) {
	start := time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)
	from, until := wholeRouteMinutes(start.Add(time.Nanosecond), start.Add(4*time.Minute+time.Second))
	if !from.Equal(start.Add(time.Minute)) || !until.Equal(start.Add(4*time.Minute)) {
		t.Fatalf("returned partial minutes %s to %s", from, until)
	}
}

func TestRouteReleaseVerdictLatencyBucketEvidence(t *testing.T) {
	for _, tc := range []struct {
		name                string
		baseline, candidate int32
		threshold           float64
		status, reason      string
	}{
		{"straddles the budget", 540, 560, 555, routeVerdictUnknown, "latency_bucket_ambiguous"},
		{"ambiguous change", 560, 560, 550, routeVerdictUnknown, "latency_bucket_ambiguous"},
		{"confirmed regression", 540, 570, 555, routeVerdictRegressed, "candidate_exceeds_budget_and_worsened"},
		{"confirmed improvement", 570, 560, 550, routeVerdictUnknown, "candidate_exceeds_budget_without_regression"},
		{"at the budget", 540, 560, 560, routeVerdictWithin, "within_budget"},
		{"sample between boundaries can interleave with collapsed rows", 540, 556, 555, routeVerdictUnknown, "latency_bucket_ambiguous"},
		{"bucket width transition", 990, 1050, 1020, routeVerdictUnknown, "latency_bucket_ambiguous"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			signal := api.RouteReleaseVerdictSignal{
				Metric: "p95_ms", Threshold: tc.threshold, MinimumRequests: 100, Status: routeVerdictUnknown,
			}
			checkRouteReleaseSignal(&signal,
				sqlc.ReadRouteReleaseOverlapRow{LatencyRequests: 100, WeightedLatencySampleRequests: 100, LatencySharedMinutes: 2, P95Ms: tc.baseline},
				sqlc.ReadRouteReleaseOverlapRow{LatencyRequests: 100, WeightedLatencySampleRequests: 100, LatencySharedMinutes: 2, P95Ms: tc.candidate})
			if signal.Status != tc.status || signal.Reason != tc.reason {
				t.Fatalf("verdict = %s (%s), want %s (%s)", signal.Status, signal.Reason, tc.status, tc.reason)
			}
		})
	}
}

func TestRouteReleaseVerdictUsesIndependentCoverage(t *testing.T) {
	now := time.Date(2026, 12, 3, 11, 0, 0, 0, time.UTC)
	baseline := sqlc.ReadRouteReleaseOverlapRow{DeploymentID: "baseline", Requests: 400, LatencyRequests: 400,
		WeightedSampleRequests: 400, WeightedLatencySampleRequests: 400, P95Ms: 40, SharedMinutes: 2, LatencySharedMinutes: 2,
		SharedFrom: pgtype.Timestamptz{Time: now, Valid: true}, SharedUntil: pgtype.Timestamptz{Time: now.Add(2 * time.Minute), Valid: true},
		RouteUnknown: true}
	candidate := baseline
	candidate.DeploymentID = "candidate"
	rows := []sqlc.ReadRouteReleaseOverlapRow{baseline, candidate}
	budget := api.RouteMonitorRoute{MaxP95MS: 80}
	out := releaseRouteVerdict(api.EnvironmentRouteBudgets{}, budget, rows, "", "baseline", "candidate", nil)
	if out.Status != routeVerdictWithin || out.Signals[0].Candidate == nil || *out.Signals[0].Candidate != 40 {
		t.Fatalf("latency-only budget rejected independent evidence: %+v", out)
	}

	budget.Max5xxRateBPS = new(int64(10))
	rows[1].P95Ms = 160
	out = releaseRouteVerdict(api.EnvironmentRouteBudgets{}, budget, rows, "", "baseline", "candidate", nil)
	if out.Status != routeVerdictRegressed || out.Signals[0].Reason != "telemetry_route_unknown" || out.Signals[1].Status != routeVerdictRegressed {
		t.Fatalf("reliability coverage masked an independent latency regression: %+v", out)
	}
}
