package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

type PlanProjectBackupScheduleChangeRequest struct {
	Database               string   `json:"database"`
	DailyAtUTC             string   `json:"daily_at_utc"`
	MinimumHeadroomSeconds int64    `json:"minimum_headroom_seconds,omitempty"`
	EnvironmentIDs         []string `json:"environment_ids,omitempty"`
}

type ProjectBackupScheduleChangePlan struct {
	ID                     string                      `json:"id"`
	ExpiresAt              time.Time                   `json:"expires_at"`
	CurrentDailyAtUTC      string                      `json:"current_daily_at_utc"`
	BucketAppID            string                      `json:"bucket_app_id"`
	BucketID               string                      `json:"bucket_id"`
	MinimumHeadroomSeconds int64                       `json:"minimum_headroom_seconds"`
	Impact                 ProjectBackupScheduleImpact `json:"impact"`
}

type ApplyProjectBackupScheduleChangeRequest struct {
	Database               string                            `json:"database"`
	NotifyFirstRun         bool                              `json:"notify_first_run,omitempty"`
	FirstRunWebhook        *BackupScheduleFirstRunWebhookRef `json:"first_run_webhook,omitempty"`
	FirstRunOverdueWebhook *BackupScheduleFirstRunWebhookRef `json:"first_run_overdue_webhook,omitempty"`
}

type ProjectBackupScheduleChangeReceipt struct {
	PlanID                 string                            `json:"plan_id"`
	ProjectID              string                            `json:"project_id"`
	DatabaseID             string                            `json:"database_id"`
	Database               string                            `json:"database"`
	Status                 string                            `json:"status"`
	AppliedAt              time.Time                         `json:"applied_at"`
	DailyAtUTC             string                            `json:"daily_at_utc"`
	NextRunAt              time.Time                         `json:"next_run_at"`
	NotifyFirstRun         bool                              `json:"notify_first_run,omitempty"`
	FirstRunWebhook        *BackupScheduleFirstRunWebhookRef `json:"first_run_webhook,omitempty"`
	FirstRunOverdueWebhook *BackupScheduleFirstRunWebhookRef `json:"first_run_overdue_webhook,omitempty"`
}

func (r PlanProjectBackupScheduleChangeRequest) Validate() (int16, error) {
	minute, err := ParseProjectEnvironmentBackupScheduleProposal(r.Database, r.DailyAtUTC)
	if err != nil {
		return 0, err
	}
	if r.MinimumHeadroomSeconds < 0 || r.MinimumHeadroomSeconds > maxBackupScheduleHeadroomSeconds {
		return 0, ErrValidation("minimum_headroom_seconds must be a non-negative duration in whole seconds")
	}
	return minute, ValidateProjectBackupScheduleImpactEnvironmentIDs(r.EnvironmentIDs)
}

func (c *Client) PlanProjectBackupScheduleChange(ctx context.Context, project string, request PlanProjectBackupScheduleChangeRequest) (ProjectBackupScheduleChangePlan, error) {
	var plan ProjectBackupScheduleChangePlan
	if !ValidProjectSlug(project) {
		return plan, ErrValidation("a project slug is required")
	}
	minute, err := request.Validate()
	if err != nil {
		return plan, err
	}
	path := "/v1/projects/" + url.PathEscape(project) + "/backup-schedule-changes/plan"
	if err := c.do(ctx, http.MethodPost, path, request, &plan); err != nil {
		return plan, err
	}
	if _, err := ParseManagedPostgresBackupDailyTime(plan.CurrentDailyAtUTC); err != nil || plan.CurrentDailyAtUTC == request.DailyAtUTC ||
		!validEnvironmentBackupUUID(plan.ID) || !validEnvironmentBackupUUID(plan.BucketAppID) || !validEnvironmentBackupUUID(plan.BucketID) ||
		!plan.ExpiresAt.After(plan.Impact.EvaluatedAt) || plan.ExpiresAt.After(plan.Impact.ProposedNextRunAt) ||
		plan.MinimumHeadroomSeconds != request.MinimumHeadroomSeconds ||
		!plan.Impact.validFor(project, request.Database, request.DailyAtUTC, minute, request.EnvironmentIDs) ||
		plan.Impact.ScheduleCandidate(request.MinimumHeadroomSeconds).Status != "fits" {
		return ProjectBackupScheduleChangePlan{}, ErrValidation("backup schedule plan did not match the requested scope or timing")
	}
	return plan, nil
}

