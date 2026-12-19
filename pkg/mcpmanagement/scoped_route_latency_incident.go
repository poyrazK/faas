package mcpmanagement

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// RouteLatencyIncident keeps the aggregate comparison and retained request evidence.
type RouteLatencyIncident struct {
	BaselineBasis      string                          `json:"baseline_basis"`
	Baseline           api.DebugRouteLatencyWindow     `json:"baseline"`
	Current            api.DebugRouteLatencyWindow     `json:"current"`
	SampleStatus       string                          `json:"sample_status"`
	Sample             *RouteLatencyRequest            `json:"sample,omitempty"`
	Comparison         *RouteLatencyRequestComparison  `json:"comparison,omitempty"`
	BaselineComparison *RouteLatencyBaselineComparison `json:"baseline_comparison,omitempty"`
	ReleaseDiff        *RouteReleaseDiff               `json:"release_diff,omitempty"`
	StartupBreakdown   *RouteLatencyStartupBreakdown   `json:"startup_breakdown,omitempty"`
	StartupGroup       string                          `json:"startup_group,omitempty"`
	RouteVerdict       string                          `json:"route_verdict,omitempty"`
}

type RouteLatencyRequest struct {
	HTTPStatus        int       `json:"http_status"`
	RetainedLatencyMS int       `json:"retained_latency_ms"`
	ReceivedAt        time.Time `json:"received_at"`
	StartupMS         *int64    `json:"startup_ms,omitempty"`
	GuestMS           *int      `json:"guest_ms,omitempty"`
	Dependency        string    `json:"slowest_dependency,omitempty"`
	DependencyMS      float64   `json:"slowest_dependency_ms,omitempty"`
	SpansTruncated    bool      `json:"spans_truncated,omitempty"`
	Inspect           *Recovery `json:"inspect"`
}

func (m *management) captureLatencyRouteIncident(ctx context.Context, out *scopedIncidentBundle, environment string,
	selector api.DebugRouteSelector, until time.Time, pinned RouteFindingWindow, startupGroup string, capturedHealth *api.AppHealthResponse) bool {
	return m.readLatencyRoute(ctx, out, environment, selector, until, pinned, startupGroup, capturedHealth, true)
}

