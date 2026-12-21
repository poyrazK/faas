package mcpmanagement

import (
	"context"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
)

const environmentBackupAlertsTool = "gregale_list_environment_postgres_backup_alerts"

type environmentBackupAlertsArgs struct {
	Limit  int    `json:"limit,omitempty" jsonschema:"Candidate page size from 1 to 20, default 10"`
	Cursor string `json:"cursor,omitempty" jsonschema:"next_cursor from the previous page with the same consent"`
}

func (m *management) listEnvironmentPostgresBackupAlerts(ctx context.Context, args environmentBackupAlertsArgs) (any, error) {
	opts, empty, err := m.environmentBackupInventoryOptions(args)
	if err != nil {
		return nil, err
	}
	if empty {
		return api.ProjectEnvironmentBackupAlertPage{Items: []api.ProjectEnvironmentBackupAlertItem{}, CoverageComplete: true}, nil
	}
	page, err := m.client.ListProjectEnvironmentBackupAlerts(ctx, opts)
	if err != nil {
		return nil, err
	}
	canPlan := m.toolNames[planEnvironmentBackupBatchTool] && m.toolListedForContext(ctx, planEnvironmentBackupBatchTool)
	canCheck := m.toolNames[environmentBackupCheckTool] && m.toolListedForContext(ctx, environmentBackupCheckTool)
	visible := make([]api.ProjectEnvironmentBackupAlertItem, 0, len(page.Items))
	for _, item := range page.Items {
		if !m.environmentBackupInventoryAllowed(item.Project, item.Environment, item.ProjectID, item.EnvironmentID, item.Workloads) {
			page.CoverageComplete = false
			continue
		}
		if item.FollowUp.MCPTool == planEnvironmentBackupBatchTool && !canPlan {
			item.FollowUp = item.CheckFollowUp(m.client.ProjectOrganization())
			item.BackupCheckFollowUp = nil
		}
		if item.FollowUp.MCPTool == environmentBackupCheckTool && !canCheck {
			item.FollowUp.MCPTool, item.FollowUp.MCPArgs = "", nil
		}
		if check := item.BackupCheckFollowUp; check != nil && !canCheck {
			check.MCPTool, check.MCPArgs = "", nil
		}
		for i := range item.CompletionForecasts {
			forecast := &item.CompletionForecasts[i].Forecast
			forecast.FollowUp = m.environmentBackupVisibleFollowUp(ctx, forecast.FollowUp)
		}
		visible = append(visible, item)
	}
	page.Items = visible
	return page, nil
}

func (m *management) environmentBackupInventoryOptions(args environmentBackupAlertsArgs) (api.ProjectEnvironmentBackupAlertListOptions, bool, error) {
	opts := api.ProjectEnvironmentBackupAlertListOptions{Limit: args.Limit, Cursor: args.Cursor}
	if args.Limit < 0 || args.Limit > api.ProjectEnvironmentBackupAlertsMaxLimit || len(args.Cursor) > 256 {
		return opts, false, invalid("invalid_argument", "use a page size from 1 to 20 and the returned next_cursor")
	}
	if m.opts.Environments == nil && m.opts.AllowedApps != nil {
		return opts, false, invalid("environment_access_denied", "read environment backup inventory with named environment consent")
	}
	if consent := m.opts.Environments; consent != nil {
		for _, grant := range consent.Named {
			opts.EnvironmentIDs = append(opts.EnvironmentIDs, grant.EnvironmentID)
		}
		slices.Sort(opts.EnvironmentIDs)
		opts.EnvironmentIDs = slices.Compact(opts.EnvironmentIDs)
		if len(opts.EnvironmentIDs) == 0 {
			if args.Cursor != "" {
				return opts, false, invalid("invalid_argument", "no environments are in consent for this cursor")
			}
			return opts, true, nil
		}
	}
	return opts, false, nil
}

func (m *management) environmentBackupInventoryAllowed(project, environment, projectID, environmentID string, workloads []api.ProjectEnvironmentBackupWorkload) bool {
	if consent := m.opts.Environments; consent != nil {
		grant, ok := consent.Named[project+"/"+environment]
		if !ok || grant.ProjectID != projectID || grant.EnvironmentID != environmentID {
			return false
		}
	}
	return m.environmentBackupWorkloadsAllowed(workloads, project, environment)
}