func (c *Client) ApplyProjectBackupScheduleChange(ctx context.Context, project, planID string, request ApplyProjectBackupScheduleChangeRequest) (ProjectBackupScheduleChangeReceipt, error) {
	var receipt ProjectBackupScheduleChangeReceipt
	if !ValidProjectSlug(project) || !validEnvironmentBackupUUID(planID) {
		return receipt, ErrValidation("a project slug and reviewed plan UUID are required")
	}
	if !validEnvironmentBackupUUID(request.Database) && !ValidManagedPostgresDatabaseName(request.Database) {
		return receipt, ErrValidation("database must be a name or canonical UUID")
	}
	for _, ref := range []**BackupScheduleFirstRunWebhookRef{&request.FirstRunWebhook, &request.FirstRunOverdueWebhook} {
		if *ref == nil {
			continue
		}
		destination, err := (*ref).Canonical()
		if err != nil {
			return receipt, err
		}
		*ref = &destination
	}
	path := "/v1/projects/" + url.PathEscape(project) + "/backup-schedule-changes/" + planID + "/apply"
	if err := c.do(ctx, http.MethodPost, path, request, &receipt); err != nil {
		return receipt, err
	}
	schedule := ProjectEnvironmentBackupSchedulePreview{DatabaseID: receipt.DatabaseID, DatabaseName: receipt.Database}
	if receipt.PlanID != planID || receipt.Status != "applied" || !validEnvironmentBackupUUID(receipt.ProjectID) ||
		!validEnvironmentBackupUUID(receipt.DatabaseID) || !ValidManagedPostgresDatabaseName(receipt.Database) || !schedule.MatchesDatabase(request.Database) ||
		receipt.AppliedAt.IsZero() || !receipt.NextRunAt.After(receipt.AppliedAt) || receipt.NextRunAt.UTC().Format("15:04") != receipt.DailyAtUTC {
		return ProjectBackupScheduleChangeReceipt{}, ErrValidation("backup schedule receipt did not match the requested plan")
	}
	if request.NotifyFirstRun && !receipt.NotifyFirstRun {
		return ProjectBackupScheduleChangeReceipt{}, ErrValidation("the applied schedule receipt did not confirm first-run email")
	}
	if destination := receipt.FirstRunWebhook; destination != nil &&
		(!ValidAppSlug(destination.App) || !validEnvironmentBackupUUID(destination.WebhookID)) {
		return ProjectBackupScheduleChangeReceipt{}, ErrValidation("the applied schedule receipt contained an invalid first-run webhook")
	}
	if request.FirstRunWebhook != nil && (receipt.FirstRunWebhook == nil || *receipt.FirstRunWebhook != *request.FirstRunWebhook) {
		return ProjectBackupScheduleChangeReceipt{}, ErrValidation("the applied schedule receipt did not match the first-run webhook")
	}
	if destination := receipt.FirstRunOverdueWebhook; destination != nil &&
		(!ValidAppSlug(destination.App) || !validEnvironmentBackupUUID(destination.WebhookID)) {
		return ProjectBackupScheduleChangeReceipt{}, ErrValidation("the applied schedule receipt contained an invalid overdue webhook")
	}
	if request.FirstRunOverdueWebhook != nil && (receipt.FirstRunOverdueWebhook == nil || *receipt.FirstRunOverdueWebhook != *request.FirstRunOverdueWebhook) {
		return ProjectBackupScheduleChangeReceipt{}, ErrValidation("the applied schedule receipt did not match the first-run overdue webhook")
	}
	return receipt, nil
}
