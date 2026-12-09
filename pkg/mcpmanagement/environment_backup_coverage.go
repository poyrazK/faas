package mcpmanagement

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const environmentBackupCoverageTool = "gregale_list_environment_postgres_backup_coverage"

func (m *management) listEnvironmentPostgresBackupCoverage(ctx context.Context, args environmentBackupAlertsArgs) (any, error) {
	opts, empty, err := m.environmentBackupInventoryOptions(args)
	if err != nil {
		return nil, err
	}
	if empty {
		page := api.ProjectEnvironmentBackupCoveragePage{
			Items: []api.ProjectEnvironmentBackupCoverageItem{}, ObservedAt: time.Now().UTC(), CoverageComplete: true,
		}
		page.Summarize()
		return page, nil
	}
	page, err := m.client.ListProjectEnvironmentBackupCoverage(ctx, opts)
	if err != nil {
		return nil, err
	}
	canCheck := m.toolNames[environmentBackupCheckTool] && m.toolListedForContext(ctx, environmentBackupCheckTool)
	visible := make([]api.ProjectEnvironmentBackupCoverageItem, 0, len(page.Items))
	for _, item := range page.Items {
		if !m.environmentBackupInventoryAllowed(item.Project, item.Environment, item.ProjectID, item.EnvironmentID, item.Workloads) {
			page.CoverageComplete = false
			continue
		}
		if !canCheck {
			item.FollowUp.MCPTool, item.FollowUp.MCPArgs = "", nil
		}
		visible = append(visible, item)
	}
	page.Items = visible
	page.Summarize()
	return page, nil
}
