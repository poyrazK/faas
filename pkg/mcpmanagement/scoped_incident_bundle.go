package mcpmanagement

import (
	"cmp"
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type scopedIncidentBundle struct {
	executionMode        string
	Compact              bool                    `json:"compact,omitempty"`
	SchemaVersion        string                  `json:"schema_version"`
	App                  string                  `json:"app"`
	AppID                string                  `json:"app_id"`
	ProjectID            string                  `json:"project_id,omitempty"`
	EnvironmentID        string                  `json:"environment_id,omitempty"`
	Scope                string                  `json:"scope"`
	GeneratedAt          time.Time               `json:"generated_at"`
	Status               string                  `json:"status"`
	Triage               api.AppHealthTriage     `json:"triage"`
	Health               incidentBundleSection   `json:"health"`
	Evidence             incidentBundleSection   `json:"evidence"`
	RouteSelection       *TopRouteSelection      `json:"route_selection,omitempty"`
	Route                *RouteIncident          `json:"route,omitempty"`
	RequestWindow        *scopedIncidentWindow   `json:"request_window,omitempty"`
	Freshness            *incidentFreshness      `json:"freshness,omitempty"`
	VerificationBaseline *recoveryBaseline       `json:"verification_baseline,omitempty"`
	RollbackReview       *incidentRollbackReview `json:"rollback_review,omitempty"`
	Diagnosis            *incidentDiagnosis      `json:"diagnosis,omitempty"`
	Remediation          *incidentRemediation    `json:"remediation,omitempty"`
	DashboardPath        string                  `json:"dashboard_path,omitempty"`
	Recovery             *Recovery               `json:"recovery,omitempty"`
}

type scopedIncidentArgs struct {
	appArgs
	RouteFindingWindow
	Compact       bool   `json:"compact,omitempty" jsonschema:"Prefer true unless raw samples are needed."`
	Route         string `json:"route,omitempty" jsonschema:"Exact method and path, e.g. POST /checkout."`
	Current       bool   `json:"current,omitempty" jsonschema:"Pin the latest closed window for this route. Use returned inputs to refresh."`
	ExpectedAppID string `json:"expected_app_id,omitempty" jsonschema:"Original app ID for refresh."`
	TopRoute      bool   `json:"top_route,omitempty" jsonschema:"Rank routes by recurring 5xx or largest p95 increase. Omit route and window."`
	Signal        string `json:"signal,omitempty" jsonschema:"errors (default), latency or auto (top_route only, 5xx first)."`
	StartupGroup  string `json:"startup_group,omitempty" jsonschema:"warm or cold-start for latency."`
}

// RouteFindingWindow identifies the observation used to rank a route finding.
type RouteFindingWindow struct {
	WindowEnd            string   `json:"window_end,omitempty" jsonschema:"Closed finding minute in RFC3339. Pair with route and serving_deployment_ids."`
	ServingDeploymentIDs []string `json:"serving_deployment_ids,omitempty" jsonschema:"Original finding releases. Pair with route and window_end."`
	EnvironmentID        string   `json:"finding_environment_id,omitempty" jsonschema:"Named environment ID from capture."`
}

func (w RouteFindingWindow) validate(route, environment string, now time.Time) (time.Time, error) {
	if w.WindowEnd == "" && w.ServingDeploymentIDs == nil && w.EnvironmentID == "" {
		return time.Time{}, nil
	}
	if route == "" || !validServingDeploymentIDs(w.ServingDeploymentIDs) {
		return time.Time{}, invalid("invalid_argument", "a finding capture requires an exact route, its window end, and distinct serving release IDs")
	}
	end, err := time.Parse(time.RFC3339Nano, w.WindowEnd)
	if err != nil || end.IsZero() || !end.Equal(end.Truncate(time.Minute)) || end.After(api.DebugRouteRecoveryWindowEnd(now)) {
		return time.Time{}, invalid("invalid_argument", "window_end must be a closed telemetry minute in RFC3339")
	}
	if w.EnvironmentID != "" && (environment == "" || validateSegment(w.EnvironmentID, "finding_environment_id") != nil) {
		return time.Time{}, invalid("invalid_argument", "finding_environment_id must identify the original named environment")
	}
	return end.UTC(), nil
}

type scopedIncidentWindow struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

type incidentRequestScope struct {
	app, appID, scope string
	executionMode     string
	window            *scopedIncidentWindow
}

func (b *scopedIncidentBundle) requestScope() incidentRequestScope {
	return incidentRequestScope{app: b.App, appID: b.AppID, scope: b.Scope, window: b.RequestWindow, executionMode: b.executionMode}
}

type scopedIncidentRelease struct {
	DeploymentID string `json:"deployment_id"`
	Status       string `json:"status"`
	FailureStage string `json:"failure_stage,omitempty"`
	StageKnown   bool   `json:"stage_known"`
}

// CaptureScopedIncident is the native CLI entry point for the same redacted
// report returned by the MCP tool. The API token supplies native read access.
func CaptureScopedIncident(ctx context.Context, client *api.Client, app, environment string) (json.RawMessage, error) {
	return CaptureScopedIncidentForRoute(ctx, client, app, environment, "")
}

// CaptureScopedIncidentForRoute accepts an optional exact method and route label.
func CaptureScopedIncidentForRoute(ctx context.Context, client *api.Client, app, environment, route string) (json.RawMessage, error) {
	return CaptureScopedIncidentForFinding(ctx, client, app, environment, route, RouteFindingWindow{})
}

// CaptureScopedIncidentForFinding optionally uses the original route discovery window.
func CaptureScopedIncidentForFinding(ctx context.Context, client *api.Client, app, environment, route string, finding RouteFindingWindow) (json.RawMessage, error) {
	return captureScopedIncidentForClient(ctx, client, scopedIncidentArgs{appArgs: appArgs{App: app, Environment: environment},
		Route: route, RouteFindingWindow: finding})
}

// CaptureScopedIncidentForLatencyRoute compares p95 for the selected route.
func CaptureScopedIncidentForLatencyRoute(ctx context.Context, client *api.Client, app, environment, route string, finding RouteFindingWindow) (json.RawMessage, error) {
	return CaptureScopedIncidentForStartupGroup(ctx, client, app, environment, route, "", finding)
}

// CaptureScopedIncidentForStartupGroup captures latency for an exact route and optional startup group.
func CaptureScopedIncidentForStartupGroup(ctx context.Context, client *api.Client, app, environment, route, startupGroup string, finding RouteFindingWindow) (json.RawMessage, error) {
	return captureScopedIncidentForClient(ctx, client, scopedIncidentArgs{appArgs: appArgs{App: app, Environment: environment},
		Route: route, Signal: "latency", RouteFindingWindow: finding, StartupGroup: startupGroup})
}

// CaptureScopedIncidentForTopRoute discovers and captures the top route for the signal.
func CaptureScopedIncidentForTopRoute(ctx context.Context, client *api.Client, app, environment, signal string) (json.RawMessage, error) {
	return CaptureScopedIncidentForTopRouteWithStartupGroup(ctx, client, app, environment, signal, "")
}

// CaptureScopedIncidentForTopRouteWithStartupGroup optionally ranks latency regressions in one startup group.
func CaptureScopedIncidentForTopRouteWithStartupGroup(ctx context.Context, client *api.Client, app, environment, signal, startupGroup string) (json.RawMessage, error) {
	return captureScopedIncidentForClient(ctx, client, scopedIncidentArgs{appArgs: appArgs{App: app, Environment: environment},
		TopRoute: true, Signal: signal, StartupGroup: startupGroup})
}

func captureScopedIncidentForClient(ctx context.Context, client *api.Client, args scopedIncidentArgs) (json.RawMessage, error) {
	m := &management{client: client, opts: Options{APIBase: client.BaseURL(), Token: client.Token()}}
	guard, err := m.captureScopedIncident(ctx, args)
	if err != nil {
		return nil, err
	}
	if err := guard.check(ctx); err != nil {
		selection := guard.value.(*scopedIncidentBundle).RouteSelection
		if selection != nil && selection.RetryAt != nil && api.TransientReadError(err) {
			err = api.WithReadRetryAt(err, *selection.RetryAt)
		}
		return nil, err
	}
	out, err := m.safeOutput(guard.value)
	if err != nil {
		return nil, err
	}
	return out.(json.RawMessage), nil
}

func (m *management) getScopedIncidentBundle(ctx context.Context, args scopedIncidentArgs) (any, error) {
	if (args.Project == "") != (args.Environment == "") {
		return nil, invalid("invalid_argument", "provide project and environment together for a named scope")
	}
	return m.captureScopedIncident(ctx, args)
}

func (m *management) scopedIncidentTarget(ctx context.Context, args appArgs) (api.AppResponse, api.ProjectEnvironmentResponse, error) {
	readCtx, cancel := context.WithTimeout(ctx, api.MCPIncidentSectionTimeout)
	defer cancel()
	app, env, err := m.appEnvironment(readCtx, args.App, args.Project, args.Environment, false)
	if err == nil && (app.ID == "" || app.Slug != args.App || !m.appIDAllowed(app.ID) ||
		(m.opts.AllowedApps != nil && m.opts.AllowedApps[args.App] != app.ID) ||
		(env.ID != "" && app.ProjectID != "" && env.ProjectID != app.ProjectID)) {
		err = invalid("invalid_response", "app identity does not match the selected scope")
	}
	return app, env, err
}

func (m *management) nativeNamedIncidentTarget(ctx context.Context, args appArgs) (api.AppResponse, api.ProjectEnvironmentResponse, error) {
	readCtx, cancel := context.WithTimeout(ctx, api.MCPIncidentSectionTimeout)
	defer cancel()
	scope, err := m.client.GetScopedAppRoutes(readCtx, args.App, args.Environment)
	if err != nil {
		return api.AppResponse{}, api.ProjectEnvironmentResponse{}, err
	}
	if scope.Slug != args.App || scope.Scope != args.Environment || !m.appIDAllowed(scope.AppID) ||
		validateSegment(scope.AppID, "app_id") != nil || validateSegment(scope.ProjectID, "project_id") != nil ||
		validateSegment(scope.EnvironmentID, "environment_id") != nil {
		return api.AppResponse{}, api.ProjectEnvironmentResponse{}, invalid("invalid_response", "app identity does not match the selected scope")
	}
	return api.AppResponse{ID: scope.AppID, Slug: scope.Slug, ProjectID: scope.ProjectID},
		api.ProjectEnvironmentResponse{ID: scope.EnvironmentID, Slug: scope.Scope, ProjectID: scope.ProjectID}, nil
}

func (m *management) captureScopedIncident(ctx context.Context, args scopedIncidentArgs) (*guardedRead, error) {
	if err := validateSegment(args.App, "app"); err != nil {
		return nil, err
	}
	if args.Environment != "" && !api.ValidProjectEnvironmentSlug(args.Environment) {
		return nil, invalid("invalid_argument", "environment must be a registered environment slug")
	}
	if args.TopRoute && (args.Route != "" || args.WindowEnd != "" || args.ServingDeploymentIDs != nil || args.EnvironmentID != "") {
		return nil, invalid("invalid_argument", "top_route cannot be combined with an exact route or pinned finding window")
	}
	if args.Signal == "auto" && !args.TopRoute {
		return nil, invalid("invalid_argument", "signal auto requires top_route")
	}
	if args.Signal != "" && (args.Signal != "errors" && args.Signal != "latency" && args.Signal != "auto" || !args.TopRoute && args.Route == "") {
		return nil, invalid("invalid_argument", "signal must be errors, latency, or auto and requires route or top_route")
	}
	if args.StartupGroup != "" {
		if !api.ValidDebugRouteStartupGroup(args.StartupGroup) {
			return nil, invalid("invalid_argument", "startup_group must be warm or cold-start")
		}
		if args.Signal != "latency" || (args.Route == "" && !args.TopRoute) {
			return nil, invalid("invalid_argument", "startup_group requires signal latency and either route or top_route")
		}
	}
	var selector api.DebugRouteSelector
	if args.Route != "" {
		method, path, _ := strings.Cut(args.Route, " ")
		selector = api.DebugRouteSelector{Method: method, Path: path}
		if !selector.Valid() || m.clean(selector.Path) != selector.Path {
			return nil, invalid("invalid_argument", "route must be an exact method and telemetry path such as POST /checkout, without a query, fragment, or wildcard")
		}
	}
	now := time.Now
	if m.incidentNow != nil {
		now = m.incidentNow
	}
	until, err := args.validate(args.Route, args.Environment, now())
	if err != nil {
		return nil, err
	}
	if args.Current && args.Route == "" {
		return nil, invalid("invalid_argument", "current requires an exact route")
	}
	if args.ExpectedAppID != "" && (!args.Current || validateSegment(args.ExpectedAppID, "expected_app_id") != nil) {
		return nil, invalid("invalid_argument", "expected_app_id requires a valid app ID and current=true")
	}
	if args.Current && !until.IsZero() && (args.ExpectedAppID == "" || args.Environment != "" && args.EnvironmentID == "") {
		return nil, invalid("invalid_argument", "refresh requires the original app ID and named environment ID")
	}
	target := args.appArgs
	lookupTarget := m.scopedIncidentTarget
	if target.Project == "" && m.opts.Environments == nil {
		if args.Signal == "auto" && target.Environment != "" {
			// Automatic captures need the environment identity even when health is unavailable.
			lookupTarget = m.nativeNamedIncidentTarget
		} else {
			target.Environment = ""
		}
	}
	app, env, err := lookupTarget(ctx, target)
	if err != nil {
		return nil, err
	}

	out := &scopedIncidentBundle{
		executionMode: app.Manifest.EffectiveExecutionMode(),
		SchemaVersion: ScopedIncidentBundleSchema,
		App:           args.App, AppID: app.ID, ProjectID: cmp.Or(env.ProjectID, app.ProjectID), EnvironmentID: env.ID,
		Scope: normalizedScope(args.Environment), Status: "ok",
		Evidence: incidentBundleSection{Status: "not_applicable"},
	}
	var currentHealth *api.AppHealthResponse
	original := until
	if args.Current {
		args.RouteFindingWindow, currentHealth, until, err = m.currentIncidentWindow(ctx, out, args, original)
		if err != nil {
			return nil, err
		}
	}
	requestRead := false
	switch {
	case args.Signal == "latency":
		requestRead = m.captureLatencyRouteIncident(ctx, out, args.Environment, selector, until, args.RouteFindingWindow, args.StartupGroup, currentHealth)
	case args.TopRoute:
		requestRead = m.captureTopRouteIncident(ctx, out, args.appArgs, args.Signal == "auto")
	case args.Route != "":
		var finding *RouteFindingWindow
		if !until.IsZero() {
			window := args.RouteFindingWindow
			window.WindowEnd = until.Format(time.RFC3339)
			window.ServingDeploymentIDs = sortedDeploymentIDs(window.ServingDeploymentIDs)
			finding = &window
		}
		requestRead = m.captureRouteIncident(ctx, out, args.Environment, selector, until, finding)
	default:
		requestRead = m.captureHealthIncident(ctx, out, args.Environment)
	}
	if out.Route != nil && out.Route.CanRefreshFinding() && (args.Environment == "" || args.Project != "") {
		input := map[string]any{"app": args.App, "routes": true}
		if args.Environment != "" {
			input["project"], input["environment"] = args.Project, args.Environment
		}
		out.Route.Refresh = &Recovery{Action: "refresh", Tool: "gregale_get_health", Arguments: input, Toolsets: []string{ToolsetCore}}
	}
	postgres := m.captureIncidentPostgres(ctx, out, args.appArgs)
	return &guardedRead{value: out, check: func(ctx context.Context) error {
		if postgres != nil {
			out.Route.Postgres = postgres(ctx)
		}
		current, currentEnv, err := lookupTarget(ctx, target)
		if err != nil {
			return err
		}
		if current.ID != app.ID || current.ProjectID != app.ProjectID || currentEnv.ID != env.ID || currentEnv.ProjectID != env.ProjectID ||
			(requestRead || args.Current) && (!m.requestReadAllowed(args.App, app.ID) || current.Manifest.EffectiveExecutionMode() != out.executionMode) {
			return invalid("app_access_denied", "app, environment, or diagnostic access changed during incident capture")
		}
		out.GeneratedAt = now().UTC()
		if out.Route != nil {
			out.VerificationBaseline = incidentRecoveryBaseline(*out)
		}
		if m.toolNames["gregale_get_scoped_incident_bundle"] {
			if out.RequestWindow != nil {
				out.Freshness = incidentWindowFreshness(out.RequestWindow.End, out.GeneratedAt)
				if args.Current && !original.IsZero() {
					out.Freshness.RefreshedFrom = &original
				}
			}
			out.Diagnosis = diagnoseIncident(out)
			if current.Manifest.EffectiveExecutionMode() == api.ExecutionModeRequest {
				out.RollbackReview = m.incidentRollbackReview(ctx, out.VerificationBaseline)
			}
			out.Remediation = m.rankIncidentActions(ctx, out, target, currentEnv.Protected, args.Compact)
			if args.Compact && out.Diagnosis != nil {
				out.compactDiagnosis()
			}
		}
		return nil
	}}, nil
}

// Project only the freshly captured bundle, after identity and consent have
// been rechecked. Keep the baseline verbatim and every path cited by diagnosis.
// Without a diagnosis the caller still needs the original diagnostic sections.
func (out *scopedIncidentBundle) compactDiagnosis() {
	out.Compact = true
	out.Health.Result = nil
	if out.Diagnosis.Symptom != "failed_release" {
		out.Evidence.Result = nil
	}
	route := out.Route
	if route == nil {
		return
	}
	if out.VerificationBaseline != nil && out.VerificationBaseline.Route != nil {
		route.Observation = nil // Already in verification_baseline.route.
	}
	route.FailurePatterns = nil
	if !slices.Contains(out.Diagnosis.Evidence, "/route/request_comparison") {
		route.RequestComparison = nil
	}
	if rollout := route.RolloutComparison; rollout != nil {
		rollout.Inspect, rollout.ReleaseDiff = nil, nil
	}
	if latency := route.Latency; latency != nil {
		latency.Sample, latency.ReleaseDiff = nil, nil
		if !slices.Contains(out.Diagnosis.Evidence, "/route/latency/baseline_comparison/dependency") {
			latency.BaselineComparison = nil
		} else if latency.BaselineComparison != nil {
			latency.BaselineComparison.Baseline = nil
		}
		if !slices.Contains(out.Diagnosis.Evidence, "/route/latency/comparison/dependency") {
			latency.Comparison = nil
		}
	}
}

func (m *management) readScopedIncidentHealth(ctx context.Context, out *scopedIncidentBundle, environment string) api.AppHealthResponse {
	var health api.AppHealthResponse
	out.Health = m.readScopedIncidentSection(ctx, "gregale_get_health", api.AppHealthCollectionTimeout+2*time.Second, api.MCPIncidentSectionMaxBytes, func(ctx context.Context) (any, error) {
		var err error
		if environment == "" {
			health, err = m.client.GetAppHealth(ctx, out.App)
		} else {
			health, err = m.client.GetAppHealthInEnvironment(ctx, out.App, environment)
		}
		if err != nil {
			return nil, err
		}
		if health.AppID != out.AppID || health.Scope != out.Scope ||
			(environment != "" && (out.ProjectID == "" || health.ProjectID != out.ProjectID || health.EnvironmentID == "" ||
				out.EnvironmentID != "" && health.EnvironmentID != out.EnvironmentID)) {
			return nil, invalid("invalid_response", "health assessment does not match the selected app and scope")
		}
		projection := health
		// Keep check codes, statuses and reasons without bulky finding details
		// or an evidence selector that has yet to be authorized and verified.
		projection.Triage = nil
		projection.Checks = slices.Clone(health.Checks)
		for i := range projection.Checks {
			projection.Checks[i].Findings = nil
		}
		return projection, nil
	})
	if out.Health.Status != "ok" {
		return api.AppHealthResponse{}
	}
	out.EnvironmentID = health.EnvironmentID
	return health
}

func (m *management) captureHealthIncident(ctx context.Context, out *scopedIncidentBundle, environment string) bool {
	health := m.readScopedIncidentHealth(ctx, out, environment)
	now := time.Now().UTC()
	requestSelected := false
	var route *api.DebugRouteSelector
	if out.Health.Status != "ok" {
		out.Triage = api.AppHealthResponse{}.CurrentTriage(now)
		out.Evidence.Status = "unavailable"
		out.Status = "partial"
	} else {
		out.Triage = health.CurrentTriage(now)
		action := out.Triage.Next
		out.Triage.Next = nil
		out.RequestWindow = incidentRequestWindow(health)
		switch out.Triage.Code {
		case "stale", "unavailable":
			out.Health.Status = out.Triage.Code
			out.Evidence.Status = "unavailable"
			out.Status = "partial"
		case "unconfirmed", "request_evidence_stale":
			out.Evidence.Status = "unavailable"
			out.Status = "partial"
		case api.AppHealthTriageRequestErrors:
			requestSelected, route, _ = m.captureIncidentRequest(ctx, out, health.ServingDeploymentIDs, action, nil)
		case api.AppHealthTriageFailedRelease:
			m.captureIncidentRelease(ctx, out, health, action)
		}
		if out.Evidence.Status == "error" || out.Evidence.Status == "partial" {
			out.Status = "partial"
		}
	}
	out.VerificationBaseline = incidentRecoveryBaseline(*out)
	if baseline := out.VerificationBaseline; baseline != nil && route != nil {
		baseline.Route = m.captureRecoveryRoute(ctx, baseline, *route, environment)
	}
	return requestSelected
}

func incidentRequestWindow(health api.AppHealthResponse) *scopedIncidentWindow {
	if health.Requests == nil || !health.Requests.Known || health.Requests.WindowSeconds <= 0 ||
		health.Requests.WindowSeconds > int(api.AppHealthMetricsWindow/time.Second) {
		return nil
	}
	at, err := time.Parse(time.RFC3339Nano, health.MetricsAsOf)
	if err != nil {
		return nil
	}
	return &scopedIncidentWindow{Start: at.Add(-time.Duration(health.Requests.WindowSeconds) * time.Second), End: at}
}

func (m *management) captureIncidentRequest(ctx context.Context, out *scopedIncidentBundle, serving []string, action *api.AppHealthNextAction, expectedRoute *api.DebugRouteSelector) (bool, *api.DebugRouteSelector, *api.DebugRequestEvidenceResponse) {
	const source = "gregale_get_request_evidence"
	var route *api.DebugRouteSelector
	var retained *api.DebugRequestEvidenceResponse
	out.Evidence = m.readScopedIncidentSection(ctx, source, api.MCPIncidentSectionTimeout, api.MCPIncidentEvidenceMaxBytes, func(ctx context.Context) (any, error) {
		ev, selector, err := m.readIncidentRequest(ctx, out.requestScope(), serving, action, expectedRoute, 5)
		if err != nil {
			return nil, err
		}
		if expectedRoute != nil && (ev.Request.Count != 1 || ev.Request.EvidenceStatus == "request_id_only") {
			return nil, invalid("request_evidence_unavailable", "no individual request was retained for the selected route")
		}
		retained = &ev
		r := ev.Request
		if selector.Valid() && m.clean(selector.Path) == selector.Path {
			route = &selector
		}
		request := m.projectRequest(requestArgs{App: out.App, RequestID: action.RequestID}, out.AppID, out.Scope, r)
		return m.projectRequestEvidence(request, ev, map[string]string{r.DeploymentID: out.Scope}), nil
	})
	if out.Evidence.Status != "ok" {
		return false, nil, retained
	}
	out.setRequestHandoff(action.RequestID)
	return true, route, retained
}

func (out *scopedIncidentBundle) setRequestHandoff(requestID string) {
	out.Recovery = RequestEvidenceRecovery(out.App, requestID)
	params := url.Values{"tab": {"Debugger"}, "debugView": {"requests"}, "request": {requestID}}
	out.DashboardPath = "/dashboard/apps/" + url.PathEscape(out.App) + "?" + params.Encode()
}

func (m *management) readIncidentRequest(ctx context.Context, target incidentRequestScope, serving []string, action *api.AppHealthNextAction, expectedRoute *api.DebugRouteSelector, statusClass int) (api.DebugRequestEvidenceResponse, api.DebugRouteSelector, error) {
	var empty api.DebugRequestEvidenceResponse
	var noRoute api.DebugRouteSelector
	if !m.requestReadAllowed(target.app, target.appID) {
		return empty, noRoute, invalid("request_access_denied", "request evidence requires per-app diagnostic consent")
	}
	if action == nil || action.Kind != api.AppHealthInspectRequest || validateRequestID(action.RequestID) != nil ||
		!slices.Contains(serving, action.DeploymentID) || target.window == nil {
		return empty, noRoute, invalid("request_evidence_unavailable", "no retained request was identified in the serving window")
	}
	if _, err := m.incidentDeployment(ctx, target.appID, target.scope, action.DeploymentID); err != nil {
		return empty, noRoute, err
	}
	ev, err := m.client.GetAppDebugRequestEvidence(ctx, target.app, action.RequestID)
	if err != nil {
		return empty, noRoute, err
	}
	r := ev.Request
	at, err := time.Parse(time.RFC3339Nano, r.ReceivedAt)
	if r.ID != action.RequestID || r.DeploymentID != action.DeploymentID ||
		r.Status/100 != statusClass || err != nil ||
		at.Before(target.window.Start) || !at.Before(target.window.End) {
		return empty, noRoute, invalid("invalid_response", "retained request does not match the scoped observation")
	}
	selector := incidentRouteSelector(r.Method, r.Route)
	if expectedRoute != nil && selector != *expectedRoute {
		return empty, noRoute, invalid("invalid_response", "retained request does not match the selected route")
	}
	return ev, selector, ctx.Err()
}

func (m *management) captureIncidentRelease(ctx context.Context, out *scopedIncidentBundle, health api.AppHealthResponse, action *api.AppHealthNextAction) {
	var release scopedIncidentRelease
	out.Evidence = m.readScopedIncidentSection(ctx, "gregale_get_deployment", api.MCPIncidentSectionTimeout, api.MCPIncidentSectionMaxBytes, func(ctx context.Context) (any, error) {
		if action == nil || action.Kind != api.AppHealthInspectBuild || action.DeploymentID != health.LatestDeploymentID {
			return nil, invalid("release_evidence_unavailable", "health did not identify the failed candidate")
		}
		d, err := m.incidentDeployment(ctx, out.AppID, out.Scope, action.DeploymentID)
		if err != nil {
			return nil, err
		}
		if d.Status != "failed" {
			return nil, invalid("invalid_response", "the selected candidate is no longer reported as failed")
		}
		release = scopedIncidentRelease{DeploymentID: d.ID, Status: d.Status}
		if stage := api.FailedDeploymentStage(d); validateSegment(stage, "failure_stage") == nil {
			release.FailureStage, release.StageKnown = stage, true
		}
		return release, nil
	})
	if out.Evidence.Status == "ok" {
		next := DeploymentBuildLogsRecovery(release.DeploymentID)
		out.Recovery = &next
		out.DashboardPath = "/dashboard/apps/" + url.PathEscape(out.App) + "/releases/" + url.PathEscape(release.DeploymentID) + "?panel=output"
		if !release.StageKnown {
			out.Evidence.Status = "partial"
		}
	}
}

func (m *management) incidentDeployment(ctx context.Context, appID, scope, id string) (api.DeploymentResponse, error) {
	if err := validateSegment(id, "deployment_id"); err != nil {
		return api.DeploymentResponse{}, err
	}
	d, err := m.client.GetDeployment(ctx, id)
	if err == nil && (d.ID != id || d.AppID != appID || normalizedScope(d.Scope) != scope) {
		err = invalid("invalid_response", "deployment does not belong to the captured app and scope")
	}
	return d, err
}

func (m *management) readScopedIncidentSection(ctx context.Context, source string, timeout time.Duration, maxBytes int, read func(context.Context) (any, error)) incidentBundleSection {
	out := incidentBundleSection{SourceTool: source, Status: "error", ReadStartedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	value, err := read(ctx)
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		var encoded any
		encoded, err = m.safeOutput(value)
		if err == nil {
			out.Result = encoded.(json.RawMessage)
			if len(out.Result) > maxBytes {
				err = invalid("response_too_large", "incident section exceeds its output bound")
			}
		}
	}
	finished := time.Now().UTC()
	out.ReadFinishedAt = finished.Format(time.RFC3339Nano)
	if err != nil {
		out.Result, out.Error = nil, m.diagnosticReadError(err)
		out.retryable = api.TransientReadError(err)
		if retryAt := api.RetryAfterAt(err, finished); out.retryable && !retryAt.IsZero() {
			out.retryAt = &retryAt
		}
	} else {
		out.Status = "ok"
	}
	return out
}
