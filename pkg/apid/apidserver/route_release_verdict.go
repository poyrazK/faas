package apidserver

import (
	"context"
	"sort"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const (
	routeVerdictUnknown   = "unknown"
	routeVerdictRegressed = "regressed"
	routeVerdictWithin    = "within_policy"
)

type routeReleaseBudgetReader interface {
	GetEnvironmentRouteBudgets(context.Context, string, string, string) (api.EnvironmentRouteBudgets, error)
}

type routeReleaseOverlapReader interface {
	ReadRouteReleaseOverlap(context.Context, sqlc.ReadRouteReleaseOverlapParams) ([]sqlc.ReadRouteReleaseOverlapRow, error)
}

type routeReleaseCoverageReader interface {
	RouteReleaseTelemetryCompleteness(ctx context.Context, appID string, from, admissionUntil, completionUntil time.Time) ([]string, error)
}

func readRouteReleaseCoverage(ctx context.Context, reader routeReleaseCoverageReader, appID string, window requestAnalyticsWindow) (*bool, []string, error) {
	if !window.Until.After(window.From) || window.Until.After(window.AsOf.Add(-api.RouteReleaseEvidenceSettleLag)) {
		return new(false), []string{"telemetry_ingestion_pending"}, nil
	}
	gaps, err := reader.RouteReleaseTelemetryCompleteness(ctx, appID, window.From, window.Until, window.Until.Add(api.CustomerRequestEnvelopeTimeout))
	if err != nil {
		return nil, nil, err
	}
	return new(len(gaps) == 0), gaps, nil
}

func (s *server) routeReleaseVerdict(ctx context.Context, accountID string, window requestAnalyticsWindow, report api.RouteReleaseTraffic, baseline, candidate string, complete *bool, gaps []string, measurements *state.RouteReleaseMeasurements) (*api.RouteReleaseVerdict, *api.Problem) {
	policy, problem := s.readRouteReleaseBudget(ctx, accountID, report.AppID, report.Scope, report.EnvironmentID)
	if problem != nil {
		return nil, problem
	}
	budget := routeReleaseBudget(policy.Config, report.Method, report.Path)
	if budget == nil {
		return &api.RouteReleaseVerdict{Status: routeVerdictUnknown, Reason: "budget_unconfigured",
			BudgetSource: policy.BudgetSource, BudgetRevision: &policy.Config.Revision, Signals: []api.RouteReleaseVerdictSignal{}}, nil
	}
	rows, reason, problem := s.readRouteReleaseOverlap(ctx, accountID, report.AppID, report.Scope, baseline, candidate, window, []api.RouteMonitorRoute{*budget}, complete, measurements)
	if problem != nil {
		return nil, problem
	}
	out := releaseRouteVerdict(policy, *budget, rows[0], reason, baseline, candidate, gaps)
	return &out, nil
}

func (s *server) readRouteReleaseBudget(ctx context.Context, accountID, appID, scope, environmentID string) (api.EnvironmentRouteBudgets, *api.Problem) {
	store, ok := s.store.(routeReleaseBudgetReader)
	if !ok {
		return api.EnvironmentRouteBudgets{}, api.ErrCapacity("route budgets are unavailable")
	}
	policy, err := store.GetEnvironmentRouteBudgets(ctx, accountID, appID, scope)
	if err != nil {
		return policy, routeAnalyticsProblem(err, "route budgets")
	}
	if policy.AppID != appID || policy.Config.AppID != appID || policy.Scope != scope || policy.EnvironmentID != environmentID {
		return policy, api.ErrCapacity("route budgets could not be matched to the selected scope")
	}
	return policy, nil
}

func (s *server) readRouteReleaseOverlap(ctx context.Context, accountID, appID, scope, baseline, candidate string, window requestAnalyticsWindow, routes []api.RouteMonitorRoute, complete *bool, measurements *state.RouteReleaseMeasurements) ([][]sqlc.ReadRouteReleaseOverlapRow, string, *api.Problem) {
	grouped := make([][]sqlc.ReadRouteReleaseOverlapRow, len(routes))
	if complete == nil || !*complete {
		return grouped, "telemetry_unavailable", nil
	}
	from, until := wholeRouteMinutes(window.From, window.Until)
	if until.Sub(from) < api.RouteHealthWindows*time.Minute {
		return grouped, "insufficient_shared_minutes", nil
	}
	store, ok := optional.As[routeReleaseOverlapReader](s.store)
	if !ok {
		return nil, "", api.ErrCapacity("route release evidence is unavailable")
	}
	methods, paths := make([]string, len(routes)), make([]string, len(routes))
	for i, route := range routes {
		methods[i], paths[i] = route.Method, route.Path
	}
	rows, err := store.ReadRouteReleaseOverlap(ctx, sqlc.ReadRouteReleaseOverlapParams{
		AccountID: stringToPgUUID(accountID), AppID: stringToPgUUID(appID), Scope: scope,
		BaselineID: stringToPgUUID(baseline), CandidateID: stringToPgUUID(candidate), Methods: methods, Paths: paths,
		WindowFrom: pgtype.Timestamptz{Time: from, Valid: true}, WindowUntil: pgtype.Timestamptz{Time: until, Valid: true},
		CompletionUntil: pgtype.Timestamptz{Time: until.Add(api.CustomerRequestEnvelopeTimeout), Valid: true},
	})
	if err != nil {
		return nil, "", routeAnalyticsProblem(err, "route release evidence")
	}
	if measurements != nil {
		measurements.Overlap = &state.RouteReleaseOverlapMeasurement{Methods: methods, Paths: paths}
		if len(rows) > 0 {
			measurements.Overlap.Fingerprint = rows[0].MeasurementFingerprint
		}
	}
	for _, row := range rows {
		if row.RouteOrdinal < 1 || row.RouteOrdinal > int64(len(routes)) {
			return nil, "", api.ErrCapacity("route release evidence could not be matched to the budgeted routes")
		}
		i := row.RouteOrdinal - 1
		grouped[i] = append(grouped[i], row)
	}
	return grouped, "", nil
}

func releaseRouteVerdict(policy api.EnvironmentRouteBudgets, budget api.RouteMonitorRoute, rows []sqlc.ReadRouteReleaseOverlapRow, reason, baseline, candidate string, gaps []string) api.RouteReleaseVerdict {
	out := api.RouteReleaseVerdict{Status: routeVerdictUnknown, Reason: reason, BudgetSource: policy.BudgetSource,
		BudgetRevision: &policy.Config.Revision, MinimumSharedMinutes: api.RouteHealthWindows,
		TelemetryGaps: gaps, Signals: newRouteVerdictSignals(budget)}
	if reason == "" {
		evaluateRouteReleaseVerdict(&out, rows, baseline, candidate)
	}
	return out
}

func routeReleaseBudget(config api.RouteMonitorConfig, method, path string) *api.RouteMonitorRoute {
	if !config.Enabled {
		return nil
	}
	for _, route := range config.Routes {
		if route.Method == method && route.Path == path && routeReleaseBudgetHasSignal(route) {
			return &route
		}
	}
	return nil
}

func routeReleaseBudgetHasSignal(route api.RouteMonitorRoute) bool {
	return route.Max5xxRateBPS != nil || route.MaxP95MS > 0
}

func wholeRouteMinutes(from, until time.Time) (time.Time, time.Time) {
	start := from.Truncate(time.Minute)
	if start.Before(from) {
		start = start.Add(time.Minute)
	}
	return start, until.Truncate(time.Minute)
}

func newRouteVerdictSignals(budget api.RouteMonitorRoute) []api.RouteReleaseVerdictSignal {
	signals := make([]api.RouteReleaseVerdictSignal, 0, 2)
	if budget.Max5xxRateBPS != nil {
		signals = append(signals, api.RouteReleaseVerdictSignal{Metric: "server_error_rate_pct", Threshold: float64(*budget.Max5xxRateBPS) / 100,
			MinimumRequests: api.RouteHealthMinRequests, Status: routeVerdictUnknown, Reason: "evidence_unavailable"})
	}
	if budget.MaxP95MS > 0 {
		signals = append(signals, api.RouteReleaseVerdictSignal{Metric: "p95_ms", Threshold: float64(budget.MaxP95MS),
			MinimumRequests: api.RouteHealthMinLatencyRequests, Status: routeVerdictUnknown, Reason: "evidence_unavailable"})
	}
	return signals
}

func evaluateRouteReleaseVerdict(out *api.RouteReleaseVerdict, rows []sqlc.ReadRouteReleaseOverlapRow, baseline, candidate string) {
	out.Reason = "insufficient_shared_minutes"
	if len(rows) != 2 {
		return
	}
	byID := map[string]sqlc.ReadRouteReleaseOverlapRow{rows[0].DeploymentID: rows[0], rows[1].DeploymentID: rows[1]}
	left, leftOK := byID[baseline]
	right, rightOK := byID[candidate]
	if !leftOK || !rightOK || !left.SharedFrom.Valid || !left.SharedUntil.Valid ||
		left.SharedMinutes != right.SharedMinutes || !left.SharedFrom.Time.Equal(right.SharedFrom.Time) ||
		!left.SharedUntil.Time.Equal(right.SharedUntil.Time) {
		out.Reason = "telemetry_unavailable"
		return
	}
	out.SharedMinutes, out.From, out.Until = left.SharedMinutes, &left.SharedFrom.Time, &left.SharedUntil.Time
	if routeReleaseCoverageGap("server_error_rate_pct", left, right) == "" {
		out.BaselineRequests, out.CandidateRequests = &left.Requests, &right.Requests
	}
	if out.SharedMinutes < api.RouteHealthWindows {
		return
	}
	out.Status, out.Reason = routeVerdictWithin, "within_budget"
	for i := range out.Signals {
		checkRouteReleaseSignal(&out.Signals[i], left, right)
		signal := out.Signals[i]
		if signal.Status == routeVerdictRegressed || (signal.Status == routeVerdictUnknown && out.Status == routeVerdictWithin) {
			out.Status, out.Reason = signal.Status, signal.Reason
		}
	}
}

func checkRouteReleaseSignal(signal *api.RouteReleaseVerdictSignal, baseline, candidate sqlc.ReadRouteReleaseOverlapRow) {
	if gap := routeReleaseSignalGap(signal.Metric, signal.MinimumRequests, baseline, candidate); gap != "" {
		signal.Reason = gap
		return
	}
	left, right := routeReleaseSignalValues(signal.Metric, baseline, candidate)
	delta := right - left
	signal.Baseline, signal.Candidate, signal.Delta = &left, &right, &delta
	switch {
	case right <= signal.Threshold:
		signal.Status, signal.Reason = routeVerdictWithin, "within_budget"
	case signal.Metric == "p95_ms":
		candidateMin := routeP95BucketLowerBound(int(right))
		switch {
		case float64(candidateMin) <= signal.Threshold:
			signal.Reason = "latency_bucket_ambiguous"
		case float64(candidateMin) > left:
			signal.Status, signal.Reason = routeVerdictRegressed, "candidate_exceeds_budget_and_worsened"
		case right <= float64(routeP95BucketLowerBound(int(left))):
			signal.Reason = "candidate_exceeds_budget_without_regression"
		default:
			signal.Reason = "latency_bucket_ambiguous"
		}
	case right > left:
		signal.Status, signal.Reason = routeVerdictRegressed, "candidate_exceeds_budget_and_worsened"
	default:
		signal.Status, signal.Reason = routeVerdictUnknown, "candidate_exceeds_budget_without_regression"
	}
}

func routeReleaseCoverageGap(metric string, rows ...sqlc.ReadRouteReleaseOverlapRow) string {
	var scopeUnknown, routeUnknown, admissionUnknown, unattributed bool
	for _, row := range rows {
		if metric == "p95_ms" {
			scopeUnknown = scopeUnknown || row.LatencyAmbiguousScope
			routeUnknown = routeUnknown || row.LatencyRouteUnknown
			admissionUnknown = admissionUnknown || row.LatencyAdmissionUnknown
			unattributed = unattributed || row.LatencyUnattributed
		} else {
			scopeUnknown = scopeUnknown || row.AmbiguousScope
			routeUnknown = routeUnknown || row.RouteUnknown
			admissionUnknown = admissionUnknown || row.AdmissionUnknown
			unattributed = unattributed || row.Unattributed
		}
	}
	switch {
	case scopeUnknown:
		return "telemetry_scope_unknown"
	case routeUnknown:
		return "telemetry_route_unknown"
	case admissionUnknown:
		return "telemetry_admission_unknown"
	case unattributed:
		return "telemetry_unattributed"
	default:
		return ""
	}
}

func routeReleaseSignalGap(metric string, minimum int64, baseline, candidate sqlc.ReadRouteReleaseOverlapRow) string {
	if gap := routeReleaseCoverageGap(metric, baseline, candidate); gap != "" {
		return gap
	}
	requests := min(baseline.Requests, candidate.Requests)
	support := min(baseline.WeightedSampleRequests, candidate.WeightedSampleRequests)
	if metric == "p95_ms" {
		if min(baseline.LatencySharedMinutes, candidate.LatencySharedMinutes) < api.RouteHealthWindows {
			return "insufficient_latency_shared_minutes"
		}
		requests = min(baseline.LatencyRequests, candidate.LatencyRequests)
		support = min(baseline.WeightedLatencySampleRequests, candidate.WeightedLatencySampleRequests)
	}
	if requests < minimum {
		return "insufficient_requests"
	}
	if support < minimum {
		return "insufficient_weighted_support"
	}
	return ""
}

// Use the bottom of the bucket containing the reported percentile. Exact
// samples can interleave with collapsed samples from that same bucket.
func routeP95BucketLowerBound(latency int) int {
	return sort.Search(latency, func(value int) bool {
		return api.RequestTelemetryLatencyBucketUpperBound(value) >= latency
	})
}

func routeReleaseSignalValues(metric string, baseline, candidate sqlc.ReadRouteReleaseOverlapRow) (float64, float64) {
	if metric == "server_error_rate_pct" {
		return baseline.ServerErrorRatePct, candidate.ServerErrorRatePct
	}
	return float64(baseline.P95Ms), float64(candidate.P95Ms)
}
