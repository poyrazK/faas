package api

import (
	"context"
	"encoding/hex"
	"net/http"
	"net/url"
	"slices"
	"time"
)

const (
	BackupScheduleRecoveryReady      = "ready"
	BackupScheduleRecoveryBlocked    = "blocked"
	BackupScheduleRecoverySuperseded = "superseded"

	BackupScheduleRecoveryRefreshReady           = "refresh_ready"
	BackupScheduleRecoveryFirstRunNotRetryable   = "first_run_not_retryable"
	BackupScheduleRecoveryScheduleUnavailable    = "schedule_unavailable"
	BackupScheduleRecoveryScheduleBusy           = "schedule_busy"
	BackupScheduleRecoverySourceUnavailable      = "source_unavailable"
	BackupScheduleRecoveryDestinationUnavailable = "destination_unavailable"
	BackupScheduleRecoveryRevisionChanged        = "schedule_revision_changed"
	BackupScheduleRecoveryAlreadyStarted         = "recovery_already_started"
)

type ProjectBackupScheduleRecoveryScope struct {
	PlanID                 string                                    `json:"plan_id"`
	Project                string                                    `json:"project"`
	ProjectID              string                                    `json:"project_id"`
	Database               string                                    `json:"database"`
	DatabaseID             string                                    `json:"database_id"`
	Scope                  string                                    `json:"scope"`
	ReviewedEnvironmentIDs []string                                  `json:"reviewed_environment_ids,omitempty"`
	Environments           []ProjectBackupScheduleHistoryEnvironment `json:"environments"`
	ScheduleRevision       string                                    `json:"schedule_revision,omitempty"`
	FirstRunStatus         string                                    `json:"first_run_status"`
	FirstRunErrorCode      string                                    `json:"first_run_error_code,omitempty"`
	FirstRun               ProjectBackupScheduleHistoryCheck         `json:"first_run"`
}

type ProjectBackupScheduleRecoveryPreview struct {
	ProjectBackupScheduleRecoveryScope
	ObservedAt  time.Time                              `json:"observed_at"`
	Status      string                                 `json:"status"`
	ReasonCode  string                                 `json:"reason_code"`
	RefreshPlan *ManagedPostgresBackupRefreshPlan      `json:"refresh_plan,omitempty"`
	Approval    *ProjectBackupScheduleRecoveryApproval `json:"approval,omitempty"`
}

type ProjectBackupScheduleRecoveryApproval struct {
	OperationID string                                   `json:"operation_id"`
	APIPath     string                                   `json:"api_path"`
	Request     StartManagedPostgresBackupRefreshRequest `json:"request"`
	CommandArgs []string                                 `json:"command_args"`
}

func (r ProjectBackupScheduleFirstRun) RecoveryScope(org string) ProjectBackupScheduleRecoveryScope {
	environments := make([]ProjectBackupScheduleHistoryEnvironment, 0, len(r.Environments))
	for _, row := range r.Environments {
		environments = append(environments, ProjectBackupScheduleHistoryEnvironment{
			Environment: row.Environment, EnvironmentID: row.EnvironmentID, Workloads: row.Workloads,
		})
	}
	return ProjectBackupScheduleRecoveryScope{
		PlanID: r.PlanID, Project: r.Project, ProjectID: r.ProjectID, Database: r.Database, DatabaseID: r.DatabaseID,
		Scope: r.Scope, ReviewedEnvironmentIDs: r.ReviewedEnvironmentIDs, Environments: environments, ScheduleRevision: r.ScheduleRevision,
		FirstRunStatus: r.Status, FirstRunErrorCode: r.ErrorCode,
		FirstRun: (ProjectBackupScheduleHistoryItem{PlanID: r.PlanID, DatabaseID: r.DatabaseID}).FirstRunCheck(r.Project, org),
	}
}

func (r ProjectBackupScheduleFirstRun) RecoveryPreview(org string, observedAt time.Time) ProjectBackupScheduleRecoveryPreview {
	return ProjectBackupScheduleRecoveryPreview{
		ProjectBackupScheduleRecoveryScope: r.RecoveryScope(org), ObservedAt: observedAt,
		Status: BackupScheduleRecoveryBlocked, ReasonCode: BackupScheduleRecoveryFirstRunNotRetryable,
	}
}

func (r ProjectBackupScheduleRecoveryScope) LinkedApproval(org, operation, digest string) ProjectBackupScheduleRecoveryApproval {
	return ProjectBackupScheduleRecoveryApproval{
		OperationID: operation,
		APIPath: recoverySchedulePath(r.Project, r.PlanID, org) + "/recovery/" + url.PathEscape(operation) +
			"?" + url.Values{"database": {r.DatabaseID}}.Encode(),
		Request:     StartManagedPostgresBackupRefreshRequest{PlanDigest: digest},
		CommandArgs: append(r.recoveryCommand(org), "--yes", "--operation-id", operation, "--plan-digest", digest, "--json"),
	}
}

func (p ManagedPostgresBackupRefreshPlan) RecoveryApproval(org, operation string) ProjectBackupScheduleRecoveryApproval {
	return ProjectBackupScheduleRecoveryApproval{
		OperationID: operation,
		APIPath:     postgresBackupRefreshPath(org, p.DatabaseID) + "/" + url.PathEscape(operation),
		Request:     StartManagedPostgresBackupRefreshRequest{PlanDigest: p.PlanDigest},
		CommandArgs: append(backupRefreshCommand(org), "postgres", "backup", "refresh", p.DatabaseID, "--yes",
			"--operation-id", operation, "--plan-digest", p.PlanDigest, "--json"),
	}
}

