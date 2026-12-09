package mcpmanagement

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
)

const projectBackupScheduleHistoryTool = "gregale_list_project_postgres_backup_schedule_history"

type projectBackupScheduleHistoryArgs struct {
	Project  string `json:"project" jsonschema:"Project slug"`
	Database string `json:"database" jsonschema:"Database name or canonical UUID"`
	Limit    *int   `json:"limit,omitempty" jsonschema:"History entries per page from 1 to 20, default 10"`
	Cursor   string `json:"cursor,omitempty" jsonschema:"Opaque next_cursor from a previous page for this project and database"`
}

func (m *management) listProjectPostgresBackupScheduleHistory(ctx context.Context, args projectBackupScheduleHistoryArgs) (any, error) {
	if !api.ValidProjectSlug(args.Project) {
		return nil, invalid("invalid_argument", "a project slug is required")
	}
	options := api.ProjectBackupScheduleHistoryOptions{Cursor: args.Cursor}
	if args.Limit != nil {
		options.Limit = *args.Limit
		if options.Limit < 1 || options.Limit > api.ProjectBackupScheduleHistoryMaxLimit {
			return nil, invalid("invalid_argument", "backup schedule history limit must be between 1 and 20")
		}
	}
	projectID, environmentIDs, err := m.projectBackupScheduleScope(ctx, args.Project)
	if err != nil {
		return nil, err
	}
	page, err := m.client.ListProjectBackupScheduleHistory(ctx, args.Project, args.Database, options)
	if err != nil {
		return nil, err
	}
	if page.ProjectID != projectID {
		return nil, invalid("invalid_response", "project identity changed during the backup schedule history lookup")
	}
	visible := m.visibleBackupScheduleItems(page.Project, projectID, environmentIDs, page.Items)
	page.CoverageComplete = page.CoverageComplete && len(visible) == len(page.Items)
	page.Items = visible
	return page, nil
}

func (m *management) visibleBackupScheduleItems(project, projectID string, environmentIDs []string, items []api.ProjectBackupScheduleHistoryItem) []api.ProjectBackupScheduleHistoryItem {
	visible := items[:0]
	for _, item := range items {
		if m.backupScheduleItemAllowed(project, projectID, environmentIDs, item) {
			item.Recovery = m.visibleBackupScheduleRecoveryReceipt(item.Recovery)
			visible = append(visible, item)
		}
	}
	return visible
}

func (m *management) backupScheduleItemAllowed(project, projectID string, environmentIDs []string, item api.ProjectBackupScheduleHistoryItem) bool {
	if !backupScheduleEnvironmentsAllowed(environmentIDs, item.ReviewedEnvironmentIDs) {
		return false
	}
	for _, row := range item.Environments {
		if !m.environmentBackupInventoryAllowed(project, row.Environment, projectID, row.EnvironmentID, row.Workloads) {
			return false
		}
	}
	return true
}