// Signal scans share all of capture's scope, release and sample-size checks.
// Only an explicit capture follows individual requests, wakes or release diffs.
func (m *management) readLatencyRoute(ctx context.Context, out *scopedIncidentBundle, environment string,
	selector api.DebugRouteSelector, until time.Time, pinned RouteFindingWindow, startupGroup string, capturedHealth *api.AppHealthResponse, enrich bool) bool {
	out.Status, out.Evidence.Status = "partial", "unavailable"
	if capturedHealth == nil {
		out.Health.Status = "not_applicable"
	}
	exact := selector.Method != ""
	groupDiscovery := !exact && startupGroup != ""
	if exact {
		out.Route = &RouteIncident{Selector: selector, Verdict: "inconclusive", Coverage: "unavailable"}
	} else {
		out.RouteSelection = &TopRouteSelection{Status: "insufficient_evidence", Signal: "latency", StartupGroup: startupGroup}
	}
	fail := func(reason, summary string) {
		if exact {
			out.Route.Reason, out.Route.Summary = reason, summary
		} else {
			out.RouteSelection.Reason, out.RouteSelection.Summary = reason, summary
		}
		out.Triage = api.AppHealthTriage{Code: "unconfirmed", Summary: summary}
	}
	coverageFailure := func(reason string) {
		if groupDiscovery {
			switch reason {
			case "latency_samples_insufficient":
				fail(reason, fmt.Sprintf("No comparable route had at least %d observed %s requests in each window.", api.RouteHealthMinLatencyRequests, startupGroup))
				return
			case "no_latency_regression":
				fail(reason, fmt.Sprintf("No route with enough %s traffic crossed the p95 regression threshold.", startupGroup))
				return
			}
		}
		fail(routeLatencyCoverageFailure(reason))
	}
	if !m.requestReadAllowed(out.App, out.AppID) {
		fail("route_access_denied", "Route latency requires per-app request diagnostic access.")
		return false
	}
	var health api.AppHealthResponse
	if capturedHealth == nil {
		health = m.readScopedIncidentHealth(ctx, out, environment)
	} else {
		health = *capturedHealth
	}
	now := time.Now()
	if !health.Current(now) {
		fail("scoped_health_unavailable", "A current health result is needed to identify the serving release.")
		return false
	}
	if until.IsZero() {
		until = api.DebugRouteClientWindowEnd(now)
	}
	readCtx, cancel := context.WithTimeout(ctx, api.MCPIncidentSectionTimeout)
	var report api.DebugRouteDiscovery
	var err error
	switch {
	case exact && startupGroup != "":
		report, err = m.client.GetAppDebugRouteStartupLatencyComparison(readCtx, out.App, environment, selector, startupGroup, until)
		var legacy *api.APIError
		if errors.As(err, &legacy) && legacy.Problem.Status == http.StatusBadRequest {
			// Older servers reject a startup group on an exact route. Their
			// measurements can still be used, subject to the same sample checks.
			report, err = m.client.GetAppDebugRouteLatencyComparison(readCtx, out.App, environment, selector, until)
		}
	case exact:
		report, err = m.client.GetAppDebugRouteLatencyComparison(readCtx, out.App, environment, selector, until)
	case groupDiscovery:
		report, err = m.client.GetAppDebugRouteStartupLatencyDiscovery(readCtx, out.App, environment, startupGroup, until)
	default:
		report, err = m.client.GetAppDebugRouteLatencyDiscovery(readCtx, out.App, environment, until)
	}
	cancel()
	if err != nil {
		if !exact && api.TransientReadError(err) {
			out.RouteSelection.WindowEnd = &until
			if retryAt := api.RetryAfterAt(err, time.Now()); !retryAt.IsZero() {
				out.RouteSelection.RetryAt = &retryAt
			}
			fail(routeDiscoveryTemporarilyUnavailable, "Route latency discovery is temporarily unavailable.")
			return false
		}
		var native *api.APIError
		if errors.As(err, &native) {
			switch native.Problem.Status {
			case http.StatusUnauthorized, http.StatusForbidden, http.StatusPaymentRequired:
				fail("route_access_denied", "The debugger could not read route latency with the current access.")
				return false
			case http.StatusConflict:
				fail("route_scope_unconfirmed", "The selected environment changed during latency discovery.")
				return false
			}
		}
		fail("route_latency_unavailable", "Scoped route latency evidence is unavailable.")
		return false
	}
	if report.AppID != out.AppID || report.Scope != out.Scope || report.EnvironmentID != out.EnvironmentID ||
		(environment != "" && report.ProjectID != out.ProjectID) ||
		(pinned.EnvironmentID != "" && pinned.EnvironmentID != report.EnvironmentID) ||
		!report.WindowEnd.Equal(until) || !report.WindowStart.Equal(until.Add(-api.AppHealthMetricsWindow)) {
		fail("route_scope_unconfirmed", "Route latency did not match the selected scope or window.")
		return false
	}
	if (groupDiscovery || report.StartupGroup != "") && report.StartupGroup != startupGroup {
		fail("route_latency_unavailable", "The telemetry response did not confirm startup-group route discovery.")
		return false
	}
	if report.Coverage != "observed_only" {
		coverageFailure(report.Reason)
		return false
	}
	if len(report.ServingDeploymentIDs) != 1 || !validServingDeploymentIDs(report.ServingDeploymentIDs) ||
		!validServingDeploymentIDs(health.ServingDeploymentIDs) ||
		(pinned.ServingDeploymentIDs != nil && !slices.Equal(report.ServingDeploymentIDs, sortedDeploymentIDs(pinned.ServingDeploymentIDs))) {
		fail("route_scope_unconfirmed", "Route latency did not match the serving release.")
		return false
	}
	if !slices.Equal(report.ServingDeploymentIDs, health.ServingDeploymentIDs) {
		if selection := out.RouteSelection; selection != nil {
			selection.WindowEnd = &report.WindowEnd
			fail(routeServingReleasesChanged, routeServingReleasesChangedSummary)
		} else {
			fail("route_scope_unconfirmed", "Route latency did not match the serving release.")
		}
		return false
	}
	if selection := out.RouteSelection; selection != nil {
		selection.WindowEnd = &report.WindowEnd
	} else {
		out.RequestWindow = &scopedIncidentWindow{Start: report.WindowStart, End: report.WindowEnd}
	}
	finding := report.Latency
	if finding == nil || report.Reason != "" {
		if exact && startupGroup == "" && report.Reason == "latency_samples_insufficient" {
			fail(report.Reason, "Latency comparison needs at least 100 observed requests in each window and a positive baseline p95.")
		} else {
			coverageFailure(report.Reason)
		}
		if !exact && finding == nil && report.Reason == "no_latency_regression" {
			out.RouteSelection.Status = "no_latency_regression"
			out.Status, out.Evidence.Status = "ok", "not_applicable"
		}
		return true
	}
	regressed := finding.Baseline.P95MS > 0 && finding.Current.P95MS > routeLatencyTarget(finding.Baseline.P95MS)
	if !validRouteLatencyFinding(*finding, report) || m.clean(finding.Route.Path) != finding.Route.Path ||
		(exact && finding.Route != selector) || (!exact && !groupDiscovery && !regressed) {
		fail("route_scope_unconfirmed", "The route latency comparison could not be verified.")
		return false
	}
	if startupGroup == "" && finding.Baseline.P95MS == 0 {
		fail("latency_samples_insufficient", "Latency comparison needs at least 100 observed requests in each window and a positive baseline p95.")
		return true
	}
	if finding.Baseline.DeploymentID != finding.Current.DeploymentID {
		ctx, cancel := context.WithTimeout(ctx, api.MCPIncidentSectionTimeout)
		_, err := m.incidentDeployment(ctx, out.AppID, out.Scope, finding.Baseline.DeploymentID)
		cancel()
		if err != nil {
			fail("route_scope_unconfirmed", "The baseline release could not be verified in this environment.")
			return false
		}
	}

	latency := &RouteLatencyIncident{BaselineBasis: finding.BaselineBasis, Baseline: finding.Baseline, Current: finding.Current,
		SampleStatus: "unavailable", StartupBreakdown: projectRouteLatencyStartupBreakdown(*finding), StartupGroup: startupGroup}
	route := &RouteIncident{Selector: finding.Route, Coverage: report.Coverage, Latency: latency}
	if regressed {
		route.Verdict, route.Reason = "regressed", "p95_latency_regression"
		route.Summary = "Observed route p95 latency increased by more than 20%."
	} else {
		route.Verdict, route.Reason = "within_baseline_range", "no_latency_regression"
		route.Summary = "Observed route p95 stayed at or below 120% of baseline."
	}
	if startupGroup != "" {
		latency.RouteVerdict = route.Verdict
		if finding.Baseline.P95MS == 0 {
			latency.RouteVerdict = "inconclusive"
		}
		route.assessStartupGroup()
	}
	if selection := out.RouteSelection; selection != nil {
		if route.Verdict != "regressed" {
			fail("route_scope_unconfirmed", "The selected route did not have a verified startup-group regression.")
			return false
		}
		selection.Status, selection.Reason = "selected", "largest_p95_increase"
		selection.Summary = "Selected the confirmed route with the largest observed p95 increase."
		if groupDiscovery {
			selection.Reason = "largest_startup_p95_increase"
			selection.Summary = fmt.Sprintf("Selected the confirmed route with the largest observed %s p95 increase.", startupGroup)
		}
	}
	out.Route = route
	out.Triage = api.AppHealthTriage{Code: "unconfirmed", Summary: out.Route.Summary, ObservedAt: until.Format(time.RFC3339)}
	out.RequestWindow = &scopedIncidentWindow{Start: finding.Current.WindowStart, End: finding.Current.WindowEnd}
	out.Status = "ok"
	if !enrich {
		return true
	}
	var enrichment sync.WaitGroup
	if out.Route.Verdict == "regressed" && finding.BaselineBasis == "before_rollout" {
		enrichment.Go(func() {
			latency.ReleaseDiff = m.captureLatencyReleaseDiff(ctx, out, latency)
		})
	}
	var slow *api.DebugRequestEvidenceResponse
	sampleWindow, comparable := latency.requestSampleWindow()
	switch {
	case !comparable && latency.StartupBreakdown != nil:
		latency.SampleStatus = "insufficient_traffic"
	case comparable && finding.Sample != nil:
		slow = m.captureSlowRouteRequest(ctx, out, latency, sampleWindow, *finding.Sample, finding.FasterSample)
	case comparable && startupGroup != "" && report.StartupGroup == startupGroup:
		latency.SampleStatus = "no_retained_sample"
	}
	if startupGroup != "" && route.Verdict == "regressed" {
		enrichment.Go(func() {
			latency.BaselineComparison = m.compareRouteLatencyBaseline(ctx, out.requestScope(), route.Selector, latency, slow, finding.BaselineSample)
		})
	}
	if latency.Sample == nil || out.Route.Verdict == "inconclusive" {
		out.Status = "partial"
	}
	if startup := latency.StartupBreakdown; startup.shouldInspectWake() ||
		startupGroup == "cold-start" && (out.Route.Verdict == "regressed" || slow != nil) {
		startup.Wake = m.captureColdStartWake(ctx, out.requestScope(), *finding, slow)
	}
	enrichment.Wait()
	if slow != nil && !slow.SpansTruncated && route.Verdict == "regressed" {
		if timing := matchedPostgresLatency(latency); timing != nil {
			route.postgresCalls = appendPostgresCalls(nil, *slow, 0, "", timing, out.executionMode)
		}
	}
	return true
}

