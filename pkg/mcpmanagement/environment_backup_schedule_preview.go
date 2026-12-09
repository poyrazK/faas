package mcpmanagement

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
)

const environmentBackupSchedulePreviewTool = "gregale_preview_environment_postgres_backup_schedule"

type environmentBackupSchedulePreviewArgs struct {
	Project     string `json:"project" jsonschema:"Project slug"`
	Environment string `json:"environment" jsonschema:"Registered destination environment"`
	Database    string `json:"database" jsonschema:"Name or exact UUID of a database bound to the destination"`
	DailyAtUTC  string `json:"daily_at_utc" jsonschema:"Proposed daily UTC start in HH:MM format"`
}

func (m *management) previewEnvironmentPostgresBackupSchedule(ctx context.Context, args environmentBackupSchedulePreviewArgs) (any, error) {
	if _, err := api.ParseProjectEnvironmentBackupScheduleProposal(args.Database, args.DailyAtUTC); err != nil {
		return nil, invalid("invalid_argument", err.Error())
	}
	project, target, err := m.environmentAccess(ctx, args.Project, args.Environment, false, false)
	if err != nil {
		return nil, err
	}
	preview, err := m.client.PreviewProjectEnvironmentBackupSchedule(ctx, args.Project, args.Environment, args.Database, args.DailyAtUTC)
	if err != nil {
		return nil, err
	}
	if preview.ProjectID != project.ID || preview.EnvironmentID != target.ID {
		return nil, invalid("invalid_response", "environment identity changed during the backup schedule preview")
	}
	if !m.environmentBackupWorkloadsAllowed(preview.Workloads, args.Project, args.Environment) {
		return nil, invalid("app_access_denied", "backup schedule preview requires consent for every destination workload")
	}
	return preview, nil
}
