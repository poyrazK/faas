package mcpmanagement

import (
	"context"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const environmentBackupCheckTool = api.CheckEnvironmentPostgresBackupsTool

type environmentBackupCheckArgs struct {
	Project     string  `json:"project" jsonschema:"Project slug"`
	Environment string  `json:"environment" jsonschema:"Registered destination environment"`
	DatabaseID  string  `json:"database_id,omitempty" jsonschema:"Exact database UUID for the followed backup refresh"`
	RefreshID   string  `json:"refresh_id,omitempty" jsonschema:"Exact backup refresh operation UUID to follow"`
	MaxAge      *string `json:"max_age,omitempty" jsonschema:"Explicit maximum capture age such as 24h. Omit to use the saved destination policy."`
}

func (m *management) checkEnvironmentPostgresBackups(ctx context.Context, args environmentBackupCheckArgs) (any, error) {
	var maxAge time.Duration
	if args.MaxAge != nil {
		var err error
		maxAge, err = api.ParseManagedPostgresRestoreDrillMaxAge(*args.MaxAge)
		if err != nil {
			return nil, invalid("invalid_argument", err.Error())
		}
	}
	follow, err := api.ParseProjectEnvironmentBackupRefreshRef(args.DatabaseID, args.RefreshID)
	if err != nil {
		return nil, invalid("invalid_argument", err.Error())
	}
	project, target, err := m.environmentAccess(ctx, args.Project, args.Environment, false, false)
	if err != nil {
		return nil, err
	}
	report, err := m.client.GetProjectEnvironmentBackupCheck(ctx, args.Project, args.Environment, maxAge)
	if err != nil {
		return nil, err
	}
	report, err = m.environmentBackupConsent(ctx, report, args, project.ID, target.ID)
	if err != nil || follow == nil || !report.InventoryComplete {
		return report, err
	}
	// Confirm that the database is in the consented destination snapshot
	// before resolving an operation ID, then verify the returned scope again.
	if !slices.ContainsFunc(report.Databases, func(row api.ProjectEnvironmentBackupDatabase) bool {
		return row.BackupCheck.DatabaseID == follow.DatabaseID
	}) {
		return nil, invalid("database_not_bound", "the database is outside the selected destination backup check")
	}
	report, err = m.client.GetProjectEnvironmentBackupCheckForRefresh(ctx, args.Project, args.Environment, maxAge, *follow)
	if err != nil {
		return nil, err
	}
	return m.environmentBackupConsent(ctx, report, args, project.ID, target.ID)
}

func (m *management) environmentBackupConsent(ctx context.Context, report api.ProjectEnvironmentBackupCheckResponse, args environmentBackupCheckArgs, projectID, environmentID string) (api.ProjectEnvironmentBackupCheckResponse, error) {
	if report.ProjectID != projectID || report.EnvironmentID != environmentID {
		return api.ProjectEnvironmentBackupCheckResponse{}, invalid("invalid_response", "environment identity changed during the backup check")
	}
	if !m.environmentBackupWorkloadsAllowed(report.Workloads, args.Project, args.Environment) {
		report.Status, report.Code = "incomplete", "environment_backup_check_consent_incomplete"
		report.InventoryComplete = false
		report.ActiveAlert = nil
		report.NextSteps = nil
		report.BatchFollowUp = nil
		report.ProactiveBatchFollowUp = nil
		report.Workloads = []api.ProjectEnvironmentBackupWorkload{}
		report.Databases = []api.ProjectEnvironmentBackupDatabase{}
		report.FreshUntil, report.SecondsRemaining, report.FirstExpiringDatabaseID = nil, nil, ""
	}
	if (report.BatchFollowUp != nil || report.ProactiveBatchFollowUp != nil) &&
		(!m.toolNames[planEnvironmentBackupBatchTool] || !m.toolListedForContext(ctx, planEnvironmentBackupBatchTool)) {
		report.BatchFollowUp = nil
		report.ProactiveBatchFollowUp = nil
	}
	if alert := report.ActiveAlert; alert != nil && alert.FollowUp != nil &&
		(!m.toolNames[environmentBackupCheckTool] || !m.toolListedForContext(ctx, environmentBackupCheckTool)) {
		selected := *alert
		follow := *alert.FollowUp
		follow.MCPTool, follow.MCPArgs = "", nil
		selected.FollowUp = &follow
		report.ActiveAlert = &selected
	}
	for i := range report.Databases {
		row := &report.Databases[i]
		timing := row.ScheduleTiming
		if timing == nil {
			continue
		}
		selection := *timing
		selection.FollowUp = m.environmentBackupVisibleFollowUp(ctx, selection.FollowUp)
		if timing.CompletionForecast != nil {
			forecast := *timing.CompletionForecast
			forecast.FollowUp = m.environmentBackupVisibleFollowUp(ctx, forecast.FollowUp)
			selection.CompletionForecast = &forecast
		}
		row.ScheduleTiming = &selection
	}
	return report, nil
}

func (m *management) environmentBackupVisibleFollowUp(ctx context.Context, action *api.ProjectEnvironmentBackupFollowUp) *api.ProjectEnvironmentBackupFollowUp {
	if action == nil || action.MCPTool == "" || m.toolNames[action.MCPTool] && m.toolListedForContext(ctx, action.MCPTool) {
		return action
	}
	follow := *action
	follow.MCPTool, follow.MCPArgs = "", nil
	return &follow
}

func (m *management) environmentBackupWorkloadsAllowed(workloads []api.ProjectEnvironmentBackupWorkload, project, environment string) bool {
	for _, workload := range workloads {
		if !m.appIDAllowed(workload.AppID) ||
			m.opts.AllowedApps != nil && m.opts.AllowedApps[workload.WorkloadSlug] != workload.AppID ||
			m.opts.Environments != nil && m.opts.Environments.Named[project+"/"+environment].Apps[workload.WorkloadSlug] != workload.AppID {
			return false
		}
	}
	return true
}
