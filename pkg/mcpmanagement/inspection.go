package mcpmanagement

import (
	"context"
	"sort"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routemonitor"
)

func registerInspection(s *mcp.Server, m *management) {
	register(s, m, "gregale_list_app_deployments", "List deployments by app slug. Combine commit, status, environment and creation time filters. Copy next_arguments even on empty pages, else use next_before. Count distinct IDs. Stop on repeated cursors.", m.listAppDeployments)
	register(s, m, "gregale_list_instances", "Inspect a bounded page of app instances. Host addresses are excluded.", m.listInstances)
	register(s, m, "gregale_get_health", "Read health, serving releases and key finding. Set routes to rank 5xx with app diagnostic consent.", m.getHealth)
	register(s, m, "gregale_get_routes", "Read observed app routes and telemetry coverage. An unavailable source is not evidence that there are no routes.", m.getRoutes)
	register(s, m, "gregale_get_operational_summary", "Inspect independently observed monitoring and recovery operations, including checked rollback progress.", m.getOperationalSummary)
	register(s, m, "gregale_get_rollback", "Check rollback progress and blockers by app slug.", m.getRollback)
}

type appDeploymentsArgs struct {
	App         string `json:"app"`
	Limit       int    `json:"limit,omitempty" jsonschema:"1–100 (default 20)"`
	Before      string `json:"before,omitempty"`
	CommitSHA   string `json:"commit_sha,omitempty" jsonschema:"40 lowercase Git hex digits"`
	Status      string `json:"status,omitempty" jsonschema:"Exact, e.g. failed"`
	Environment string `json:"environment,omitempty" jsonschema:"Slug or default"`
	Since       string `json:"since,omitempty" jsonschema:"RFC3339 inclusive"`
	Until       string `json:"until,omitempty" jsonschema:"RFC3339 inclusive"`
}

func (m *management) listAppDeployments(ctx context.Context, args appDeploymentsArgs) (any, error) {
	if err := validateSegment(args.App, "app"); err != nil {
		return nil, err
	}
	limit, err := pageLimit(args.Limit)
	if err != nil {
		return nil, err
	}
	filter, err := args.historyFilter(ctx)
	if err != nil {
		return nil, err
	}
	if filter != (api.DeploymentHistoryFilter{}) {
		args.Limit = limit
		return m.listFilteredDeployments(ctx, args, filter)
	}
	return m.deploymentPage(ctx, args.App, args.Before, limit)
}

type instancesArgs struct {
	App     string `json:"app" jsonschema:"App slug"`
	Limit   int    `json:"limit,omitempty" jsonschema:"Page size from 1 to 100; default 20"`
	Offset  int    `json:"offset,omitempty" jsonschema:"Non-negative offset; default 0"`
	History bool   `json:"history,omitempty" jsonschema:"Include historical instances"`
}

type instanceView struct {
	ID           string `json:"id"`
	AppID        string `json:"app_id"`
	DeploymentID string `json:"deployment_id"`
	State        string `json:"state"`
	RAMMB        int    `json:"ram_mb"`
	Resident     bool   `json:"resident"`
	StartedAt    string `json:"started_at,omitempty"`
}

