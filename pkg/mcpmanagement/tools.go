package mcpmanagement

import (
	"context"
	"slices"
	"sort"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/labels"
)

type noArgs struct{}

type appArgs struct {
	App         string `json:"app" jsonschema:"Slug"`
	Project     string `json:"project,omitempty"`
	Environment string `json:"environment,omitempty" jsonschema:"Requires project. Omit both for default."`
}

type appsArgs struct {
	Limit    int    `json:"limit,omitempty" jsonschema:"1–100 (default 20)"`
	Offset   int    `json:"offset,omitempty" jsonschema:"next_offset or 0"`
	Selector string `json:"selector,omitempty"`
}

type deploymentsArgs struct {
	Limit  int    `json:"limit,omitempty" jsonschema:"1–100 (default 20)"`
	Before string `json:"before,omitempty" jsonschema:"Opaque next_before cursor from the previous page"`
}

type deploymentArgs struct {
	DeploymentID     string `json:"deployment_id,omitempty"`
	App              string `json:"app,omitempty"`
	IncludeBuildLogs bool   `json:"include_build_logs,omitempty"`
}

type appView struct {
	ID                     string                        `json:"id"`
	Slug                   string                        `json:"slug"`
	Type                   string                        `json:"type"`
	Runtime                string                        `json:"runtime,omitempty"`
	Status                 string                        `json:"status"`
	URL                    string                        `json:"url"`
	CanonicalURL           string                        `json:"canonical_url"`
	RAMMB                  int                           `json:"ram_mb"`
	CPUMillicores          int                           `json:"cpu_millicores"`
	MaxConcurrency         int                           `json:"max_concurrency"`
	MinInstances           int                           `json:"min_instances"`
	DeploymentAvailability api.AppDeploymentAvailability `json:"deployment_availability"`
	// Labels are present while the account has the resource-labels preview
	// (ADR-20261031100025). They are customer metadata, not secrets.
	Labels map[string]string `json:"labels,omitempty"`
}

func projectApp(a api.AppResponse) appView {
	return appView{
		ID: a.ID, Slug: a.Slug, Type: a.Type, Runtime: a.Runtime, Status: a.Status,
		URL: a.URL, CanonicalURL: a.CanonicalURL, RAMMB: a.RAMMB, CPUMillicores: a.CPUMillicores,
		MaxConcurrency: a.MaxConcurrency, MinInstances: a.MinInstances, DeploymentAvailability: a.DeploymentAvailability,
		Labels: a.Labels,
	}
}

type contextArgs struct {
	Compact bool `json:"compact,omitempty"`
}

func (m *management) connection(ctx context.Context, args contextArgs) (any, error) {
	account, err := m.client.Whoami(ctx)
	if err != nil {
		return nil, err
	}
	capabilities, err := m.client.GetCapabilities(ctx)
	if err != nil {
		return nil, err
	}
	toolsets := m.opts.Toolsets
	if selected, ok := ctx.Value(agentKeyToolsetsContextKey{}).([]string); m.opts.agentKeyToolsetSelection && ok {
		toolsets = selected
	}
	out := map[string]any{
		"profile": m.opts.Profile, "api_base": m.publicAPIBase(), "read_only": !m.opts.AllowWrites,
		"toolsets":                toolsets,
		"connection_capabilities": m.opts.Capabilities,
		"account":                 map[string]string{"id": account.ID, "plan": account.Plan, "status": account.Status},
	}
	if args.Compact {
		out["capabilities"] = map[string]any{"plan": capabilities.Plan, "registry_version": capabilities.RegistryVersion, "conditional_parking": capabilities.ConditionalParking}
		out["access"] = m.compactAccess()
		out["workflow_tools"], out["workflow_next"] = m.workflowTools(ctx)
		out["server_version"] = m.opts.Version
	} else {
		out["capabilities"] = summarizeCapabilities(capabilities)
		out["allowed_apps"] = m.opts.AllowedApps
		out["environment_access"] = m.opts.Environments
		out["request_access"] = m.requestAccessMetadata()
	}
	return out, nil
}