func (l *RouteLatencyIncident) requestSampleWindow() (api.DebugRouteLatencyWindow, bool) {
	window := l.Current
	if l.StartupGroup == "" {
		return window, true
	}
	if l.StartupBreakdown == nil {
		return window, false
	}
	s := l.StartupBreakdown
	cohort := selectStartupCohort(l.StartupGroup, s.Warm.DebugRouteLatencyCohort, s.ColdStart.DebugRouteLatencyCohort)
	if cohort.Current.P95MS == nil {
		return window, false
	}
	window.P95MS = *cohort.Current.P95MS
	return window, true
}

func (r *RouteIncident) assessStartupGroup() {
	group, startup := r.Latency.StartupGroup, r.Latency.StartupBreakdown
	if startup == nil {
		r.Verdict, r.Reason = "inconclusive", "startup_evidence_unavailable"
		r.Summary = fmt.Sprintf("Verified %s measurements are unavailable for the selected windows.", group)
		return
	}
	cohort := selectStartupCohort(group, startup.Warm.DebugRouteLatencyCohort, startup.ColdStart.DebugRouteLatencyCohort)
	verdict := assessRecoveryLatencyCohort(cohort.Baseline, cohort.Current)
	switch verdict.Verdict {
	case "inconclusive":
		r.Verdict, r.Reason = "inconclusive", "startup_samples_insufficient"
		r.Summary = fmt.Sprintf("Latency comparison needs at least %d observed %s requests in each window.", startup.MinimumRequests, group)
	case "still_failing":
		r.Verdict, r.Reason = "regressed", "startup_p95_latency_regression"
		r.Summary = fmt.Sprintf("Observed %s p95 rose from %d ms to %d ms, above the %d ms threshold.", group,
			*cohort.Baseline.P95MS, *cohort.Current.P95MS, *verdict.TargetP95MS)
	default:
		r.Verdict, r.Reason = "within_baseline_range", "no_startup_latency_regression"
		r.Summary = fmt.Sprintf("Observed %s p95 stayed at or below the %d ms threshold.", group, *verdict.TargetP95MS)
	}
}

