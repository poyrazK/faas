package mcpmanagement

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// TopRouteSelection reports the result of discovery before capturing one route.
type TopRouteSelection struct {
	Status          string                 `json:"status"`
	RequestedSignal string                 `json:"requested_signal,omitempty"`
	Signal          string                 `json:"signal,omitempty"`
	StartupGroup    string                 `json:"startup_group,omitempty"`
	Reason          string                 `json:"reason"`
	Summary         string                 `json:"summary"`
	WindowEnd       *time.Time             `json:"window_end,omitempty"`
	RetryAt         *time.Time             `json:"retry_at,omitempty"`
	Finding         *api.DebugRouteFinding `json:"finding,omitempty"`
	Checks          []TopRouteSignalCheck  `json:"checks,omitempty"`
}

// TopRouteSignalCheck describes one signal considered during automatic selection.
type TopRouteSignalCheck struct {
	Signal  string `json:"signal"`
	Status  string `json:"status"`
	Reason  string `json:"reason"`
	Summary string `json:"summary"`
}

const routeServingReleasesChanged = "serving_releases_changed"
const routeServingReleasesChangedSummary = "The serving releases changed during capture. Retry with a fresh route discovery window."
const routeHealthTemporarilyUnavailable = "scoped_health_temporarily_unavailable"
const routeCaptureTemporarilyUnavailable = "route_capture_temporarily_unavailable"
const routeDiscoveryTemporarilyUnavailable = "route_discovery_temporarily_unavailable"

func (m *management) captureTopRouteIncident(ctx context.Context, out *scopedIncidentBundle, args appArgs, automatic bool) bool {
	out.Status, out.Evidence.Status = "partial", "unavailable"
	out.Health.Status = "not_applicable"
	report := DebugRouteFindings{Status: "insufficient_evidence", Reason: "route_access_denied",
		Summary: "Route findings require per-app request diagnostic access."}
	var health api.AppHealthResponse
	var until time.Time
	if m.requestReadAllowed(out.App, out.AppID) {
		health = m.readScopedIncidentHealth(ctx, out, args.Environment)
		until = api.DebugRouteClientWindowEnd(time.Now())
		if automatic && out.Health.retryable {
			report = DebugRouteFindings{Status: "insufficient_evidence", Reason: routeHealthTemporarilyUnavailable,
				Summary: "Current scoped health is temporarily unavailable. Retry with a fresh health assessment.", WindowEnd: &until}
		} else {
			report = m.discoverDebugRoutesAt(ctx, args, health, until)
		}
	}
	if !automatic {
		return m.captureTopErrorFinding(ctx, out, args.Environment, report)
	}

	errorCheck := TopRouteSignalCheck{Signal: "errors", Status: report.Status, Reason: cmp.Or(report.Reason, report.Status), Summary: report.Summary}
	if report.Status == "failing_routes" || report.Reason == "serving_period_unconfirmed" || report.Reason == routeServingReleasesChanged ||
		report.Reason == routeDiscoveryTemporarilyUnavailable ||
		report.Reason == "route_access_denied" || report.Reason == "scoped_health_unavailable" || report.Reason == routeHealthTemporarilyUnavailable {
		requestRead := m.captureTopErrorFinding(ctx, out, args.Environment, report)
		selection := out.RouteSelection
		selection.RequestedSignal = "auto"
		if route := out.Route; route != nil && route.Verdict != "failing" {
			selection.Status, selection.Reason, selection.Summary = "insufficient_evidence", route.Reason, route.Summary
			switch {
			case route.captureRetryable:
				selection.Reason = routeCaptureTemporarilyUnavailable
				selection.RetryAt = route.retryAt
			case route.servingReleasesChanged:
				selection.Reason, selection.Summary = routeServingReleasesChanged, routeServingReleasesChangedSummary
			case route.Reason == "route_finding_scope_changed":
				selection.Reason = "route_scope_unconfirmed"
			}
			selection.Finding = nil
		}
		if report.Reason == routeHealthTemporarilyUnavailable {
			selection.RetryAt = out.Health.retryAt
		}
		if selection.Status == "insufficient_evidence" {
			errorCheck.Status, errorCheck.Reason, errorCheck.Summary = selection.Status, selection.Reason, selection.Summary
		}
		selection.Checks = []TopRouteSignalCheck{errorCheck}
		if selection.Status == "selected" {
			selection.Signal = "errors"
		}
		return requestRead
	}

	latencyRead := m.captureLatencyRouteIncident(ctx, out, args.Environment, api.DebugRouteSelector{}, until, RouteFindingWindow{}, "", &health)
	selection := out.RouteSelection
	selection.RequestedSignal = "auto"
	selection.Checks = []TopRouteSignalCheck{errorCheck, {
		Signal: "latency", Status: selection.Status, Reason: selection.Reason, Summary: selection.Summary,
	}}
	selection.Summary = errorCheck.Summary + " " + selection.Summary
	if selection.Status != "selected" {
		selection.Signal = ""
		if report.Status == "no_failing_routes" && selection.Status == "no_latency_regression" {
			selection.Status, selection.Reason = "no_confirmed_regression", "no_confirmed_regression"
		} else {
			selection.Status = "insufficient_evidence"
			if selection.Reason != routeServingReleasesChanged && selection.Reason != routeDiscoveryTemporarilyUnavailable {
				selection.Reason = "route_signals_unconfirmed"
			}
			out.Status, out.Evidence.Status = "partial", "unavailable"
		}
		out.Triage.Summary = selection.Summary
	}
	return report.WindowEnd != nil || latencyRead
}

