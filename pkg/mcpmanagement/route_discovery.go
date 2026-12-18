package mcpmanagement

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type DebugRouteFinding struct {
	api.DebugRouteFinding
	Status      string    `json:"status"`
	Capture     *Recovery `json:"capture,omitempty"`
	NextCommand string    `json:"next_command,omitempty"`
}

// DebugRouteFindings is the route section of scoped health inspection.
type DebugRouteFindings struct {
	Status                string              `json:"status"`
	CaptureStatus         string              `json:"capture_status,omitempty"`
	Reason                string              `json:"reason,omitempty"`
	Summary               string              `json:"summary"`
	Coverage              string              `json:"coverage,omitempty"`
	WindowStart           *time.Time          `json:"window_start,omitempty"`
	WindowEnd             *time.Time          `json:"window_end,omitempty"`
	ServingDeploymentIDs  []string            `json:"serving_deployment_ids,omitempty"`
	AttributionIncomplete bool                `json:"attribution_incomplete"`
	Findings              []DebugRouteFinding `json:"findings"`
	Truncated             bool                `json:"truncated"`
	retryAt               *time.Time
}

// DiscoverDebugRoutes reads the same route findings as the MCP health tool.
func DiscoverDebugRoutes(ctx context.Context, client *api.Client, app, environment string, health api.AppHealthResponse) DebugRouteFindings {
	m := &management{client: client, opts: Options{APIBase: client.BaseURL(), Token: client.Token()}}
	return m.discoverDebugRoutes(ctx, appArgs{App: app, Environment: environment}, health)
}

func (m *management) discoverDebugRoutes(ctx context.Context, args appArgs, health api.AppHealthResponse) DebugRouteFindings {
	return m.discoverDebugRoutesAt(ctx, args, health, api.DebugRouteClientWindowEnd(time.Now()))
}