func validRouteLatencyFinding(finding api.DebugRouteLatencyFinding, report api.DebugRouteDiscovery) bool {
	current := finding.Current
	return len(report.ServingDeploymentIDs) == 1 && current.DeploymentID == report.ServingDeploymentIDs[0] &&
		current.WindowStart.Equal(report.WindowStart) && current.WindowEnd.Equal(report.WindowEnd) &&
		validRouteLatencyComparison(finding.Route, finding.BaselineBasis, finding.Baseline, current)
}

func validRouteLatencyWindow(window api.DebugRouteLatencyWindow) bool {
	return validRouteLatencyWindowForSpan(window, api.AppHealthMetricsWindow)
}

func validRouteLatencyWindowForSpan(window api.DebugRouteLatencyWindow, span time.Duration) bool {
	return validateSegment(window.DeploymentID, "deployment_id") == nil &&
		!window.WindowEnd.IsZero() && window.WindowEnd.Equal(window.WindowEnd.Truncate(time.Minute)) &&
		window.WindowStart.Equal(window.WindowEnd.Add(-span)) &&
		window.RequestCount >= 0 && window.P95MS >= 0 && window.P95MS <= api.MCPRequestMinLatencyMaxMS &&
		(window.RequestCount > 0 || window.P95MS == 0)
}