func (m *management) captureTopErrorFinding(ctx context.Context, out *scopedIncidentBundle, environment string, report DebugRouteFindings) bool {
	selection := &TopRouteSelection{Status: report.Status, Reason: cmp.Or(report.Reason, report.Status),
		Summary: report.Summary, WindowEnd: report.WindowEnd, RetryAt: report.retryAt}
	out.RouteSelection = selection
	out.Triage = api.AppHealthTriage{Code: "unconfirmed", Summary: report.Summary}
	if report.Status == "no_failing_routes" {
		out.Status, out.Evidence.Status = "ok", "not_applicable"
	}
	if report.WindowEnd == nil {
		return false
	}
	out.Triage.ObservedAt = report.WindowEnd.UTC().Format(time.RFC3339)
	// Discovery orders confirmed routes by descending observed 5xx count.
	for _, row := range report.Findings {
		if row.Status != "failing" {
			continue
		}
		selection.Status, selection.Reason = "selected", "highest_observed_5xx"
		selection.Summary = fmt.Sprintf("Selected the confirmed route with the most observed 5xx (%d of %d requests).", row.ServerErrors, row.RequestCount)
		selection.Finding = &row.DebugRouteFinding
		finding := &RouteFindingWindow{WindowEnd: out.Triage.ObservedAt,
			ServingDeploymentIDs: report.ServingDeploymentIDs, EnvironmentID: out.EnvironmentID}
		m.captureRouteIncident(ctx, out, environment, row.Route, *report.WindowEnd, finding)
		if out.Route.Reason == "serving_period_unconfirmed" {
			selection.Status, selection.Reason, selection.Summary = "insufficient_evidence", out.Route.Reason, out.Route.Summary
			selection.Finding = nil
		}
		break
	}
	// Discovery itself returned scoped telemetry, even if capture failed.
	return true
}

// RouteIncident reports the evidence for an explicitly selected route.
type RouteIncident struct {
	Selector          api.DebugRouteSelector    `json:"selector"`
	Verdict           string                    `json:"verdict"`
	Reason            string                    `json:"reason"`
	Summary           string                    `json:"summary"`
	Coverage          string                    `json:"coverage"`
	Observation       *recoveryObservation      `json:"observation,omitempty"`
	FailurePatterns   *RouteFailurePatterns     `json:"failure_patterns,omitempty"`
	RolloutComparison *RouteRolloutComparison   `json:"rollout_comparison,omitempty"`
	VariablesChanged  bool                      `json:"variables_changed,omitempty"`
	InvestigationLead *RouteInvestigationLead   `json:"investigation_lead,omitempty"`
	RequestComparison *RouteRequestComparison   `json:"request_comparison,omitempty"`
	Postgres          *incidentPostgresEvidence `json:"postgres,omitempty"`
	Runtime           *incidentRuntimeEvidence  `json:"runtime,omitempty"`
	Latency           *RouteLatencyIncident     `json:"latency,omitempty"`
	FindingWindow     *RouteFindingWindow       `json:"finding_window,omitempty"`
	Refresh           *Recovery                 `json:"refresh,omitempty"`

	servingReleasesChanged bool
	postgresCalls          []incidentPostgresCall
	captureRetryable       bool
	retryAt                *time.Time
}

