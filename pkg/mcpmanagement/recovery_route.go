package mcpmanagement

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type recoveryRouteBaseline struct {
	Selector      api.DebugRouteSelector         `json:"selector"`
	Observation   recoveryObservation            `json:"observation"`
	FailureSignal *recoveryFailureSignalBaseline `json:"failure_signal,omitempty"`
	Runtime       *RecoveryRuntimeSample         `json:"runtime,omitempty"`
}

func incidentRouteSelector(method, label string) api.DebugRouteSelector {
	path, ok := strings.CutPrefix(label, method+" ")
	if !ok {
		return api.DebugRouteSelector{}
	}
	return api.DebugRouteSelector{Method: method, Path: path}
}

func (r *recoveryRouteBaseline) valid(app recoveryObservation) bool {
	o := &r.Observation
	o.setRate()
	// Account for minute rounding, the client window delay, and an app
	// assessment stamped just ahead of the client.
	maxDelay := time.Minute + api.DebugRouteClientWindowDelay + api.AppHealthClockSkewAllowance
	return r.Selector.Valid() && o.valid() && o.failing() && (r.FailureSignal == nil || r.FailureSignal.valid(*o)) &&
		(r.Runtime == nil || r.Runtime.valid(*o)) &&
		o.EvaluatedAt.Equal(o.MetricsAsOf.Truncate(time.Minute)) &&
		o.MetricsAsOf.Equal(o.EvaluatedAt) && !o.MetricsAsOf.After(app.MetricsAsOf) &&
		app.MetricsAsOf.Sub(o.MetricsAsOf) < maxDelay &&
		slices.Equal(sortedDeploymentIDs(o.ServingDeploymentIDs), sortedDeploymentIDs(app.ServingDeploymentIDs))
}

func (m *management) captureRecoveryRoute(ctx context.Context, baseline *recoveryBaseline, route api.DebugRouteSelector, environment string) *recoveryRouteBaseline {
	if baseline.Observation == nil || !m.requestReadAllowed(baseline.App, baseline.AppID) {
		return nil
	}
	until := baseline.Observation.MetricsAsOf.Truncate(time.Minute)
	if latest := api.DebugRouteClientWindowEnd(time.Now()); latest.Before(until) {
		until = latest
	}
	ctx, cancel := context.WithTimeout(ctx, api.MCPIncidentSectionTimeout)
	defer cancel()
	evidence, err := m.client.GetAppDebugRouteRecovery(ctx, baseline.App, environment, route, until)
	if err != nil || !routeEvidenceMatches(evidence, baseline.AppID, baseline.Scope, baseline.ProjectID, baseline.EnvironmentID, route, until, baseline.Observation.ServingDeploymentIDs) {
		return nil
	}
	observation := observeRecoveryRoute(evidence)
	if observation == nil {
		return nil
	}
	saved := &recoveryRouteBaseline{Selector: route, Observation: *observation}
	if !saved.valid(*baseline.Observation) {
		return nil
	}
	return saved
}

func (m *management) assessRouteRecovery(ctx context.Context, out *RecoveryVerification, health api.AppHealthResponse, environment, executionMode string, now time.Time) error {
	out.ServingDeploymentIDs = health.ServingDeploymentIDs
	if !m.requestReadAllowed(out.App, out.AppID) {
		out.inconclusive("route_access_denied", "Route verification requires per-app request diagnostic access.")
		return nil
	}
	if !health.Current(now) {
		out.inconclusive("stale_health", "The scoped health assessment has expired.")
		return nil
	}
	if !out.validChange() {
		return nil
	}
	until := api.DebugRouteClientWindowEnd(now)
	if until.Add(-api.AppHealthMetricsWindow).Before(out.Change.At) {
		out.inconclusive("post_change_window_pending", "Wait for a full route request window after the recorded change.")
		return nil
	}
	readCtx, cancel := context.WithTimeout(ctx, api.MCPIncidentSectionTimeout)
	trackRuntime := out.runtimeComparison != nil && len(health.ServingDeploymentIDs) == 1
	evidence, err := m.client.GetAppDebugRouteRecoveryWithOptions(readCtx, out.App, environment, *out.Route, until,
		api.DebugRouteRecoveryOptions{IncludeRuntime: trackRuntime, CompareSuccess: trackRuntime})
	cancel()
	if recoveryReadBlocked(err) {
		return err
	}
	if api.TransientReadError(err) {
		out.inconclusive("route_evidence_temporarily_unavailable", "Route request evidence is temporarily unavailable.")
		out.keepLaterRetry(api.RetryAfterAt(err, time.Now()))
		return nil
	}
	if err != nil || !routeEvidenceMatches(evidence, out.AppID, out.Scope, out.ProjectID, out.EnvironmentID, *out.Route, until, health.ServingDeploymentIDs) {
		out.inconclusive("route_evidence_unavailable", "Route request evidence covering the current serving releases is unavailable.")
		return nil //nolint:nilerr // An advisory telemetry outage is part of the typed verification result.
	}
	out.Current = observeRecoveryRoute(evidence)
	if out.Current == nil {
		out.inconclusive(routeCoverageFailure(evidence.Reason))
		return nil
	}
	if out.Current.RequestCount < api.AppHealthMinRequests && !out.Current.failing() {
		if len(health.ServingDeploymentIDs) == 1 {
			evidence, err = m.extendRouteRecoveryWindow(ctx, out, environment, evidence, api.DebugRouteRecoveryOptions{}, checkErrorRecoveryExtension)
			if err != nil {
				return err
			}
			out.Current = observeRecoveryRouteWindow(evidence, evidence.WindowEnd.Sub(evidence.WindowStart))
		} else {
			out.WindowExtension = &RecoveryWindowExtension{StopReason: RecoveryWindowStopSplitTraffic}
		}
	}
	out.CurrentWindow = &scopedIncidentWindow{Start: evidence.WindowStart, End: evidence.WindowEnd}
	out.Coverage = evidence.Coverage
	out.assessCounts()
	if out.Verdict == "still_failing" {
		for _, sample := range routeFailureSamples(evidence) {
			if validRouteFailureExample(evidence, sample) {
				out.Recovery = RequestEvidenceRecovery(out.App, sample.RequestID)
				break
			}
		}
	}
	m.assessRecoverySamples(ctx, out, evidence, executionMode)
	return nil
}

