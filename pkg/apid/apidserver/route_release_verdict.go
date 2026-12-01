package apidserver

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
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

func (s *server) routeReleaseVerdict(ctx context.Context, accountID string, window requestAnalyticsWindow, report api.RouteReleaseTraffic, baseline, candidate string, complete *bool) *api.RouteReleaseVerdict {
	out := &api.RouteReleaseVerdict{Status: routeVerdictUnknown, Reason: "budget_unavailable", Signals: []api.RouteReleaseVerdictSignal{}}
	policyStore, ok := s.store.(routeReleaseBudgetReader)
	if !ok {
		return out
	}
	policy, err := policyStore.GetEnvironmentRouteBudgets(ctx, accountID, report.AppID, report.Scope)
	if err != nil || policy.AppID != report.AppID || policy.Config.AppID != report.AppID ||
		policy.Scope != report.Scope || policy.EnvironmentID != report.EnvironmentID {
		return out
	}
	out.BudgetSource, out.BudgetRevision = policy.BudgetSource, &policy.Config.Revision
	budget := routeReleaseBudget(policy.Config, report.Method, report.Path)
	if budget == nil {
		out.Reason = "budget_unconfigured"
		return out
	}
	out.Signals = newRouteVerdictSignals(*budget)
	if complete == nil || !*complete {
		out.Reason = "telemetry_unavailable"
		return out
	}
	store, ok := s.store.(routeReleaseOverlapReader)
	if !ok {
		out.Reason = "telemetry_unavailable"
		return out
	}
	from, until := wholeRouteMinutes(window.From, window.Until)
	if until.Sub(from) < api.RouteHealthWindows*time.Minute {
		out.Reason = "insufficient_shared_minutes"
		return out
	}
	rows, err := store.ReadRouteReleaseOverlap(ctx, sqlc.ReadRouteReleaseOverlapParams{
		AccountID: stringToPgUUID(accountID), AppID: stringToPgUUID(report.AppID),
		BaselineID: stringToPgUUID(baseline), CandidateID: stringToPgUUID(candidate), Method: report.Method, Path: report.Path,
		WindowFrom: pgtype.Timestamptz{Time: from, Valid: true}, WindowUntil: pgtype.Timestamptz{Time: until, Valid: true},
	})
	if err != nil {
		out.Reason = "telemetry_unavailable"
		return out
	}
	evaluateRouteReleaseVerdict(out, rows, baseline, candidate)
	return out
}

func routeReleaseBudget(config api.RouteMonitorConfig, method, path string) *api.RouteMonitorRoute {
	if !config.Enabled {
		return nil
	}
	for _, route := range config.Routes {
		if route.Method == method && route.Path == path && (route.Max5xxRateBPS != nil || route.MaxP95MS > 0) {
			return &route
		}
	}
	return nil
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
	if left.Unattributed || right.Unattributed {
		out.Reason = "telemetry_unattributed"
		return
	}
	out.BaselineRequests, out.CandidateRequests = &left.Requests, &right.Requests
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
	if baseline.Requests < signal.MinimumRequests || candidate.Requests < signal.MinimumRequests {
		signal.Reason = "insufficient_requests"
		return
	}
	left, right := float64(baseline.P95Ms), float64(candidate.P95Ms)
	if signal.Metric == "server_error_rate_pct" {
		left, right = requestErrorRatePct(baseline.Requests, baseline.ServerErrors), requestErrorRatePct(candidate.Requests, candidate.ServerErrors)
	}
	delta := right - left
	signal.Baseline, signal.Candidate, signal.Delta = &left, &right, &delta
	switch {
	case right <= signal.Threshold:
		signal.Status, signal.Reason = routeVerdictWithin, "within_budget"
	case right > left:
		signal.Status, signal.Reason = routeVerdictRegressed, "candidate_exceeds_budget_and_worsened"
	default:
		signal.Status, signal.Reason = routeVerdictUnknown, "candidate_exceeds_budget_without_regression"
	}
}