func (m *management) listInstances(ctx context.Context, args instancesArgs) (any, error) {
	if err := validateSegment(args.App, "app"); err != nil {
		return nil, err
	}
	limit, err := pageLimit(args.Limit)
	if err != nil {
		return nil, err
	}
	if args.Offset < 0 {
		return nil, invalid("invalid_argument", "offset must be non-negative")
	}
	rows, err := m.client.ListInstancesWithHistory(ctx, args.App, args.History)
	if err != nil {
		return nil, err
	}
	if m.opts.Environments != nil {
		filtered := rows[:0]
		for _, row := range rows {
			if row.DeploymentID == "" {
				continue
			}
			d, err := m.client.GetDeployment(ctx, row.DeploymentID)
			if err != nil {
				return nil, err
			}
			if m.deploymentAccess(ctx, d) == nil {
				filtered = append(filtered, row)
			}
		}
		rows = filtered
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	start := min(args.Offset, len(rows))
	end := start + min(limit, len(rows)-start)
	items := make([]instanceView, 0, end-start)
	for _, i := range rows[start:end] {
		items = append(items, instanceView{ID: i.ID, AppID: i.AppID, DeploymentID: i.DeploymentID, State: i.State, RAMMB: i.RAMMB, Resident: i.Resident, StartedAt: i.StartedAt})
	}
	out := map[string]any{"items": items, "total": len(rows)}
	if end < len(rows) {
		out["next_offset"] = end
	}
	return out, nil
}

type healthArgs struct {
	appArgs
	Routes bool `json:"routes,omitempty"`
}

func (m *management) getHealth(ctx context.Context, args healthArgs) (any, error) {
	if err := validateSegment(args.App, "app"); err != nil {
		return nil, err
	}
	health, err := m.scopedHealth(ctx, args.appArgs)
	if err != nil {
		return nil, err
	}
	triage := health.CurrentTriage(time.Now())
	health.Triage = &triage
	out := struct {
		api.AppHealthResponse
		Next   *Recovery           `json:"next,omitempty"`
		Routes *DebugRouteFindings `json:"routes,omitempty"`
	}{AppHealthResponse: health}
	if action := triage.Next; action != nil {
		switch action.Kind {
		case api.AppHealthInspectRequest:
			out.Next = RequestEvidenceRecovery(args.App, action.RequestID)
		case api.AppHealthInspectBuild:
			if action.DeploymentID != "" {
				next := DeploymentBuildLogsRecovery(action.DeploymentID)
				out.Next = &next
			}
		}
	}
	if !args.Routes {
		return out, nil
	}
	routes := m.discoverDebugRoutes(ctx, args.appArgs, health)
	if routes.Status == "failing_routes" {
		// Keep the original pinned capture arguments across reconnects.
		const capture = "gregale_get_scoped_incident_bundle"
		switch {
		case m.visibleTool(ctx, capture) != nil:
			routes.CaptureStatus = "available"
		case m.toolListedForContext(ctx, capture):
			routes.CaptureStatus = "find_tool"
		default:
			routes.CaptureStatus = "select_diagnose"
		}
	}
	out.Routes = &routes
	if routes.WindowEnd == nil {
		return out, nil
	}
	return &guardedRead{value: out, check: func(ctx context.Context) error {
		app, env, err := m.scopedIncidentTarget(ctx, args.appArgs)
		if err != nil {
			return err
		}
		if health.AppID != app.ID || env.ID != health.EnvironmentID || (env.ID != "" && health.ProjectID != env.ProjectID) ||
			!m.requestReadAllowed(args.App, app.ID) {
			return invalid("app_access_denied", "app, environment, or request diagnostic access changed during route discovery")
		}
		return nil
	}}, nil
}

func (m *management) getRoutes(ctx context.Context, args appArgs) (any, error) {
	app, env, err := m.appEnvironment(ctx, args.App, args.Project, args.Environment, false)
	if err != nil {
		return nil, err
	}
	out, err := m.client.GetScopedAppRoutes(ctx, args.App, args.Environment)
	if err != nil {
		return nil, err
	}
	if out.AppID != app.ID || out.Scope != normalizedScope(args.Environment) || out.EnvironmentID != env.ID || out.ProjectID != env.ProjectID || out.Coverage != "deployment_attributed_history" {
		return nil, invalid("invalid_response", "route response lacks exact environment attribution")
	}
	return out, nil
}
func (m *management) getOperationalSummary(ctx context.Context, args appArgs) (any, error) {
	app, env, err := m.appEnvironment(ctx, args.App, args.Project, args.Environment, false)
	if err != nil {
		return nil, err
	}
	out, err := m.client.GetScopedOperationalSummary(ctx, args.App, args.Environment)
	if err != nil {
		return nil, err
	}
	if out.AppID != app.ID || out.Scope != normalizedScope(args.Environment) || out.EnvironmentID != env.ID || out.ProjectID != env.ProjectID || out.Recovery.Coverage != "explicit_scope_only" {
		return nil, invalid("invalid_response", "operational response lacks exact environment attribution")
	}
	for _, r := range out.Recovery.Rollbacks {
		if normalizedScope(r.Scope) != out.Scope {
			return nil, invalid("invalid_response", "recovery response contains another environment")
		}
	}
	if out.Health != nil && (out.Health.AppID != app.ID || out.Health.Scope != out.Scope || out.Health.EnvironmentID != env.ID || out.Health.ProjectID != env.ProjectID) {
		return nil, invalid("invalid_response", "health response contains another environment")
	}
	if out.Monitoring.Available && out.Monitoring.RouteBudgets == nil {
		return nil, invalid("invalid_response", "available scoped monitoring lacks route budget evidence")
	}
	if b := out.Monitoring.RouteBudgets; b != nil {
		if b.Scope != out.Scope || b.EnvironmentID != env.ID || b.ProjectID != env.ProjectID || (b.BudgetSource != "app_policy" && b.BudgetSource != "environment_policy") || (b.BudgetSource == "environment_policy" && (b.BudgetRevision <= 0 || b.Report.Revision != b.BudgetRevision)) || b.Report.AppID != app.ID || b.Report.DeploymentID != out.Monitoring.DeploymentID || b.Report.CustomerGroupBy != "" || b.Report.Customers != nil || routemonitor.ValidateReport(b.Report) != nil || !out.Monitoring.Available || out.Monitoring.Status != b.Report.Status || out.Monitoring.Coverage != "deployment_attributed_current_windows" {
			return nil, invalid("invalid_response", "route budget response contains another environment or customer cohorts")
		}
		if out.Monitoring.CheckedAt == nil || !out.Monitoring.CheckedAt.Equal(b.Report.CheckedAt) || time.Since(b.Report.CheckedAt) > api.AppHealthEvidenceMaxAge || b.Report.CheckedAt.After(time.Now().Add(api.AppHealthEvidenceMaxAge)) {
			return nil, invalid("invalid_response", "scoped route budget report is stale or has inconsistent observation time")
		}
		for _, route := range b.Report.Routes {
			if len(route.PooledWindows) != 0 {
				return nil, invalid("invalid_response", "scoped budget response reused pooled history")
			}
		}
	}
	return out, nil
}

type rollbackArgs struct {
	App         string `json:"app"`
	OperationID string `json:"operation_id" jsonschema:"From checked rollback"`
}

func (m *management) getRollback(ctx context.Context, args rollbackArgs) (any, error) {
	if err := validateSegment(args.App, "app"); err != nil {
		return nil, err
	}
	if err := validateSegment(args.OperationID, "operation_id"); err != nil {
		return nil, err
	}
	op, err := m.client.GetRollbackOperation(ctx, args.App, args.OperationID)
	if err != nil {
		return nil, err
	}
	if err := m.deploymentAccess(ctx, api.DeploymentResponse{AppID: op.AppID, Scope: op.Scope}); err != nil {
		return nil, err
	}
	blockers := make([]string, 0, len(op.Blockers))
	for _, finding := range op.Blockers {
		if finding.Code != "" {
			blockers = append(blockers, finding.Code)
		}
	}
	out := map[string]any{"id": op.ID, "app_id": op.AppID, "scope": op.Scope, "target_deployment_id": op.TargetDeploymentID, "current_deployment_id": op.CurrentDeploymentID, "status": op.Status, "code": op.Code, "blocker_codes": blockers, "service": op.Service, "created_at": op.CreatedAt, "updated_at": op.UpdatedAt, "completed_at": op.CompletedAt}
	if op.PromotionAttemptID != "" {
		out["promotion_attempt_id"] = op.PromotionAttemptID
		out["verification_path"] = op.VerificationPath
		if op.ComparisonID != "" {
			out["comparison_id"] = op.ComparisonID
		}
		if op.RestoreLastPassing {
			out["restore_last_passing"] = true
		}
		if op.ServingVerification != nil {
			out["serving_verification"] = op.ServingVerification
		}
	}
	return out, nil
}
