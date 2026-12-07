package api

import (
	"context"
	"net/http"
	"net/url"
	"reflect"
	"time"
)

const (
	PostgresBackupScheduleRecoveryWebhookEvent = "postgres.backup.schedule_recovery.finished"

	BackupScheduleRecoveryNotStarted = "not_started"
	BackupScheduleRecoveryInProgress = "in_progress"
	BackupScheduleRecoveryVerified   = "verified"
	BackupScheduleRecoveryFailed     = "failed"
)

type BackupScheduleRecoveryReceipt struct {
	Status            string                                 `json:"status"`
	OperationID       string                                 `json:"operation_id,omitempty"`
	RefreshState      string                                 `json:"refresh_state,omitempty"`
	StartedAt         *time.Time                             `json:"started_at,omitempty"`
	FinishedAt        *time.Time                             `json:"finished_at,omitempty"`
	ArchiveID         string                                 `json:"archive_id,omitempty"`
	VerificationRunID string                                 `json:"verification_run_id,omitempty"`
	ErrorCode         string                                 `json:"error_code,omitempty"`
	WebhookDelivery   *BackupScheduleFirstRunWebhookDelivery `json:"webhook_delivery,omitempty"`
}

type ProjectBackupScheduleRecoveryStatus struct {
	ProjectBackupScheduleRecoveryScope
	Recovery         BackupScheduleRecoveryReceipt   `json:"recovery"`
	PromotionChecks  []BackupSchedulePromotionCheck  `json:"promotion_checks"`
	PromotionRecheck *BackupSchedulePromotionRecheck `json:"promotion_recheck,omitempty"`
}

type ProjectBackupScheduleRecoveryStatusOptions struct {
	CheckPromotion bool
}

type StartProjectBackupScheduleRecoveryRequest struct {
	StartManagedPostgresBackupRefreshRequest
	RecoveryWebhook *BackupScheduleFirstRunWebhookRef `json:"recovery_webhook,omitempty"`
}

type PostgresBackupScheduleRecoveryWebhookPayload struct {
	EventID     string    `json:"event_id"`
	PlanID      string    `json:"plan_id"`
	ProjectID   string    `json:"project_id"`
	DatabaseID  string    `json:"database_id"`
	OperationID string    `json:"operation_id"`
	Status      string    `json:"status"`
	ErrorCode   string    `json:"error_code,omitempty"`
	FinishedAt  time.Time `json:"finished_at"`
	StatusPath  string    `json:"status_path"`
}

type BackupSchedulePromotionCheck struct {
	Environment   string   `json:"environment"`
	EnvironmentID string   `json:"environment_id"`
	APIPath       string   `json:"api_path"`
	CommandArgs   []string `json:"command_args"`
}

func projectRecoveryPath(project, org string) string {
	if org != "" {
		return "/v1/orgs/" + url.PathEscape(org) + "/projects/" + url.PathEscape(project)
	}
	return "/v1/projects/" + url.PathEscape(project)
}

func recoverySchedulePath(project, planID, org string) string {
	return projectRecoveryPath(project, org) + "/backup-schedule-changes/" + url.PathEscape(planID)
}

func (s ProjectBackupScheduleRecoveryScope) recoveryCommand(org string) []string {
	return append(backupRefreshCommand(org), "postgres", "backup-schedule-recovery", s.DatabaseID, "--project", s.Project, "--plan-id", s.PlanID)
}

func (s ProjectBackupScheduleRecoveryScope) RecoveryStatusCheck(org string) ProjectBackupScheduleHistoryCheck {
	return ProjectBackupScheduleHistoryCheck{
		APIPath:     recoverySchedulePath(s.Project, s.PlanID, org) + "/recovery-status?" + url.Values{"database": {s.DatabaseID}}.Encode(),
		CommandArgs: append(s.recoveryCommand(org), "--status", "--json"),
	}
}

func (s ProjectBackupScheduleRecoveryScope) RecoveryPromotionChecks(org string) []BackupSchedulePromotionCheck {
	checks := make([]BackupSchedulePromotionCheck, 0, len(s.Environments))
	for _, environment := range s.Environments {
		checks = append(checks, BackupSchedulePromotionCheck{
			Environment: environment.Environment, EnvironmentID: environment.EnvironmentID,
			APIPath:     projectRecoveryPath(s.Project, org) + "/environments/" + url.PathEscape(environment.Environment) + "/backup-check",
			CommandArgs: append(backupRefreshCommand(org), "environment", "backup-check", s.Project, environment.Environment, "--json"),
		})
	}
	return checks
}