// Omit app and environment identities from the compact view. An empty allowlist
// grants no apps, while nil leaves authorization to the native account.
func (m *management) compactAccess() map[string]any {
	out := map[string]any{
		"default_write":  m.opts.AllowWrites && m.defaultAccess(true) == nil,
		"app_restricted": m.opts.AllowedApps != nil,
		"diagnostics":    "native_connection",
	}
	if m.opts.AllowedApps != nil {
		out["app_count"] = len(m.opts.AllowedApps)
	}
	if env := m.opts.Environments; env != nil {
		out["named_environment_count"] = len(env.Named)
		out["diagnostic_app_count"] = len(env.RequestReadApps)
		out["diagnostics"] = "not_consented"
		if len(env.RequestReadApps) > 0 {
			out["diagnostics"] = "selected_apps"
		}
	}
	return out
}

type workflowStep struct {
	Action   string `json:"action"`
	Toolset  string `json:"toolset,omitempty"`
	Query    string `json:"query,omitempty"`
	Fallback string `json:"fallback,omitempty"`
}

// Describe how to start a workflow, never how to bypass a missing grant.
// Selection is per request on agent-key servers and discovery is per session.
func (m *management) workflowTools(ctx context.Context) (map[string]string, map[string]workflowStep) {
	visible := map[string]string{}
	next := map[string]workflowStep{}
	// Snapshot one listing, even if another request discovers a tool or
	// refreshes capabilities while the context is being assembled.
	session := toolCatalogSession(ctx)
	c := &m.catalog
	c.mu.Lock()
	defer c.mu.Unlock()
	found := c.found[session]
	for task, tool := range map[string]string{
		"apps": "gregale_list_apps", "deployment": "gregale_get_deployment",
		"logs": "gregale_get_logs", "request_evidence": "gregale_get_request_evidence",
		"health": "gregale_get_health", "upload": "gregale_plan_upload_deploy",
		"local_deploy": "gregale_plan_local_deploy", "resume_first_deploy": continueFirstDeployTool,
		"wait": "gregale_wait_deployment", "verify": "gregale_verify_plan",
		"inspect_plan": "gregale_get_plan", "verify_response": "gregale_verify_application_response",
		"rollback_review": "gregale_plan_rollback", "find": findToolsName,
		"image_review": "gregale_plan_deploy", "source_review": "gregale_plan_source_deploy",
		"capture_incident": "gregale_get_scoped_incident_bundle",
		"scan_incidents":   scanIncidentSignalsTool,
		"preflight":        "gregale_preflight",
		"verify_recovery":  "gregale_verify_incident_recovery",
	} {
		switch {
		case !m.toolListedForContext(ctx, tool):
			// Only suggest the two optional catalogs used by these workflows.
			// For an agent key the server-wide maximum is known as well.
			set := toolsetOf[tool]
			if (set == ToolsetRelease || set == ToolsetDiagnose) && (!m.opts.agentKey || m.toolListed(tool)) {
				next[task] = workflowStep{Action: "select_toolset", Toolset: set}
			}
		case c.references[tool] == nil || c.hidden[tool]:
			// Unsupported on this connection. Do not reveal hidden definitions.
			continue
		case (tool == scanIncidentSignalsTool || tool == "gregale_get_request_evidence") &&
			m.opts.Environments != nil && len(m.opts.Environments.RequestReadApps) == 0:
			next[task] = workflowStep{Action: "review_diagnostic_consent"}
		case c.visibleLocked(tool, found):
			visible[task] = tool
		default:
			if _, deferred := c.findable[tool]; deferred {
				next[task] = workflowStep{Action: "find_tool", Query: tool}
			}
		}
	}
	if step, ok := next["scan_incidents"]; ok && visible["health"] != "" {
		step.Fallback = visible["health"]
		next["scan_incidents"] = step
	}
	return visible, next
}