func (c *Client) PreviewProjectBackupScheduleRecovery(ctx context.Context, project, planID, database string) (ProjectBackupScheduleRecoveryPreview, error) {
	var preview ProjectBackupScheduleRecoveryPreview
	if !ValidProjectSlug(project) || !validEnvironmentBackupUUID(planID) ||
		!ValidManagedPostgresDatabaseName(database) && !validEnvironmentBackupUUID(database) {
		return preview, ErrValidation("a project slug, reviewed plan UUID, and database name or canonical UUID are required")
	}
	query := url.Values{"database": {database}}
	path := recoverySchedulePath(project, planID, "") + "/recovery-preview?" + query.Encode()
	if err := c.do(ctx, http.MethodGet, path, nil, &preview); err != nil {
		return preview, err
	}
	if !preview.validFor(project, planID, database, c.ProjectOrganization()) {
		return ProjectBackupScheduleRecoveryPreview{}, ErrValidation("recovery preview did not match the requested backup schedule plan")
	}
	return preview, nil
}

func (p ProjectBackupScheduleRecoveryScope) validFor(project, planID, database, org string) bool {
	ref := ProjectEnvironmentBackupSchedulePreview{DatabaseID: p.DatabaseID, DatabaseName: p.Database}
	row := ProjectBackupScheduleHistoryItem{PlanID: p.PlanID, DatabaseID: p.DatabaseID, Scope: p.Scope,
		ReviewedEnvironmentIDs: p.ReviewedEnvironmentIDs, Environments: p.Environments}
	firstRun := row.FirstRunCheck(project, org)
	if p.Project != project || p.PlanID != planID || !validEnvironmentBackupUUID(p.ProjectID) ||
		!validEnvironmentBackupUUID(p.DatabaseID) || !ValidManagedPostgresDatabaseName(p.Database) || !ref.MatchesDatabase(database) ||
		!row.validScope() || p.FirstRunStatus == "" ||
		p.ScheduleRevision != "" && !validEnvironmentBackupUUID(p.ScheduleRevision) ||
		p.FirstRun.APIPath != firstRun.APIPath || !slices.Equal(p.FirstRun.CommandArgs, firstRun.CommandArgs) {
		return false
	}
	return true
}

func (p ProjectBackupScheduleRecoveryPreview) validFor(project, planID, database, org string) bool {
	if p.ObservedAt.IsZero() || !p.ProjectBackupScheduleRecoveryScope.validFor(project, planID, database, org) {
		return false
	}
	run := ProjectBackupScheduleFirstRun{Status: p.FirstRunStatus, ErrorCode: p.FirstRunErrorCode}
	retryable := run.RetryableDeliveryFailure() && validEnvironmentBackupUUID(p.ScheduleRevision)
	if p.ReasonCode == BackupScheduleRecoveryRefreshReady {
		return retryable && p.Status == BackupScheduleRecoveryReady && p.validApproval(org)
	}
	if p.RefreshPlan != nil || p.Approval != nil {
		return false
	}
	switch p.ReasonCode {
	case BackupScheduleRecoveryRevisionChanged:
		return p.Status == BackupScheduleRecoverySuperseded && (retryable || run.Status == "superseded")
	case BackupScheduleRecoveryFirstRunNotRetryable:
		return p.Status == BackupScheduleRecoveryBlocked && !retryable && run.Status != "superseded"
	case BackupScheduleRecoveryScheduleUnavailable, BackupScheduleRecoveryScheduleBusy,
		BackupScheduleRecoverySourceUnavailable, BackupScheduleRecoveryDestinationUnavailable, BackupScheduleRecoveryAlreadyStarted:
		return p.Status == BackupScheduleRecoveryBlocked && retryable
	default:
		return false
	}
}

func (p ProjectBackupScheduleRecoveryPreview) validApproval(org string) bool {
	plan, approval := p.RefreshPlan, p.Approval
	if plan == nil || approval == nil || plan.DatabaseID != p.DatabaseID ||
		!validEnvironmentBackupUUID(plan.BucketAppID) || !validEnvironmentBackupUUID(plan.BucketID) ||
		!validEnvironmentBackupUUID(approval.OperationID) || plan.NextRunAt.IsZero() {
		return false
	}
	_, timeErr := ParseManagedPostgresBackupDailyTime(plan.DailyAtUTC)
	digest, digestErr := hex.DecodeString(plan.PlanDigest)
	if timeErr != nil || digestErr != nil || len(digest) != 32 || hex.EncodeToString(digest) != plan.PlanDigest {
		return false
	}
	expected := p.LinkedApproval(org, approval.OperationID, plan.PlanDigest)
	if approval.Request != expected.Request {
		return false
	}
	legacy := plan.RecoveryApproval(org, approval.OperationID)
	return approval.APIPath == expected.APIPath && slices.Equal(approval.CommandArgs, expected.CommandArgs) ||
		approval.APIPath == legacy.APIPath && slices.Equal(approval.CommandArgs, legacy.CommandArgs)
}