func (m *management) discoverDebugRoutesAt(ctx context.Context, args appArgs, health api.AppHealthResponse, until time.Time) DebugRouteFindings {
	out := DebugRouteFindings{Status: "insufficient_evidence", Findings: []DebugRouteFinding{}}
	now := time.Now()
	scope := normalizedScope(args.Environment)
	if !health.Current(now) || health.Scope != scope || validateSegment(health.AppID, "app_id") != nil ||
		(scope != api.DefaultEnvScope && (health.ProjectID == "" || health.EnvironmentID == "")) {
		out.Reason, out.Summary = "scoped_health_unavailable", "A current health result is needed to identify the serving releases."
		return out
	}
	if !m.requestReadAllowed(args.App, health.AppID) {
		out.Reason, out.Summary = "route_access_denied", "Route findings require per-app request diagnostic access."
		return out
	}
	readCtx, cancel := context.WithTimeout(ctx, api.MCPIncidentSectionTimeout)
	defer cancel()
	n, err := m.client.GetAppDebugRouteDiscovery(readCtx, args.App, args.Environment, until)
	if err != nil {
		if api.TransientReadError(err) {
			out.Reason, out.Summary = routeDiscoveryTemporarilyUnavailable, "Route error discovery is temporarily unavailable."
			out.WindowEnd = &until
			if retryAt := api.RetryAfterAt(err, time.Now()); !retryAt.IsZero() {
				out.retryAt = &retryAt
			}
			return out
		}
		out.Reason, out.Summary = routeCoverageFailure("")
		var native *api.APIError
		if errors.As(err, &native) {
			switch native.Problem.Status {
			case http.StatusUnauthorized, http.StatusForbidden, http.StatusPaymentRequired:
				out.Reason, out.Summary = "route_access_denied", "The debugger could not read request telemetry with the current access."
			case http.StatusConflict:
				out.Reason, out.Summary = "route_scope_unconfirmed", "The selected environment changed during route discovery."
			}
		}
		return out
	}
	if n.AppID != health.AppID || n.Scope != scope || n.EnvironmentID != health.EnvironmentID ||
		(scope != api.DefaultEnvScope && n.ProjectID != health.ProjectID) ||
		!n.WindowEnd.Equal(until) || !n.WindowStart.Equal(until.Add(-api.AppHealthMetricsWindow)) {
		out.Reason, out.Summary = "route_scope_unconfirmed", "Route telemetry did not match the selected app, environment or window."
		return out
	}
	if n.Coverage != "observed_only" {
		out.Reason, out.Summary = routeCoverageFailure(n.Reason)
		switch n.Reason {
		case "serving_releases_unavailable":
			out.Reason, out.Summary = n.Reason, "No confirmed serving releases are available for route discovery."
		case "serving_period_unconfirmed":
			out.WindowEnd = &n.WindowEnd
		}
		return out
	}
	if n.Reason != "" && n.Reason != "no_observed_routes" && n.Reason != "route_attribution_incomplete" {
		out.Reason, out.Summary = routeCoverageFailure(n.Reason)
		return out
	}
	if !validServingDeploymentIDs(n.ServingDeploymentIDs) || !validServingDeploymentIDs(health.ServingDeploymentIDs) ||
		len(n.Findings) > api.DebugRouteDiscoveryLimit {
		out.Reason, out.Summary = "route_scope_unconfirmed", "Route telemetry did not match the serving release set."
		return out
	}
	serving := sortedDeploymentIDs(n.ServingDeploymentIDs)
	if !slices.Equal(serving, sortedDeploymentIDs(health.ServingDeploymentIDs)) {
		out.Reason, out.Summary = routeServingReleasesChanged, routeServingReleasesChangedSummary
		out.WindowEnd = &n.WindowEnd
		return out
	}
	out.Coverage = n.Coverage
	out.WindowStart, out.WindowEnd = &n.WindowStart, &n.WindowEnd
	out.ServingDeploymentIDs = serving
	out.AttributionIncomplete, out.Truncated = n.AttributionIncomplete || n.Reason == "route_attribution_incomplete", n.Truncated
	for _, row := range n.Findings {
		if !row.Route.Valid() || m.clean(row.Route.Path) != row.Route.Path ||
			row.RequestCount <= 0 || row.ServerErrors < 0 || row.ServerErrors > row.RequestCount {
			out.AttributionIncomplete = true
			continue
		}
		finding := DebugRouteFinding{DebugRouteFinding: row, Status: "insufficient_evidence"}
		observation := recoveryObservation{RequestCount: row.RequestCount, ServerErrors: row.ServerErrors}
		observation.setRate()
		switch row.Reason {
		case "http_5xx_threshold_met":
			if !observation.failing() {
				out.AttributionIncomplete = true
				continue
			}
			finding.Status = "failing"
			if args.Environment == "" || args.Project != "" {
				window := RouteFindingWindow{WindowEnd: n.WindowEnd.UTC().Format(time.RFC3339),
					ServingDeploymentIDs: out.ServingDeploymentIDs, EnvironmentID: n.EnvironmentID}
				finding.Capture = captureRouteFinding(args, row.Route, window)
			}
			out.Status = "failing_routes"
		case "insufficient_traffic", "insufficient_error_samples", "route_attribution_incomplete":
		default:
			out.AttributionIncomplete = true
			continue
		}
		out.Findings = append(out.Findings, finding)
	}
	switch {
	case out.Status == "failing_routes":
		out.Summary = "Recurring 5xx were observed on these routes."
	case out.AttributionIncomplete:
		out.Reason, out.Summary = routeCoverageFailure("route_attribution_incomplete")
	case n.Reason == "no_observed_routes":
		out.Reason, out.Summary = n.Reason, "No route traffic was observed in this window."
	case len(out.Findings) > 0 || out.Truncated:
		out.Reason, out.Summary = "route_samples_insufficient", "Some routes have too little evidence to assess recurring 5xx."
	default:
		out.Status, out.Summary = "no_failing_routes", "No routes met the recurring 5xx threshold in this window."
	}
	return out
}

func captureRouteFinding(args appArgs, route api.DebugRouteSelector, window RouteFindingWindow) *Recovery {
	input := map[string]any{"app": args.App, "route": route.Method + " " + route.Path,
		"window_end": window.WindowEnd, "serving_deployment_ids": window.ServingDeploymentIDs}
	if args.Environment != "" {
		input["project"], input["environment"] = args.Project, args.Environment
		input["finding_environment_id"] = window.EnvironmentID
	}
	return &Recovery{Action: "capture", Tool: "gregale_get_scoped_incident_bundle", Arguments: input, Toolsets: []string{ToolsetDiagnose}}
}