// capabilitySummary is the platform capability registry by key. The full
// registry (descriptions, docs links, plans, acceptance tests) was 95 KB, so
// gregale_context, the first call many agents make, cost about 49k tokens.
type capabilitySummary struct {
	Plan               string   `json:"plan"`
	RegistryVersion    int      `json:"registry_version"`
	ConditionalParking bool     `json:"conditional_parking"`
	Enabled            []string `json:"enabled"`
	Disabled           []string `json:"disabled"`
	// NotGA are enabled capabilities still in preview or beta.
	NotGA  []string `json:"not_ga,omitempty"`
	Hidden []string `json:"hidden,omitempty"`
	Docs   string   `json:"docs"`
}

func summarizeCapabilities(c api.CapabilitiesResponse) capabilitySummary {
	out := capabilitySummary{Plan: c.Plan, RegistryVersion: c.RegistryVersion, ConditionalParking: c.ConditionalParking, Enabled: []string{}, Disabled: []string{}, Hidden: c.HiddenCapabilities,
		Docs: "Search a capability's documentation with gregale_search_docs."}
	for _, cap := range c.Capabilities {
		if !cap.Enabled {
			out.Disabled = append(out.Disabled, cap.Key)
			continue
		}
		out.Enabled = append(out.Enabled, cap.Key)
		if cap.Maturity == api.CapabilityMaturityPreview || cap.Maturity == api.CapabilityMaturityBeta {
			out.NotGA = append(out.NotGA, cap.Key)
		}
	}
	return out
}

// publicAPIBase is the API origin an agent can reach: the hosted bridge talks
// to apid on loopback, which means nothing outside the control plane.
func (m *management) publicAPIBase() string {
	if m.opts.LogsAPIBase != "" {
		return m.opts.LogsAPIBase
	}
	return m.opts.APIBase
}

func (m *management) listApps(ctx context.Context, args appsArgs) (any, error) {
	limit, err := pageLimit(args.Limit)
	if err != nil {
		return nil, err
	}
	if args.Offset < 0 {
		return nil, invalid("invalid_argument", "offset must be non-negative")
	}
	apps, err := m.selectedApps(ctx, args.Selector)
	if err != nil {
		return nil, err
	}
	apps = m.filterApps(apps)
	sort.Slice(apps, func(i, j int) bool { return apps[i].Slug < apps[j].Slug })
	start := min(args.Offset, len(apps))
	end := start + min(limit, len(apps)-start)
	items := make([]appView, 0, end-start)
	for _, a := range apps[start:end] {
		items = append(items, projectApp(a))
	}
	result := map[string]any{"items": items, "total": len(apps)}
	if end < len(apps) {
		result["next_offset"] = end
	}
	return result, nil
}

// selectedApps lists the account's apps, or those a label selector picks
// (ADR-20261031100025). The selector is checked before any request, and the
// returned labels are matched again: an apid without labels ignores it.
func (m *management) selectedApps(ctx context.Context, selector string) ([]api.AppResponse, error) {
	if m.opts.agentKey && m.opts.AllowedApps != nil {
		var apps []api.AppResponse
		for slug, id := range m.opts.AllowedApps {
			app, err := m.client.GetApp(ctx, slug)
			if err != nil {
				return nil, err
			}
			if app.ID != id {
				return nil, invalid("app_access_denied", "app identity changed")
			}
			apps = append(apps, app)
		}
		if selector != "" {
			sel, err := labels.Parse(selector)
			if err != nil {
				return nil, invalid(labels.CodeInvalidSelector, err.Error())
			}
			apps = slices.DeleteFunc(apps, func(a api.AppResponse) bool { return !sel.Matches(a.Labels) })
		}
		return apps, nil
	}
	if selector == "" {
		return listApps(ctx, m.client, m.opts.Org)
	}
	sel, err := labels.Parse(selector)
	if err != nil {
		return nil, invalid(labels.CodeInvalidSelector, err.Error())
	}
	apps, err := m.client.ListAppsSelected(ctx, sel.String())
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(apps, func(a api.AppResponse) bool { return !sel.Matches(a.Labels) }), nil
}

