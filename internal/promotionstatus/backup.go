package promotionstatus

import "github.com/onebox-faas/faas/pkg/api"

// BackupCheckFollowUp links a valid admission receipt to a fresh check of the
// named destination. The check resolves the saved policy when called.
func BackupCheckFollowUp(status api.ProjectEnvironmentPromotionStatusResponse, command []string) *api.ProjectEnvironmentBackupFollowUp {
	if status.BackupReceipt == nil || !status.BackupReceipt.Valid() ||
		!api.ValidProjectSlug(status.ProjectSlug) || !api.ValidProjectEnvironmentSlug(status.ToEnvironment) {
		return nil
	}
	return &api.ProjectEnvironmentBackupFollowUp{
		Code:        "check_environment_backups",
		CommandArgs: append(command, "environment", "backup-check", status.ProjectSlug, status.ToEnvironment, "--json"),
		MCPTool:     api.CheckEnvironmentPostgresBackupsTool,
		MCPArgs:     map[string]string{"project": status.ProjectSlug, "environment": status.ToEnvironment},
	}
}