func (r BackupScheduleRecoveryReceipt) valid() bool {
	if r.Status == BackupScheduleRecoveryNotStarted {
		return r == (BackupScheduleRecoveryReceipt{Status: BackupScheduleRecoveryNotStarted})
	}
	if !validEnvironmentBackupUUID(r.OperationID) || r.StartedAt == nil || r.StartedAt.IsZero() ||
		r.FinishedAt != nil && r.FinishedAt.Before(*r.StartedAt) ||
		r.ArchiveID != "" && !validEnvironmentBackupUUID(r.ArchiveID) ||
		r.VerificationRunID != "" && !validEnvironmentBackupUUID(r.VerificationRunID) ||
		r.WebhookDelivery != nil && !r.WebhookDelivery.validForOutcome(r.Status == BackupScheduleRecoveryVerified || r.Status == BackupScheduleRecoveryFailed, false) {
		return false
	}
	switch r.RefreshState {
	case "passed":
		return r.Status == BackupScheduleRecoveryVerified && r.FinishedAt != nil && r.ArchiveID != "" && r.VerificationRunID != "" && r.ErrorCode == ""
	case "failed":
		return r.Status == BackupScheduleRecoveryFailed && r.FinishedAt != nil
	case "delivering", "awaiting_verification", "verifying":
		return r.Status == BackupScheduleRecoveryInProgress && r.FinishedAt == nil
	default:
		return false
	}
}

func (c *Client) GetProjectBackupScheduleRecoveryStatus(ctx context.Context, project, planID, database string) (ProjectBackupScheduleRecoveryStatus, error) {
	return c.GetProjectBackupScheduleRecoveryStatusWithOptions(ctx, project, planID, database, ProjectBackupScheduleRecoveryStatusOptions{})
}

func (c *Client) GetProjectBackupScheduleRecoveryStatusWithOptions(ctx context.Context, project, planID, database string, options ProjectBackupScheduleRecoveryStatusOptions) (ProjectBackupScheduleRecoveryStatus, error) {
	return c.projectBackupScheduleRecoveryStatus(ctx, project, planID, database, "", nil, options.CheckPromotion)
}

func (c *Client) StartProjectBackupScheduleRecovery(ctx context.Context, project, planID, database, operation string, request StartManagedPostgresBackupRefreshRequest) (ProjectBackupScheduleRecoveryStatus, error) {
	return c.StartProjectBackupScheduleRecoveryWithWebhook(ctx, project, planID, database, operation,
		StartProjectBackupScheduleRecoveryRequest{StartManagedPostgresBackupRefreshRequest: request})
}

func (c *Client) StartProjectBackupScheduleRecoveryWithWebhook(ctx context.Context, project, planID, database, operation string, request StartProjectBackupScheduleRecoveryRequest) (ProjectBackupScheduleRecoveryStatus, error) {
	if !validEnvironmentBackupUUID(operation) {
		return ProjectBackupScheduleRecoveryStatus{}, ErrValidation("recovery requires the approved operation UUID")
	}
	if request.RecoveryWebhook != nil {
		ref, err := request.RecoveryWebhook.Canonical()
		if err != nil {
			return ProjectBackupScheduleRecoveryStatus{}, err
		}
		request.RecoveryWebhook = &ref
	}
	return c.projectBackupScheduleRecoveryStatus(ctx, project, planID, database, operation, &request, false)
}

func (c *Client) projectBackupScheduleRecoveryStatus(ctx context.Context, project, planID, database, operation string, request *StartProjectBackupScheduleRecoveryRequest, checkPromotion bool) (ProjectBackupScheduleRecoveryStatus, error) {
	var result ProjectBackupScheduleRecoveryStatus
	if !ValidProjectSlug(project) || !validEnvironmentBackupUUID(planID) ||
		!ValidManagedPostgresDatabaseName(database) && !validEnvironmentBackupUUID(database) {
		return result, ErrValidation("a project slug, reviewed plan UUID, and database name or canonical UUID are required")
	}
	path := recoverySchedulePath(project, planID, "")
	method := http.MethodGet
	var body any
	if request == nil {
		path += "/recovery-status"
	} else {
		method, path, body = http.MethodPost, path+"/recovery/"+url.PathEscape(operation), request
	}
	query := url.Values{"database": {database}}
	if checkPromotion {
		query.Set("check_promotion", "true")
	}
	if err := c.do(ctx, method, path+"?"+query.Encode(), body, &result); err != nil {
		return result, err
	}
	org := c.ProjectOrganization()
	if !result.ProjectBackupScheduleRecoveryScope.validFor(project, planID, database, org) ||
		!result.Recovery.valid() || operation != "" && result.Recovery.OperationID != operation ||
		request != nil && request.RecoveryWebhook != nil &&
			(result.Recovery.WebhookDelivery == nil || result.Recovery.WebhookDelivery.WebhookID != request.RecoveryWebhook.WebhookID) ||
		!reflect.DeepEqual(result.PromotionChecks, result.RecoveryPromotionChecks(org)) ||
		checkPromotion != (result.PromotionRecheck != nil) ||
		result.PromotionRecheck != nil && !result.PromotionRecheck.validFor(result.ProjectBackupScheduleRecoveryScope, org) {
		return ProjectBackupScheduleRecoveryStatus{}, ErrValidation("recovery status did not match the reviewed backup schedule")
	}
	return result, nil
}