func (m *management) getApp(ctx context.Context, args appArgs) (any, error) {
	if err := validateSegment(args.App, "app"); err != nil {
		return nil, err
	}
	a, _, err := m.appEnvironment(ctx, args.App, args.Project, args.Environment, false)
	return projectApp(a), err
}

func (m *management) getDeploymentCheckPolicy(ctx context.Context, args struct {
	App string `json:"app" jsonschema:"app slug"`
}) (any, error) {
	app, _, err := m.appEnvironment(ctx, args.App, "", "", false)
	if err != nil {
		return nil, err
	}
	if app.Slug != args.App || app.ID == "" || !m.appIDAllowed(app.ID) {
		return nil, invalid("app_access_denied", "app identity is outside consent")
	}
	return m.client.GetDeploymentCheckPolicy(ctx, app.Slug)
}

type deploymentView struct {
	ComparisonAdvancePlan *savedPlanReference                `json:"advance_plan,omitempty"`
	ComparisonAbortPlan   *savedPlanReference                `json:"abort_plan,omitempty"`
	ReleaseEvidence       *api.ReleaseEvidence               `json:"release_evidence,omitempty"`
	ReleaseAction         *savedPlanReference                `json:"release_action,omitempty"`
	DiagnoseFailure       *savedPlanReference                `json:"diagnose_failure,omitempty"`
	StagedResponse        *apihostingreceipt.StagedResponse  `json:"staged_response,omitempty"`
	Logs                  string                             `json:"logs,omitempty"`
	RolloutState          string                             `json:"rollout_state,omitempty"`
	ServiceRolloutHandoff *api.ServiceRolloutHandoffResponse `json:"service_rollout_handoff,omitempty"`
	ID                    string                             `json:"id"`
	AppID                 string                             `json:"app_id"`
	Revision              int                                `json:"revision,omitempty"`
	BuildID               string                             `json:"build_id,omitempty"`
	Kind                  string                             `json:"kind"`
	Status                string                             `json:"status"`
	CreatedAt             string                             `json:"created_at"`
	ImageDigest           string                             `json:"image_digest,omitempty"`
	CommitSHA             string                             `json:"commit_sha,omitempty"`
	ErrorCode             string                             `json:"error_code,omitempty"`
	Error                 string                             `json:"error,omitempty"`
	ErrorHint             string                             `json:"error_hint,omitempty"`
	ErrorWhy              string                             `json:"error_why,omitempty"`
	ErrorFix              string                             `json:"error_fix,omitempty"`
	Scope                 string                             `json:"scope"`
	TrafficPercent        int                                `json:"traffic_percent"`
	FailureEvidence       *api.DeploymentFailureEvidence     `json:"failure_evidence,omitempty"`
	Next                  *Recovery                          `json:"next,omitempty"`
	BuildLogs             *logSnapshot                       `json:"build_logs,omitempty"`
	BuildLogsStatus       string                             `json:"build_logs_status,omitempty"`
}

func projectDeployment(d api.DeploymentResponse) deploymentView {
	staged := apihostingreceipt.StagedDeploymentResponse(d)
	logs := ""
	if staged != nil {
		logs = "/v1/deployments/" + d.ID + "/logs"
	}
	return deploymentView{
		StagedResponse: staged, Logs: logs,
		RolloutState: d.RolloutState, ServiceRolloutHandoff: d.ServiceRolloutHandoff, ID: d.ID, AppID: d.AppID, Revision: d.Revision, BuildID: d.BuildID, Kind: d.Kind,
		Status: d.Status, CreatedAt: d.CreatedAt, ImageDigest: d.ImageDigest, CommitSHA: d.CommitSHA,
		ErrorCode: d.ErrorCode, Error: d.Error, ErrorHint: d.ErrorHint, ErrorWhy: d.ErrorWhy, ErrorFix: d.ErrorFix,
		Scope: d.Scope, TrafficPercent: d.TrafficPercent,
	}
}

