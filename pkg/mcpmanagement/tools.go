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
	App         string `json:"app" jsonschema:"App slug"`
	Project     string `json:"project,omitempty" jsonschema:"Required for named environments"`
	Environment string `json:"environment,omitempty" jsonschema:"Omit for default"`
}

type appsArgs struct {
	Limit    int    `json:"limit,omitempty" jsonschema:"Page size from 1 to 100; default 20"`
	Offset   int    `json:"offset,omitempty" jsonschema:"Non-negative offset from a previous next_offset; default 0"`
	Selector string `json:"selector,omitempty" jsonschema:"Kubernetes label selector, e.g. team=billing,tier in (web,api); only apps whose labels match (preview)"`
}

type deploymentsArgs struct {
	Limit  int    `json:"limit,omitempty" jsonschema:"Page size from 1 to 100; default 20"`
	Before string `json:"before,omitempty" jsonschema:"Opaque next_before cursor from the previous page"`
}

type deploymentArgs struct {
	DeploymentID     string `json:"deployment_id,omitempty" jsonschema:"Exact deployment ID; omit to inspect an app's latest deployment"`
	App              string `json:"app,omitempty" jsonschema:"Consented app whose latest deployment to inspect; omit when supplying deployment_id"`
	IncludeBuildLogs bool   `json:"include_build_logs,omitempty" jsonschema:"Include the newest retained build/deploy logs for this exact deployment"`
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

func (m *management) connection(ctx context.Context, _ noArgs) (any, error) {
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
	return map[string]any{
		"profile": m.opts.Profile, "api_base": m.publicAPIBase(), "read_only": !m.opts.AllowWrites,
		"toolsets":                toolsets,
		"connection_capabilities": m.opts.Capabilities,
		"account":                 map[string]string{"id": account.ID, "plan": account.Plan, "status": account.Status},
		"capabilities":            summarizeCapabilities(capabilities),
		"allowed_apps":            m.opts.AllowedApps,
		"environment_access":      m.opts.Environments,
		"request_access":          m.requestAccessMetadata(),
	}, nil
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
	if len(args.Before) > maxDiagnosticBytes {
		return nil, invalid("invalid_argument", "before cursor is too long")
	}
	page, err := m.client.ListDeployments(ctx, args.Before, limit)
	if err != nil {
		return nil, err
	}
	if len(page.Items) > limit {
		return nil, invalid("invalid_response", "API returned more deployments than requested")
	}
	items := make([]deploymentView, 0, len(page.Items))
	for _, d := range page.Items {
		if m.deploymentAccess(ctx, d) == nil {
			items = append(items, projectDeployment(d))
		}
	}
	return map[string]any{"items": items, "next_before": page.NextBefore}, nil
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
	App         string `json:"app" jsonschema:"App slug"`
	Project     string `json:"project,omitempty" jsonschema:"Required for named environments"`
	Environment string `json:"environment,omitempty" jsonschema:"Omit for default"`
	Range       string `json:"range,omitempty" jsonschema:"Metrics window accepted by the Gregale API; default 5m"`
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