func validRouteLatencyComparison(route api.DebugRouteSelector, basis string, base, current api.DebugRouteLatencyWindow) bool {
	if !route.Valid() || !validRouteLatencyWindow(base) || !validRouteLatencyWindow(current) ||
		base.WindowEnd.After(current.WindowStart) || base.WindowStart.Before(current.WindowEnd.Add(-api.DebugRouteRolloutLookback)) ||
		base.RequestCount < api.RouteHealthMinLatencyRequests || current.RequestCount < api.RouteHealthMinLatencyRequests {
		return false
	}
	switch basis {
	case "before_rollout":
		return base.DeploymentID != current.DeploymentID
	case "preceding_window":
		return base.DeploymentID == current.DeploymentID && base.WindowEnd.Equal(current.WindowStart)
	}
	return false
}

func routeLatencyCoverageFailure(reason string) (string, string) {
	switch reason {
	case "no_latency_regression":
		return reason, "No comparable route met the latency regression threshold."
	case "latency_samples_insufficient":
		return reason, "No route had enough retained requests in both latency windows."
	case "split_traffic":
		return reason, "Latency could not be compared because traffic was split across releases."
	case "post_rollout_window_pending":
		return reason, "The first full post-rollout window has yet to close."
	case "baseline_expired":
		return reason, "The baseline window is outside debugger retention."
	case "serving_release_mismatch":
		return "route_scope_unconfirmed", "The latency windows did not match the expected releases."
	case "telemetry_incomplete", "route_attribution_incomplete", "serving_releases_unavailable", "serving_period_unconfirmed":
		return routeCoverageFailure(reason)
	}
	return "route_latency_unavailable", "Scoped route latency evidence is unavailable."
}

