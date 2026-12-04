package apidserver

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func routeReleaseReviewQuery(raw, candidate string) (url.Values, string, *api.Problem) {
	query, err := url.ParseQuery(raw)
	if err != nil {
		return nil, "", api.ErrValidation("invalid route review query")
	}
	selector := url.Values{}
	for key, values := range query {
		if len(values) != 1 || values[0] == "" {
			return nil, "", api.ErrValidation("each route review parameter must have one value")
		}
		switch key {
		case "scope", "environment":
			selector[key] = values
		case "baseline", "since", "until":
		default:
			return nil, "", api.ErrValidation("unknown route review parameter")
		}
	}
	baseline := query.Get("baseline")
	if !canonicalReviewDeploymentID(candidate) || (baseline != "" && (!canonicalReviewDeploymentID(baseline) || baseline == candidate)) {
		return nil, "", api.ErrValidation("select different releases by canonical deployment UUID")
	}
	return selector, baseline, nil
}

func canonicalReviewDeploymentID(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed != uuid.Nil && parsed.String() == id
}

func (s *server) getAppRouteReleaseReview(w http.ResponseWriter, r *http.Request, acct state.Account) {
	limits := api.MustLimitsFor(acct.Plan)
	if !limits.DebugTelemetryEnabled {
		api.WriteProblem(w, api.ErrPlanFeatureGated("analytics", acct.Plan))
		return
	}
	id := r.PathValue("id")
	selector, baseline, problem := routeReleaseReviewQuery(r.URL.RawQuery, id)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	target, ok := s.loadRouteReleaseReviewTarget(w, r, acct, selector, false)
	if !ok {
		return
	}
	retention := time.Duration(limits.DebugTelemetryRetentionDays) * 24 * time.Hour
	if baseline == "" || !r.URL.Query().Has("until") {
		target.projectCanary, problem = s.readRouteReviewProjectCanary(r.Context(), target)
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	window, err := routeReleaseReviewWindow(r, target, time.Now().UTC().Truncate(time.Microsecond), retention)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	out, problem := s.readAppRouteReleaseReview(r.Context(), acct, target, baseline, window, nil)
	if problem == nil {
		problem = s.scopedTelemetryIdentity(r.Context(), acct, target.app, target.env)
	}
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if len(out.Routes) > 0 && !out.Until.After(window.AsOf.Add(-api.RouteReleaseEvidenceSettleLag)) {
		out.EvidenceSHA256, err = routeReviewEvidenceDigest(out.Evidence())
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not prepare route review evidence"))
			return
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

type routeReleaseReviewTarget struct {
	app           state.App
	env           state.ProjectEnvironment
	scope         string
	candidate     state.Deployment
	projectCanary *state.ProjectCanaryTrafficWindow
}

func (s *server) loadRouteReleaseReviewTarget(w http.ResponseWriter, r *http.Request, acct state.Account, selector url.Values, includeCleared bool) (routeReleaseReviewTarget, bool) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return routeReleaseReviewTarget{}, false
	}
	app, env, scope, _, problem := s.telemetryEnvironmentFor(w, r, acct, app, selector, true)
	if problem != nil {
		api.WriteProblem(w, problem)
		return routeReleaseReviewTarget{}, false
	}
	candidate, ok := s.loadRouteReleaseReviewCandidate(w, r, app.ID, includeCleared)
	if !ok {
		return routeReleaseReviewTarget{}, false
	}
	return routeReleaseReviewTarget{app: app, env: env, scope: scope, candidate: candidate}, true
}

func (s *server) loadRouteReleaseReviewCandidate(w http.ResponseWriter, r *http.Request, appID string, includeCleared bool) (state.Deployment, bool) {
	candidate, err := s.store.DeploymentByID(r.Context(), r.PathValue("id"))
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.ErrCapacity("release could not be read"))
		return state.Deployment{}, false
	}
	if err != nil || candidate.AppID != appID || (candidate.DeletedAt != nil && !includeCleared) {
		s.notFound(w, "release not found")
		return state.Deployment{}, false
	}
	return candidate, true
}