func (m *management) listDeployments(ctx context.Context, args deploymentsArgs) (any, error) {
	limit, err := pageLimit(args.Limit)
	if err != nil {
		return nil, err
	}
	return m.deploymentPage(ctx, "", args.Before, limit)
}

func (m *management) getDeployment(ctx context.Context, args deploymentArgs) (any, error) {
	if args.App != "" {
		if args.DeploymentID != "" {
			return nil, invalid("invalid_argument", "supply either app or deployment_id")
		}
		return m.getLatestDeployment(ctx, args.App, args.IncludeBuildLogs)
	}
	if err := validateSegment(args.DeploymentID, "deployment_id"); err != nil {
		return nil, err
	}
	d, err := m.client.GetDeployment(ctx, args.DeploymentID)
	if err != nil {
		return nil, err
	}
	if !promotionServingMatches(d.ID, args.DeploymentID) {
		return nil, invalid("invalid_response", "deployment does not match the requested ID")
	}
	if err := m.deploymentAccess(ctx, d); err != nil {
		return nil, err
	}
	return m.deploymentWithReleaseEvidence(ctx, d, args.IncludeBuildLogs), nil

}

func (m *management) getLatestDeployment(ctx context.Context, slug string, includeBuildLogs bool) (any, error) {
	if err := validateSegment(slug, "app"); err != nil {
		return nil, err
	}
	app, err := m.client.GetApp(ctx, slug)
	if err != nil {
		return nil, err
	}
	if !m.appIDAllowed(app.ID) {
		return nil, invalid("app_access_denied", "app is outside this connection's consent")
	}
	d, err := m.client.GetLatestAppDeployment(ctx, slug)
	if err != nil {
		return nil, err
	}
	if d.AppID != app.ID {
		return nil, invalid("app_access_denied", "app identity changed during inspection")
	}
	if err := m.deploymentAccess(ctx, d); err != nil {
		return nil, err
	}
	return m.deploymentWithReleaseEvidence(ctx, d, includeBuildLogs), nil
}

type metricsArgs struct {
	App         string `json:"app" jsonschema:"Slug"`
	Project     string `json:"project,omitempty"`
	Environment string `json:"environment,omitempty" jsonschema:"Requires project. Omit both for default."`
	Range       string `json:"range,omitempty" jsonschema:"Default 5m"`
}

func (m *management) getMetrics(ctx context.Context, args metricsArgs) (any, error) {
	if m.opts.Environments != nil || args.Environment != "" {
		if args.Range != "" && args.Range != "5m" {
			return nil, invalid("invalid_argument", "scoped request metrics use the fixed 5m health window")
		}
		health, err := m.scopedHealth(ctx, appArgs{App: args.App, Project: args.Project, Environment: args.Environment})
		if err != nil {
			return nil, err
		}
		source, reason := "unavailable", "request_evidence_unavailable"
		if health.Requests != nil && health.Requests.Known {
			source, reason = "prometheus", ""
		}
		for _, check := range health.Checks {
			if check.Code == "requests" {
				reason = check.Reason
			}
		}
		return map[string]any{"app_id": health.AppID, "scope": health.Scope, "environment_id": health.EnvironmentID, "range": "5m", "source": source, "reason": reason, "as_of": health.MetricsAsOf, "requests": health.Requests}, nil
	}
	if err := validateSegment(args.App, "app"); err != nil {
		return nil, err
	}
	if len(args.Range) > 32 {
		return nil, invalid("invalid_argument", "range is too long")
	}
	return m.client.GetAppMetrics(ctx, args.App, args.Range)
}