func (m *management) captureSlowRouteRequest(ctx context.Context, out *scopedIncidentBundle, latency *RouteLatencyIncident,
	window api.DebugRouteLatencyWindow, sample api.DebugRouteLatencySample, faster *api.DebugRouteLatencySample) *api.DebugRequestEvidenceResponse {
	if !validSlowRouteSample(sample, window) {
		return nil
	}
	const source = "gregale_get_request_evidence"
	var retained RouteLatencyRequest
	var slow api.DebugRequestEvidenceResponse
	out.Evidence = m.readScopedIncidentSection(ctx, source, api.MCPIncidentSectionTimeout, api.MCPIncidentEvidenceMaxBytes, func(ctx context.Context) (any, error) {
		ev, err := m.readRouteLatencySample(ctx, out.requestScope(), out.Route.Selector, sample)
		if err != nil {
			return nil, err
		}
		if latency.StartupGroup != "" && ev.Request.ColdBoot != (latency.StartupGroup == "cold-start") {
			return nil, invalid("invalid_response", "retained request did not match the selected startup group")
		}
		retained = projectRouteLatencyRequest(out.App, sample, ev)
		slow = ev
		request := m.projectRequest(requestArgs{App: out.App, RequestID: sample.RequestID}, out.AppID, out.Scope, ev.Request)
		return m.projectRequestEvidence(request, ev, map[string]string{latency.Current.DeploymentID: out.Scope}), nil
	})
	if out.Evidence.Status != "ok" {
		return nil
	}
	latency.Sample, latency.SampleStatus = &retained, "available"
	out.setRequestHandoff(sample.RequestID)
	latency.Comparison = m.compareRouteLatencyRequests(ctx, out.requestScope(), out.Route.Selector, latency, window, slow, faster)
	return &slow
}

func validSlowRouteSample(sample api.DebugRouteLatencySample, window api.DebugRouteLatencyWindow) bool {
	return validRouteLatencySample(sample, window) && sample.LatencyMS >= window.P95MS
}

func validRouteLatencySample(sample api.DebugRouteLatencySample, window api.DebugRouteLatencyWindow) bool {
	return validateRequestID(sample.RequestID) == nil && sample.DeploymentID == window.DeploymentID &&
		sample.Status >= 100 && sample.Status < 600 && sample.LatencyMS >= 0 && sample.LatencyMS <= api.MCPRequestMinLatencyMaxMS &&
		!sample.ReceivedAt.Before(window.WindowStart) && sample.ReceivedAt.Before(window.WindowEnd)
}

func (m *management) readRouteLatencySample(ctx context.Context, target incidentRequestScope, route api.DebugRouteSelector, sample api.DebugRouteLatencySample) (api.DebugRequestEvidenceResponse, error) {
	ev, _, err := m.readIncidentRequest(ctx, target, []string{sample.DeploymentID}, routeSampleAction(sample.DebugRouteRecoveryExample), &route, sample.Status/100)
	if err == nil && (!matchesSingleRouteSample(sample.DebugRouteRecoveryExample, ev.Request) || ev.Request.LatencyMS != sample.LatencyMS) {
		err = invalid("invalid_response", "retained request did not match the selected latency observation")
	}
	return ev, err
}

func projectRouteLatencyRequest(app string, sample api.DebugRouteLatencySample, ev api.DebugRequestEvidenceResponse) RouteLatencyRequest {
	out := RouteLatencyRequest{HTTPStatus: sample.Status, RetainedLatencyMS: sample.LatencyMS, ReceivedAt: sample.ReceivedAt,
		Inspect: RequestEvidenceRecovery(app, sample.RequestID), SpansTruncated: ev.SpansTruncated, StartupMS: recordedStartupMS(ev)}
	if guest := projectRequestGuest(ev.Request); guest.Status == "observed" {
		out.GuestMS = guest.DurationMS
	}
	groups, _ := routeDependencyObservations(ev.Spans)
	for group, observation := range groups {
		label := routeDependencyLabels[group.kind]
		if observation.MaxDurationMS > out.DependencyMS ||
			(observation.MaxDurationMS > 0 && observation.MaxDurationMS == out.DependencyMS && label < out.Dependency) {
			out.Dependency, out.DependencyMS = label, observation.MaxDurationMS
		}
	}
	return out
}

func recordedStartupMS(ev api.DebugRequestEvidenceResponse) *int64 {
	if !ev.Request.ColdBoot || ev.Request.WakeID == "" {
		return nil
	}
	for _, stage := range ev.Correlation.Stages {
		if stage.Phase == "wake" && stage.Status == "observed" && !stage.Approximate &&
			stage.DurationMS > 0 && stage.DurationMS <= int64(api.MCPRequestMinLatencyMaxMS) {
			return new(stage.DurationMS)
		}
	}
	return nil
}
