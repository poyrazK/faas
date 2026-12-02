package api

const PlanEnvironmentPostgresBackupRefreshTool = "gregale_plan_environment_postgres_backup_refresh"

// ProjectEnvironmentBackupBatchFollowUp points to the read-only planner.
// The planner reviews the current targets before an approval can be requested.
type ProjectEnvironmentBackupBatchFollowUp struct {
	Code                  string                                `json:"code"`
	EligibleDatabaseCount int                                   `json:"eligible_database_count"`
	CommandArgs           []string                              `json:"command_args"`
	MCPTool               string                                `json:"mcp_tool"`
	MCPArgs               ProjectEnvironmentBackupBatchPlanArgs `json:"mcp_args"`
}

type ProjectEnvironmentBackupBatchPlanArgs struct {
	Project     string `json:"project" jsonschema:"Consented project slug"`
	Environment string `json:"environment" jsonschema:"Consented destination environment"`
}

// BackupBatchPlanningAction counts distinct databases that can be reviewed
// under the same saved policy used by the batch planner.
func (r ProjectEnvironmentBackupCheckResponse) BackupBatchPlanningAction(organization string) *ProjectEnvironmentBackupBatchFollowUp {
	if !r.InventoryComplete || r.Status != "blocked" || r.MaxAgeSource != "policy" ||
		r.Policy == nil || r.Policy.Revision <= 0 || r.Policy.MaxAgeSeconds <= 0 ||
		float64(r.Policy.MaxAgeSeconds) != r.MaxAgeSeconds ||
		!ValidProjectSlug(r.ProjectSlug) || !ValidProjectEnvironmentSlug(r.Environment) {
		return nil
	}
	eligible := make(map[string]struct{}, len(r.Databases))
	for _, row := range r.Databases {
		if row.RefreshPlanAvailable {
			eligible[row.BackupCheck.DatabaseID] = struct{}{}
		}
	}
	if len(eligible) < 2 {
		return nil
	}
	args := []string{"gregale"}
	if organization != "" {
		args = append(args, "--org", organization)
	}
	return &ProjectEnvironmentBackupBatchFollowUp{
		Code: "plan_backup_refresh_batch", EligibleDatabaseCount: len(eligible),
		CommandArgs: append(args, "environment", "backup-refresh", "plan", r.ProjectSlug, r.Environment, "--json"),
		MCPTool:     PlanEnvironmentPostgresBackupRefreshTool,
		MCPArgs:     ProjectEnvironmentBackupBatchPlanArgs{Project: r.ProjectSlug, Environment: r.Environment},
	}
}