func routeReleaseReviewWindow(r *http.Request, target routeReleaseReviewTarget, now time.Time, retention time.Duration) (requestAnalyticsWindow, error) {
	query := r.URL.Query()
	explicitUntil := query.Has("until")
	end := routeReviewRolloutEnd(target.candidate)
	var graphStart time.Time
	if graph := target.projectCanary; graph != nil {
		end = graph.EndedAt
		if end != nil && !end.After(now) {
			graphStart = graph.StartedAt
		}
	}
	if !explicitUntil {
		until := now.Add(-api.RouteReleaseEvidenceSettleLag)
		if end != nil && !end.After(now) {
			until = *end
			if settled := now.Add(-api.RequestAnalyticsSettleLag); settled.Before(until) {
				until = settled
			}
		}
		r = r.Clone(r.Context())
		// Resolve relative starts against the whole-minute end returned to the client.
		query.Set("until", until.UTC().Truncate(time.Minute).Format(time.RFC3339))
		r.URL.RawQuery = query.Encode()
	}
	window, err := parseRequestAnalyticsWindowInput(r, now, retention, "24h")
	if err != nil {
		return window, err
	}
	if !explicitUntil && window.From.Before(graphStart) {
		// An absolute start is an explicit selection. Relative lookbacks
		// for a closed graph canary stay within its shared traffic interval.
		if _, err := time.Parse(time.RFC3339Nano, window.RequestedSince); err != nil {
			window.From = graphStart
		}
	}
	// Report and sign the same whole admission minutes used by the queries.
	window.From, window.Until = wholeRouteMinutes(window.From, window.Until)
	if !window.Until.After(window.From) {
		return window, errors.New("select a route review window with at least one whole UTC minute")
	}
	window.Since = window.Until.Sub(window.From)
	return window, nil
}

