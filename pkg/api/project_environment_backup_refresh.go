package api

import (
	"time"

	"github.com/google/uuid"
)

// ProjectEnvironmentBackupRefreshRef selects an operation for a database
// currently bound to the destination environment.
type ProjectEnvironmentBackupRefreshRef struct {
	DatabaseID, OperationID string
}

func ParseProjectEnvironmentBackupRefreshRef(database, operation string) (*ProjectEnvironmentBackupRefreshRef, error) {
	if database == "" && operation == "" {
		return nil, nil
	}
	if !validEnvironmentBackupUUID(database) || !validEnvironmentBackupUUID(operation) {
		return nil, ErrValidation("database_id and refresh_id must both be canonical UUIDs")
	}
	return &ProjectEnvironmentBackupRefreshRef{DatabaseID: database, OperationID: operation}, nil
}

func validEnvironmentBackupUUID(value string) bool {
	id, err := uuid.Parse(value)
	return err == nil && id != uuid.Nil && id.String() == value
}

// ProjectEnvironmentBackupRefreshStatus is the operation evidence from the
// same snapshot as the environment's current backup verdict.
type ProjectEnvironmentBackupRefreshStatus struct {
	OperationID string `json:"operation_id"`
	State       string `json:"state"`
	ArchiveID   string `json:"archive_id,omitempty"`
	ErrorCode   string `json:"error_code,omitempty"`
}

func (r ProjectEnvironmentBackupRefreshStatus) Done() bool {
	return r.State == "passed" || r.State == "failed"
}

func (r ProjectEnvironmentBackupRefreshStatus) valid() bool {
	if !validEnvironmentBackupUUID(r.OperationID) || r.ArchiveID != "" && !validEnvironmentBackupUUID(r.ArchiveID) {
		return false
	}
	switch r.State {
	case "exporting", "delivering":
		return r.ArchiveID == ""
	case "awaiting_verification", "verifying", "cleaning_up", "passed":
		return r.ArchiveID != ""
	case "failed":
		return r.ErrorCode != ""
	default:
		return false
	}
}

func (r ProjectEnvironmentBackupCheckResponse) RefreshStatus(databaseID string) *ProjectEnvironmentBackupRefreshStatus {
	for _, row := range r.Databases {
		if row.BackupCheck.DatabaseID == databaseID {
			return row.Refresh
		}
	}
	return nil
}

const CheckEnvironmentPostgresBackupsTool = "gregale_check_environment_postgres_backups"

// ProjectEnvironmentBackupFollowUp describes an exact read or preview. The
// native plan and apply routes enforce their own permissions and approval.
type ProjectEnvironmentBackupFollowUp struct {
	Code        string            `json:"code"`
	CommandArgs []string          `json:"command_args"`
	MCPTool     string            `json:"mcp_tool,omitempty"`
	MCPArgs     map[string]string `json:"mcp_args,omitempty"`
}

func (r ProjectEnvironmentBackupCheckResponse) backupRefreshFollowUp(row ProjectEnvironmentBackupDatabase, org string) *ProjectEnvironmentBackupFollowUp {
	db := row.BackupCheck.DatabaseID
	if op := row.Refresh; op != nil && !op.Done() {
		return r.followBackupRefresh(db, op.OperationID, org)
	}
	switch row.DeliveryErrorCode {
	case "destination_unavailable", "delivery_failed", "archive_exceeds_bucket_upload_limit":
		return &ProjectEnvironmentBackupFollowUp{Code: "inspect_backup_destination",
			CommandArgs: append(backupRefreshCommand(org), "postgres", "backup-schedule", db, "--json")}
	}
	if row.BackupCheck.Status != "stale" || !row.RefreshPlanAvailable {
		return nil
	}
	return r.planBackupRefresh(row, org)
}

func (r ProjectEnvironmentBackupCheckResponse) followBackupRefresh(databaseID, operationID, org string) *ProjectEnvironmentBackupFollowUp {
	args := append(backupRefreshCommand(org), "environment", "backup-check", r.ProjectSlug, r.Environment, "--database-id", databaseID, "--refresh-id", operationID)
	mcpArgs := map[string]string{"project": r.ProjectSlug, "environment": r.Environment, "database_id": databaseID, "refresh_id": operationID}
	if r.Policy == nil || r.Policy.MaxAgeSeconds == 0 {
		age := time.Duration(r.MaxAgeSeconds * float64(time.Second)).String()
		args = append(args, "--max-age", age)
		mcpArgs["max_age"] = age
	}
	return &ProjectEnvironmentBackupFollowUp{
		Code: "follow_backup_refresh", CommandArgs: append(args, "--json"),
		MCPTool: CheckEnvironmentPostgresBackupsTool, MCPArgs: mcpArgs,
	}
}

func (r ProjectEnvironmentBackupCheckResponse) planBackupRefresh(row ProjectEnvironmentBackupDatabase, org string) *ProjectEnvironmentBackupFollowUp {
	db := row.BackupCheck.DatabaseID
	action := &ProjectEnvironmentBackupFollowUp{
		Code: "plan_backup_refresh", CommandArgs: append(backupRefreshCommand(org), "postgres", "backup", "refresh", db, "--plan", "--json"),
	}
	var app string
	for _, b := range row.Bindings {
		if ValidAppSlug(b.WorkloadSlug) && (app == "" || b.WorkloadSlug < app) {
			app = b.WorkloadSlug
		}
	}
	if app != "" {
		action.MCPTool = "gregale_plan_postgres_backup_refresh"
		action.MCPArgs = map[string]string{"app": app, "project": r.ProjectSlug, "environment": r.Environment, "database": db}
	}
	return action
}

func backupRefreshCommand(org string) []string {
	if org != "" {
		return []string{"gregale", "--org", org}
	}
	return []string{"gregale"}
}
