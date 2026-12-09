package api

import "slices"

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
	Project       string `json:"project" jsonschema:"Consented project slug"`
	Environment   string `json:"environment" jsonschema:"Consented destination environment"`
	IncludeAtRisk bool   `json:"include_at_risk,omitempty" jsonschema:"Also review passing backups whose next scheduled start is at or after expiry"`
}

// HasDeletingBinding reports whether a destination binding is being removed.
func (d ProjectEnvironmentBackupDatabase) HasDeletingBinding() bool {
	return slices.ContainsFunc(d.Bindings, func(binding ProjectPromotionRecoveryBinding) bool {
		return binding.State == "deleting"
	})
}

// BackupBatchPlanningAction counts distinct databases that can be reviewed
// under the same saved policy used by the batch planner.
func (r ProjectEnvironmentBackupCheckResponse) BackupBatchPlanningAction(organization string) *ProjectEnvironmentBackupBatchFollowUp {
	if r.Status != "blocked" {
		return nil
	}
	return r.backupBatchPlanningAction(organization, false)
}

// ProactiveBackupBatchPlanningAction offers an early refresh preview while the
// destination still passes its saved backup policy.
func (r ProjectEnvironmentBackupCheckResponse) ProactiveBackupBatchPlanningAction(organization string) *ProjectEnvironmentBackupBatchFollowUp {
	if r.Status != "ready" {
		return nil
	}
	return r.backupBatchPlanningAction(organization, true)
}

func (r ProjectEnvironmentBackupCheckResponse) backupBatchPlanningAction(organization string, includeAtRisk bool) *ProjectEnvironmentBackupBatchFollowUp {
	if !r.InventoryComplete || r.MaxAgeSource != "policy" ||
		r.Policy == nil || r.Policy.Revision <= 0 || r.Policy.MaxAgeSeconds <= 0 ||
		float64(r.Policy.MaxAgeSeconds) != r.MaxAgeSeconds ||
		!ValidProjectSlug(r.ProjectSlug) || !ValidProjectEnvironmentSlug(r.Environment) {
		return nil
	}
	eligible := make(map[string]struct{}, len(r.Databases))
	for _, row := range r.Databases {
		if row.HasDeletingBinding() {
			continue
		}
		if includeAtRisk && row.CanPlanAtRiskRefresh() || !includeAtRisk && row.RefreshPlanAvailable {
			eligible[row.BackupCheck.DatabaseID] = struct{}{}
		}
	}
	if len(eligible) < 2 {
		return nil
	}
	args := append(backupRefreshCommand(organization), "environment", "backup-refresh", "plan", r.ProjectSlug, r.Environment)
	code := "plan_backup_refresh_batch"
	if includeAtRisk {
		code = "plan_at_risk_backup_refresh_batch"
		args = append(args, "--include-at-risk")
	}
	return &ProjectEnvironmentBackupBatchFollowUp{
		Code: code, EligibleDatabaseCount: len(eligible),
		CommandArgs: append(args, "--json"),
		MCPTool:     PlanEnvironmentPostgresBackupRefreshTool,
		MCPArgs:     ProjectEnvironmentBackupBatchPlanArgs{Project: r.ProjectSlug, Environment: r.Environment, IncludeAtRisk: includeAtRisk},
	}
}