func checkErrorRecoveryExtension(extended, _ api.DebugRouteRecoveryEvidence) (bool, RecoveryWindowStopReason) {
	observed := observeRecoveryRouteWindow(extended, extended.WindowEnd.Sub(extended.WindowStart))
	if observed == nil {
		return false, RecoveryWindowStopInconsistentCounts
	}
	return observed.RequestCount >= api.AppHealthMinRequests || observed.failing(), ""
}

func routeEvidenceMatches(e api.DebugRouteRecoveryEvidence, app, scope, project, environment string, route api.DebugRouteSelector, until time.Time, deployments []string) bool {
	return routeEvidenceTargets(e, app, scope, project, environment, route, until) &&
		slices.Equal(sortedDeploymentIDs(e.ServingDeploymentIDs), sortedDeploymentIDs(deployments))
}

func routeEvidenceTargets(e api.DebugRouteRecoveryEvidence, app, scope, project, environment string, route api.DebugRouteSelector, until time.Time) bool {
	return routeEvidenceTargetsWindow(e, app, scope, project, environment, route, until, api.AppHealthMetricsWindow)
}

func routeEvidenceTargetsWindow(e api.DebugRouteRecoveryEvidence, app, scope, project, environment string, route api.DebugRouteSelector, until time.Time, span time.Duration) bool {
	return e.AppID == app && e.Scope == scope && e.EnvironmentID == environment &&
		(scope == api.DefaultEnvScope || e.ProjectID == project) && e.Route == route &&
		e.WindowEnd.Equal(until) && e.WindowStart.Equal(until.Add(-span))
}

func routeFailureExample(e api.DebugRouteRecoveryEvidence) *api.DebugRouteRecoveryExample {
	if example := e.Example; example != nil && validRouteFailureExample(e, *example) {
		return example
	}
	return nil
}

func validRouteFailureExample(e api.DebugRouteRecoveryEvidence, example api.DebugRouteRecoveryExample) bool {
	return validateRequestID(example.RequestID) == nil && slices.Contains(e.ServingDeploymentIDs, example.DeploymentID) &&
		example.Status >= 500 && example.Status < 600 &&
		!example.ReceivedAt.Before(e.WindowStart) && example.ReceivedAt.Before(e.WindowEnd)
}

func routeCoverageFailure(reason string) (string, string) {
	switch reason {
	case "route_attribution_incomplete":
		return "route_attribution_incomplete", "Some requests for this method could not be attributed to a route."
	case "telemetry_incomplete":
		return "route_telemetry_incomplete", "Request telemetry has a known coverage gap in the route window."
	case "serving_period_unconfirmed":
		return reason, "Wait for the routing handoff and a full request window at the confirmed traffic weights."
	default:
		return "route_evidence_unavailable", "Fresh request counts for the affected route are unavailable."
	}
}

func observeRecoveryRoute(e api.DebugRouteRecoveryEvidence) *recoveryObservation {
	return observeRecoveryRouteWindow(e, api.AppHealthMetricsWindow)
}

func observeRecoveryRouteWindow(e api.DebugRouteRecoveryEvidence, span time.Duration) *recoveryObservation {
	if e.Coverage != "observed_only" || e.Reason != "" {
		return nil
	}
	o := &recoveryObservation{ServingDeploymentIDs: e.ServingDeploymentIDs, EvaluatedAt: e.WindowEnd, MetricsAsOf: e.WindowEnd,
		WindowSeconds: int(e.WindowEnd.Sub(e.WindowStart) / time.Second), RequestCount: e.RequestCount, ServerErrors: e.ServerErrors}
	if !o.validForWindow(span) {
		return nil
	}
	o.setRate()
	return o
}