// CanRefreshFinding reports when a fresh scan can replace an unavailable finding.
func (r *RouteIncident) CanRefreshFinding() bool {
	return r.FindingWindow != nil && r.Observation == nil && r.Reason != "route_access_denied"
}

func (m *management) captureRouteIncident(ctx context.Context, out *scopedIncidentBundle, environment string, selector api.DebugRouteSelector, until time.Time, finding *RouteFindingWindow) bool {
	route := &RouteIncident{Selector: selector, Verdict: "inconclusive", Coverage: "unavailable", FindingWindow: finding}
	out.Route = route
	if out.Health.Status == "" {
		out.Health.Status = "not_applicable"
	}
	out.Status, out.Evidence.Status = "partial", "unavailable"
	if !m.requestReadAllowed(out.App, out.AppID) {
		route.Reason, route.Summary = "route_access_denied", "Route capture requires per-app request diagnostic access."
		out.Triage = api.AppHealthTriage{Code: "unconfirmed", Summary: route.Summary}
		return false
	}
	if until.IsZero() {
		until = api.DebugRouteClientWindowEnd(time.Now())
	}
	readCtx, cancel := context.WithTimeout(ctx, api.MCPIncidentSectionTimeout)
	evidence, err := m.client.GetAppDebugRouteRecoveryWithOptions(readCtx, out.App, environment, selector, until,
		api.DebugRouteRecoveryOptions{CompareRollout: true, CompareSuccess: true, IncludeRuntime: m.toolNames["gregale_get_scoped_incident_bundle"]})
	cancel()

	environmentID := out.EnvironmentID
	if environment != "" && out.ProjectID != "" && validateSegment(evidence.EnvironmentID, "environment_id") == nil {
		environmentID = cmp.Or(environmentID, evidence.EnvironmentID)
	}
	targetMatches := (environment == "" || environmentID != "") &&
		routeEvidenceTargets(evidence, out.AppID, out.Scope, out.ProjectID, environmentID, selector, until)
	findingScopeMatches := finding == nil || finding.EnvironmentID == "" || finding.EnvironmentID == environmentID
	findingReleasesMatch := finding == nil || slices.Equal(finding.ServingDeploymentIDs, sortedDeploymentIDs(evidence.ServingDeploymentIDs))
	if err != nil || !targetMatches || !findingScopeMatches || !findingReleasesMatch {
		route.servingReleasesChanged = err == nil && targetMatches && findingScopeMatches && !findingReleasesMatch &&
			validServingDeploymentIDs(evidence.ServingDeploymentIDs)
		route.Reason, route.Summary = routeCaptureFailure(err, finding)
		route.captureRetryable = api.TransientReadError(err)
		if retryAt := api.RetryAfterAt(err, time.Now().UTC()); route.captureRetryable && !retryAt.IsZero() {
			route.retryAt = &retryAt
		}
		out.Triage = api.AppHealthTriage{Code: "unconfirmed", Summary: route.Summary}
		return false
	}
	out.EnvironmentID = environmentID
	out.RequestWindow = &scopedIncidentWindow{Start: evidence.WindowStart, End: evidence.WindowEnd}
	route.Observation = observeRecoveryRoute(evidence)
	if route.Observation == nil {
		route.Reason, route.Summary = routeCoverageFailure(evidence.Reason)
		out.Triage = api.AppHealthTriage{Code: "unconfirmed", Summary: route.Summary, ObservedAt: until.Format(time.RFC3339)}
		return true
	}
	route.Coverage = evidence.Coverage
	route.assessObservation()
	code := "unconfirmed"
	switch route.Verdict {
	case "failing":
		code = api.AppHealthTriageRequestErrors
	case "below_threshold":
		code = "healthy"
	}
	out.Triage = api.AppHealthTriage{Code: code, Summary: route.Summary, ObservedAt: until.Format(time.RFC3339)}
	out.Status, out.Evidence.Status = "ok", "not_applicable"
	var samples []api.DebugRouteRecoveryExample
	var primary *api.DebugRequestEvidenceResponse
	var primaryID string
	var enrichment sync.WaitGroup
	if route.Observation.ServerErrors > 0 {
		samples = routeFailureSamples(evidence)
		example := routeFailureExample(evidence)
		if len(samples) > 0 && validRouteFailureExample(evidence, samples[0]) {
			example = &samples[0]
		}
		if example == nil {
			out.Status, out.Evidence.Status = "partial", "unavailable"
		} else {
			primaryID = example.RequestID
			var captured bool
			captured, _, primary = m.captureIncidentRequest(ctx, out, evidence.ServingDeploymentIDs, routeSampleAction(*example), &selector)
			if !captured {
				out.Status = "partial"
			}
		}
		enrichment.Go(func() {
			route.RequestComparison = m.captureRouteRequestComparison(ctx, out.requestScope(), evidence, samples, primary)
		})
	}
	if route.Verdict != "failing" {
		enrichment.Wait()
		return true
	}

	route.RolloutComparison = projectRouteRolloutComparison(evidence)
	var driverChange *api.ReleaseDiffPackage
	enrichment.Go(func() {
		route.RolloutComparison.ReleaseDiff, driverChange = m.captureRouteReleaseDiff(ctx, out, route.RolloutComparison)
	})
	sampling := m.captureRouteFailurePatterns(ctx, out.requestScope(), evidence, samples, primaryID, primary, "")
	route.FailurePatterns = sampling.patterns
	enrichment.Wait()
	route.InvestigationLead = routeInvestigationLead(sampling, route.RequestComparison, route.RolloutComparison.ReleaseDiff, driverChange, out.Recovery)
	route.postgresCalls = sampling.postgresCalls
	if m.toolNames["gregale_get_scoped_incident_bundle"] {
		route.Runtime = correlateIncidentRuntime(out.requestScope(), evidence, sampling, route.RequestComparison)
	}
	return true
}