func (s *server) readAppRouteReleaseReview(ctx context.Context, acct state.Account, target routeReleaseReviewTarget, baseline string, window requestAnalyticsWindow, measurements *state.RouteReleaseMeasurements) (api.RouteReleaseReview, *api.Problem) {
	app, env, scope, candidate := target.app, target.env, target.scope, target.candidate
	out := api.RouteReleaseReview{AppID: app.ID, EnvironmentID: env.ID, Scope: scope, From: window.From, Until: window.Until,
		CandidateDeployment: candidate.ID, Routes: []api.RouteReleaseReviewRow{}}
	reader, ok := s.store.(routeReleaseReader)
	if !ok {
		return out, api.ErrCapacity("route release review is unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, api.RouteAnalyticsQueryTimeout)
	defer cancel()
	explicitBaseline := baseline != ""
	if !explicitBaseline {
		selected, problem := s.routeReviewTrafficBaseline(ctx, acct, target, window)
		if problem != nil {
			return out, problem
		}
		baseline = selected
	}
	rows, err := loadRouteTrafficReleaseRows(ctx, reader, acct.ID, app.ID, env.ID, scope, baseline, candidate.ID, window.Until)
	if err != nil {
		return out, routeAnalyticsProblem(err, "route release history")
	}
	foundCandidate, foundBaseline := false, false
	for _, row := range rows {
		foundCandidate = foundCandidate || row.ID == candidate.ID
		foundBaseline = foundBaseline || row.ID == baseline
	}
	if !foundCandidate || (explicitBaseline && !foundBaseline) {
		return out, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Release not found", "Both releases must belong to the selected app and environment and have served traffic")
	}
	out.Releases = routeTrafficReleaseMarkers(rows)
	if !foundBaseline {
		out.Reason = "baseline_unavailable"
		return out, nil
	}
	out.BaselineDeployment = baseline
	return s.readBudgetedRouteReview(ctx, reader, acct.ID, out, window, measurements)
}

func (s *server) routeReviewTrafficBaseline(ctx context.Context, acct state.Account, target routeReleaseReviewTarget, window requestAnalyticsWindow) (string, *api.Problem) {
	if problem := s.verifyRouteReviewCandidate(ctx, acct, target); problem != nil {
		return "", problem
	}
	whole := wholeSettledRouteTrafficWindow(window, api.RequestAnalyticsSettleLag)
	if !whole.Until.After(whole.From) {
		return "", nil
	}
	reader, ok := s.store.(routeReleaseWindowReader)
	if !ok {
		return "", api.ErrCapacity("canary traffic history is unavailable")
	}
	rows, err := readRouteReviewServingOverlap(ctx, reader, acct, target, whole.From, whole.Until, window.AsOf)
	if err != nil {
		return "", routeAnalyticsProblem(err, "canary traffic history")
	}
	if len(rows) == 1 {
		return rows[0].BaselineID, nil
	}
	return "", nil
}

func (s *server) readBudgetedRouteReview(ctx context.Context, reader routeReleaseReader, accountID string, out api.RouteReleaseReview, window requestAnalyticsWindow, measurements *state.RouteReleaseMeasurements) (api.RouteReleaseReview, *api.Problem) {
	policy, problem := s.readRouteReleaseBudget(ctx, accountID, out.AppID, out.Scope, out.EnvironmentID)
	if problem != nil {
		return out, problem
	}
	routes := budgetedRouteSelections(policy.Config)
	if len(routes) == 0 {
		out.Reason = "budgets_unconfigured"
		return out, nil
	}
	complete, gaps, err := readRouteReleaseCoverage(ctx, reader, out.AppID, window)
	if err != nil {
		return out, routeAnalyticsProblem(err, "route review telemetry coverage")
	}
	complete, gaps = coverageUnknownVerdict(complete, gaps)
	rows, reason, problem := s.readRouteReleaseOverlap(ctx, accountID, out.AppID, out.Scope, out.BaselineDeployment, out.CandidateDeployment, window, routes, complete, measurements)
	if problem != nil {
		return out, problem
	}
	for i, route := range routes {
		verdict := releaseRouteVerdict(policy, route, rows[i], reason, out.BaselineDeployment, out.CandidateDeployment, gaps)
		out.Routes = append(out.Routes, routeReleaseReviewRow(route, verdict, rows[i], out.BaselineDeployment))
	}
	sort.Slice(out.Routes, func(i, j int) bool {
		a, b := out.Routes[i], out.Routes[j]
		if first, second := routeReviewStatusRank(a.Verdict.Status), routeReviewStatusRank(b.Verdict.Status); first != second {
			return first < second
		}
		if a.Method != b.Method {
			return a.Method < b.Method
		}
		return a.Path < b.Path
	})
	return out, nil
}

func budgetedRouteSelections(config api.RouteMonitorConfig) []api.RouteMonitorRoute {
	var routes []api.RouteMonitorRoute
	if config.Enabled {
		for _, route := range config.Routes {
			if routeReleaseBudgetHasSignal(route) {
				routes = append(routes, route)
			}
		}
	}
	return routes
}

func routeReleaseReviewRow(route api.RouteMonitorRoute, verdict api.RouteReleaseVerdict, rows []sqlc.ReadRouteReleaseOverlapRow, baselineID string) api.RouteReleaseReviewRow {
	review := api.RouteReleaseReviewRow{Method: route.Method, Path: route.Path, Verdict: verdict}
	if len(rows) != 2 || verdict.SharedMinutes < api.RouteHealthWindows {
		return review
	}
	baseline, candidate := rows[0], rows[1]
	if baseline.DeploymentID != baselineID {
		baseline, candidate = candidate, baseline
	}
	if routeReleaseSignalGap("server_error_rate_pct", api.RouteHealthMinRequests, baseline, candidate) == "" {
		left, right := routeReleaseSignalValues("server_error_rate_pct", baseline, candidate)
		review.ErrorRateDeltaPP = new(right - left)
	}
	if routeReleaseSignalGap("p95_ms", api.RouteHealthMinLatencyRequests, baseline, candidate) == "" {
		left, right := routeReleaseSignalValues("p95_ms", baseline, candidate)
		review.P95DeltaMS = new(right - left)
	}
	return review
}

func routeReviewStatusRank(status string) int {
	switch status {
	case routeVerdictRegressed:
		return 0
	case routeVerdictUnknown:
		return 1
	default:
		return 2
	}
}
