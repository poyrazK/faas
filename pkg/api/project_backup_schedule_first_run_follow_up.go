package api

import (
	"slices"
	"time"
)

const RecommendProjectPostgresBackupScheduleTool = "gregale_recommend_project_postgres_backup_schedule"

type ProjectBackupScheduleRecommendationArgs struct {
	Project                string   `json:"project" jsonschema:"Project slug"`
	Database               string   `json:"database" jsonschema:"Name or exact UUID of a database bound to a protected environment"`
	WindowUTC              string   `json:"window_utc" jsonschema:"Allowed daily start window in UTC as HH:MM-HH:MM"`
	MinimumHeadroomSeconds int64    `json:"minimum_headroom_seconds,omitempty" jsonschema:"Minimum whole seconds from latest projected completion to expiry (default 0)"`
	EnvironmentIDs         []string `json:"environment_ids,omitempty" jsonschema:"Exact protected environment UUIDs to compare within the caller's consent"`
}

type BackupScheduleFirstRunFollowUp struct {
	Code        string                                   `json:"code"`
	CommandArgs []string                                 `json:"command_args"`
	MCPTool     string                                   `json:"mcp_tool,omitempty"`
	MCPArgs     *ProjectBackupScheduleRecommendationArgs `json:"mcp_args,omitempty"`
}

// RetryableDeliveryFailure reports whether the recorded delivery error permits a refresh preview.
func (r ProjectBackupScheduleFirstRun) RetryableDeliveryFailure() bool {
	if r.Status != "delivery_failed" {
		return false
	}
	switch r.ErrorCode {
	case "archive_unavailable", "export_expired", "export_unavailable", "run_deadline_exceeded", "source_unavailable":
		return true
	default:
		return false
	}
}

// RecoveryFollowUp describes a read or preview for the recorded outcome.
func (r ProjectBackupScheduleFirstRun) RecoveryFollowUp(org string, canPlanRefresh bool) *BackupScheduleFirstRunFollowUp {
	if r.ErrorCode == "source_deleted" || !ValidProjectSlug(r.Project) || !validEnvironmentBackupUUID(r.DatabaseID) || org != "" && ValidateOrgSlug(org) != "" {
		return nil
	}
	args := append(backupRefreshCommand(org), "postgres")
	switch r.Status {
	case "verification_failed":
		if validEnvironmentBackupUUID(r.VerificationRunID) {
			return &BackupScheduleFirstRunFollowUp{Code: "inspect_backup_verification",
				CommandArgs: append(args, "backup", "status", r.DatabaseID, "--run-id", r.VerificationRunID, "--json")}
		}
	case "delivery_failed":
		switch r.ErrorCode {
		case "destination_unavailable", "archive_exceeds_bucket_upload_limit", "delivery_failed":
			return &BackupScheduleFirstRunFollowUp{Code: "inspect_backup_destination",
				CommandArgs: append(args, "backup-schedule", r.DatabaseID, "--json")}
		default:
			if canPlanRefresh && r.RetryableDeliveryFailure() {
				return &BackupScheduleFirstRunFollowUp{Code: "plan_backup_refresh",
					CommandArgs: append(args, "backup", "refresh", r.DatabaseID, "--plan", "--json")}
			}
		}
	case "missed_headroom":
		if followUp := r.earlierBackupSchedule(args); followUp != nil {
			return followUp
		}
	case "superseded", "verification_unavailable", "tracking_unavailable":
	default:
		return nil
	}
	return &BackupScheduleFirstRunFollowUp{Code: "inspect_backup_schedule",
		CommandArgs: append(args, "backup-schedule", r.DatabaseID, "--json")}
}

func (r ProjectBackupScheduleFirstRun) earlierBackupSchedule(args []string) *BackupScheduleFirstRunFollowUp {
	if r.ScheduledAt == nil || r.ScheduledAt.IsZero() || r.MinimumHeadroomSeconds < 0 || r.MinimumHeadroomSeconds > maxBackupScheduleHeadroomSeconds {
		return nil
	}
	var ids []string
	switch r.Scope {
	case BackupScheduleImpactSelectedScope:
		ids = slices.Clone(r.ReviewedEnvironmentIDs)
	case BackupScheduleImpactProjectScope:
		for _, row := range r.Environments {
			ids = append(ids, row.EnvironmentID)
		}
	}
	if len(ids) == 0 || ValidateProjectBackupScheduleImpactEnvironmentIDs(ids) != nil {
		return nil
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)

	start := r.ScheduledAt.UTC()
	window := start.Add(-6*time.Hour).Format("15:04") + "-" + start.Add(-time.Minute).Format("15:04")
	margin := (time.Duration(r.MinimumHeadroomSeconds) * time.Second).String()
	args = append(args, "backup-schedule", r.DatabaseID, "--project", r.Project, "--plan", "--window", window, "--min-headroom", margin)
	for _, id := range ids {
		args = append(args, "--environment-id", id)
	}
	return &BackupScheduleFirstRunFollowUp{
		Code: "preview_earlier_backup_schedule", CommandArgs: append(args, "--json"),
		MCPTool: RecommendProjectPostgresBackupScheduleTool,
		MCPArgs: &ProjectBackupScheduleRecommendationArgs{
			Project: r.Project, Database: r.DatabaseID, WindowUTC: window, MinimumHeadroomSeconds: r.MinimumHeadroomSeconds, EnvironmentIDs: ids,
		},
	}
}