func routeCaptureFailure(err error, finding *RouteFindingWindow) (string, string) {
	if finding != nil {
		if err == nil {
			return "route_finding_scope_changed", "The original route window, environment, or serving releases could not be verified."
		}
		var native *api.APIError
		if errors.As(err, &native) {
			switch native.Problem.Status {
			case http.StatusBadRequest:
				if native.Problem.LimitKind == "debug_route_retention_seconds" {
					return "route_finding_window_expired", "The original route window is outside debugger retention."
				}
			case http.StatusConflict:
				return "route_finding_scope_changed", "The original environment could not be verified."
			case http.StatusUnauthorized, http.StatusForbidden, http.StatusPaymentRequired:
				return "route_access_denied", "The debugger could not read the original window with the current access."
			}
		}
		return "route_finding_unavailable", "Request counts for the original route window are unavailable."
	}
	return routeCoverageFailure("")
}

func (r *RouteIncident) assessObservation() {
	o := r.Observation
	switch {
	case o.failing():
		r.Verdict, r.Reason, r.Summary = "failing", "http_5xx_threshold_met", "Requests on this route meet the recurring 5xx failure threshold."
	case o.RequestCount < api.AppHealthMinRequests:
		r.Reason, r.Summary = "insufficient_traffic", "Too few requests were observed to assess this route."
	case *o.ErrorRatePct >= api.AppHealthWarningErrorRatePct:
		r.Reason, r.Summary = "insufficient_error_samples", "The observed 5xx rate on this route is elevated with too few failures to confirm it."
	default:
		r.Verdict, r.Reason, r.Summary = "below_threshold", "http_5xx_below_threshold", "Enough requests were observed on this route and its 5xx rate is below the threshold."
	}
}
