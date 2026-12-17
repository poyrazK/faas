package mcpmanagement

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	scanIncidentSignalsTool = "gregale_scan_incidents"
	incidentSignalsView     = "incident-signals"
)

type incidentSignals struct {
	App                  string             `json:"app"`
	AppID                string             `json:"app_id"`
	Scope                string             `json:"scope"`
	ProjectID            string             `json:"project_id,omitempty"`
	EnvironmentID        string             `json:"environment_id,omitempty"`
	ResourceURI          string             `json:"resource_uri"`
	Status               string             `json:"status"`
	Partial              bool               `json:"partial"`
	WindowEnd            time.Time          `json:"window_end"`
	RouteFreshness       *incidentFreshness `json:"route_freshness"`
	ServingDeploymentIDs []string           `json:"serving_deployment_ids,omitempty"`
	Checks               []signalCheck      `json:"checks"`
	Findings             []incidentSignal   `json:"findings"`
	FollowUp             []incidentSignal   `json:"follow_up,omitempty"`
	recheckErrors        bool
	recheckLatency       bool
	sparseErrors         map[api.DebugRouteSelector]bool
}

type signalCheck struct {
	Signal string `json:"signal"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

type incidentSignal struct {
	Kind         string                  `json:"kind"`
	Route        *api.DebugRouteSelector `json:"route,omitempty"`
	DeploymentID string                  `json:"deployment_id,omitempty"`
	RequestCount int64                   `json:"request_count,omitempty"`
	ServerErrors int64                   `json:"server_errors,omitempty"`
	BeforeP95MS  int                     `json:"before_p95_ms,omitempty"`
	P95MS        int                     `json:"p95_ms,omitempty"`
	IncidentID   string                  `json:"incident_id"`
	Severity     string                  `json:"severity"`
	Trend        string                  `json:"trend"`
	NextAction   string                  `json:"next_action"`
	Previous     *incidentMeasurement    `json:"previous,omitempty"`
	Reason       string                  `json:"reason,omitempty"`
	Capture      *Recovery               `json:"capture,omitempty"`
	anchor       incidentChange
}

func (m *management) scanIncidentSignals(ctx context.Context, args appArgs) (any, error) {
	return m.readIncidentSignals(ctx, args, nil)
}

func (m *management) readIncidentSignals(ctx context.Context, args appArgs, pin *resourceSubscription) (*guardedRead, error) {
	if (args.Project == "") != (args.Environment == "") {
		return nil, invalid("invalid_argument", "provide project and environment together for a named scope")
	}
	app, env, err := m.scopedIncidentTarget(ctx, args)
	if err != nil {
		return nil, err
	}
	projectID := cmp.Or(env.ProjectID, app.ProjectID)
	if pin != nil && (app.ID != pin.appID || projectID != pin.projectID || env.ID != pin.environmentID) {
		return nil, invalid("identity_changed", "the incident signal subscription target changed")
	}
	if !m.requestReadAllowed(args.App, app.ID) {
		return nil, invalid("request_access_denied", "incident signals require per-app request diagnostic consent")
	}
	health, err := m.scopedHealth(ctx, args)
	if err != nil {
		return nil, err
	}
	if health.AppID != app.ID || health.Scope != normalizedScope(args.Environment) || health.EnvironmentID != env.ID ||
		(env.ID != "" && health.ProjectID != projectID) {
		return nil, invalid("invalid_response", "health does not match the incident signal scope")
	}
	prefix := "gregale://default/apps/"
	if args.Environment != "" {
		prefix = "gregale://projects/" + args.Project + "/environments/" + args.Environment + "/apps/"
	}
	now := time.Now().UTC()
	out := &incidentSignals{App: args.App, AppID: app.ID, Scope: health.Scope, ProjectID: projectID, EnvironmentID: env.ID,
		ResourceURI: prefix + args.App + "/" + incidentSignalsView, WindowEnd: api.DebugRouteClientWindowEnd(now),
		Findings: []incidentSignal{}, Status: "inconclusive"}
	if health.Current(now) && validServingDeploymentIDs(health.ServingDeploymentIDs) {
		out.ServingDeploymentIDs = sortedDeploymentIDs(health.ServingDeploymentIDs)
	}
	out.checkHealth(args, health, now)
	m.checkIncidentRoutes(ctx, out, args, health)
	frame, err := m.trackIncidentSignals(ctx, out, args)
	if err != nil {
		return nil, err
	}
	if len(out.Findings) > 0 || out.Status == "detected" {
		out.Status = "detected"
	} else if !out.Partial {
		out.Status = "no_signals"
	}
	return &guardedRead{value: out, check: func(ctx context.Context) error {
		current, currentEnv, err := m.scopedIncidentTarget(ctx, args)
		if err != nil {
			return err
		}
		if current.ID != app.ID || current.ProjectID != app.ProjectID || currentEnv.ID != env.ID ||
			currentEnv.ProjectID != env.ProjectID || !m.requestReadAllowed(args.App, app.ID) {
			return invalid("app_access_denied", "incident signal scope or diagnostic consent changed during the scan")
		}
		out.RouteFreshness = incidentWindowFreshness(out.WindowEnd, time.Now())
		m.incidentHistory.commit(frame)
		return nil
	}}, nil
}

func (out *incidentSignals) checkHealth(args appArgs, health api.AppHealthResponse, now time.Time) {
	triage := health.CurrentTriage(now)
	check := signalCheck{Signal: "health", Status: "inconclusive", Reason: triage.Code}
	switch triage.Code {
	case "healthy", "idle":
		check.Status = "clear"
	case api.AppHealthTriageRequestErrors, api.AppHealthTriageFailedRelease, "health_check_failed":
		check.Status = "detected"
		input := map[string]any{"app": args.App}
		if args.Environment != "" {
			input["project"], input["environment"] = args.Project, args.Environment
		}
		finding := incidentSignal{Kind: triage.Code, Capture: &Recovery{Action: "capture", Tool: "gregale_get_scoped_incident_bundle",
			Arguments: input, Toolsets: []string{ToolsetDiagnose}}}
		if triage.Code == api.AppHealthTriageRequestErrors {
			if o := observeRecoveryRequests(health, now); o != nil && o.failing() {
				finding.RequestCount, finding.ServerErrors = o.RequestCount, o.ServerErrors
			}
		}
		if triage.Code == api.AppHealthTriageFailedRelease && validateSegment(health.LatestDeploymentID, "deployment_id") == nil {
			finding.DeploymentID = health.LatestDeploymentID
		}
		out.Findings = append(out.Findings, finding)
	default:
		out.Partial = true
		check.Reason = "health_unconfirmed"
	}
	out.Checks = append(out.Checks, check)
}

func (m *management) checkIncidentRoutes(ctx context.Context, out *incidentSignals, args appArgs, health api.AppHealthResponse) {
	healthComplete := !out.Partial
	errors := m.discoverDebugRoutesAt(ctx, args, health, out.WindowEnd)
	out.Checks = append(out.Checks, signalCheck{Signal: "errors", Status: errors.Status, Reason: errors.Reason})
	out.Partial = out.Partial || errors.Truncated || errors.AttributionIncomplete || errors.Status == "insufficient_evidence"
	samplesOnly := errors.Status != "insufficient_evidence" || errors.Reason == "route_samples_insufficient"
	for _, row := range errors.Findings {
		if row.Status == "failing" && row.Capture != nil {
			out.Findings = append(out.Findings, incidentSignal{Kind: "route_5xx", Route: &row.Route,
				RequestCount: row.RequestCount, ServerErrors: row.ServerErrors, Capture: row.Capture})
		} else {
			out.Partial = true
			switch row.Reason {
			case "insufficient_traffic", "insufficient_error_samples":
				if out.sparseErrors == nil {
					out.sparseErrors = make(map[api.DebugRouteSelector]bool)
				}
				out.sparseErrors[row.Route] = true
			default:
				samplesOnly = false
			}
		}
	}
	// Check latency even when another route has recurring 5xx. Do not continue
	// through a scope change, denied read or backend backoff.
	switch errors.Reason {
	case "route_access_denied", "scoped_health_unavailable", "route_scope_unconfirmed", routeServingReleasesChanged,
		"serving_period_unconfirmed", routeDiscoveryTemporarilyUnavailable:
		out.Checks = append(out.Checks, signalCheck{Signal: "latency", Status: "skipped", Reason: errors.Reason})
		return
	}
	bundle := &scopedIncidentBundle{App: args.App, AppID: out.AppID, Scope: out.Scope, ProjectID: out.ProjectID, EnvironmentID: out.EnvironmentID}
	confirmed := m.readLatencyRoute(ctx, bundle, args.Environment, api.DebugRouteSelector{}, out.WindowEnd, RouteFindingWindow{}, "", &health, false)
	selection := bundle.RouteSelection
	// Only sample shortages are independent. Unverified scope, denied reads
	// and backend backoff still stop all follow-up requests.
	if confirmed && healthComplete && samplesOnly && !errors.Truncated && !errors.AttributionIncomplete {
		// Sparse 5xx evidence applies to the exact method and path. Other
		// routes still need their own full-window measurement to resolve.
		out.recheckLatency = selection.Status == "selected" || selection.Status == "no_latency_regression"
		out.recheckErrors = out.recheckLatency || selection.Reason == "latency_samples_insufficient"
	}
	out.Checks = append(out.Checks, signalCheck{Signal: "latency", Status: selection.Status, Reason: selection.Reason})
	if selection.Status != "selected" {
		out.Partial = out.Partial || selection.Status != "no_latency_regression"
		return
	}
	route := bundle.Route
	latency := route.Latency
	capture := captureRouteFinding(args, route.Selector, RouteFindingWindow{WindowEnd: out.WindowEnd.Format(time.RFC3339),
		EnvironmentID: out.EnvironmentID, ServingDeploymentIDs: out.ServingDeploymentIDs})
	capture.Arguments["signal"] = "latency"
	out.Findings = append(out.Findings, incidentSignal{Kind: "route_latency", Route: &route.Selector,
		RequestCount: latency.Current.RequestCount, BeforeP95MS: latency.Baseline.P95MS, P95MS: latency.Current.P95MS, Capture: capture})
}

func (m *management) incidentSignalsSnapshot(ctx context.Context, args appArgs, pin *resourceSubscription) (*resourceSubscription, [32]byte, error) {
	read, err := m.readIncidentSignals(ctx, args, pin)
	if err != nil {
		return nil, [32]byte{}, err
	}
	if err := m.authorizeArgs(ctx, args); err != nil {
		return nil, [32]byte{}, err
	}
	if err := read.check(ctx); err != nil {
		return nil, [32]byte{}, err
	}
	out := read.value.(*incidentSignals)
	digest, err := out.digest()
	return &resourceSubscription{args: args, view: incidentSignalsView, appID: out.AppID, projectID: out.ProjectID,
		environmentID: out.EnvironmentID, signalWindow: out.WindowEnd}, digest, err
}

// A critical threshold can be crossed without moving the impact anchor.
// A new minute, ranking changes and a return to a steady trend stay quiet.
func (out *incidentSignals) digest() ([32]byte, error) {
	keys := make([]string, 0, len(out.Findings)+len(out.FollowUp))
	for _, group := range [][]incidentSignal{out.Findings, out.FollowUp} {
		for _, signal := range group {
			if signal.Trend == "resolved" {
				continue // Removing the open incident is itself the change.
			}
			key, err := json.Marshal([]any{signal.Kind, signal.Route, signal.DeploymentID, signal.Severity, signal.anchor, signal.Trend == "inconclusive"})
			if err != nil {
				return [32]byte{}, err
			}
			keys = append(keys, string(key))
		}
	}
	slices.Sort(keys)
	data, err := json.Marshal([]any{out.Status, out.Partial, out.ServingDeploymentIDs, out.Checks, keys})
	return sha256.Sum256(data), err
}
