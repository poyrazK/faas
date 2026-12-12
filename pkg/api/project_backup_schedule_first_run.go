package api

import (
	"context"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"time"
)

type BackupScheduleHeadroomGate string

const (
	BackupScheduleHeadroomPassed      BackupScheduleHeadroomGate = "passed"
	BackupScheduleHeadroomPending     BackupScheduleHeadroomGate = "pending"
	BackupScheduleHeadroomFailed      BackupScheduleHeadroomGate = "failed"
	BackupScheduleHeadroomUnavailable BackupScheduleHeadroomGate = "unavailable"
)

type BackupScheduleFirstRunNotificationStatus string

const (
	BackupScheduleNotificationWaiting BackupScheduleFirstRunNotificationStatus = "waiting"
	BackupScheduleNotificationQueued  BackupScheduleFirstRunNotificationStatus = "queued"
	BackupScheduleNotificationSent    BackupScheduleFirstRunNotificationStatus = "sent"
	BackupScheduleNotificationFailed  BackupScheduleFirstRunNotificationStatus = "failed"
	BackupScheduleNotificationSkipped BackupScheduleFirstRunNotificationStatus = "skipped"
)

type BackupScheduleFirstRunNotification struct {
	Status BackupScheduleFirstRunNotificationStatus `json:"status"`
	SentAt *time.Time                               `json:"sent_at,omitempty"`
}

type ProjectBackupScheduleFirstRun struct {
	PlanID                       string                                     `json:"plan_id"`
	Project                      string                                     `json:"project"`
	ProjectID                    string                                     `json:"project_id"`
	Database                     string                                     `json:"database"`
	DatabaseID                   string                                     `json:"database_id"`
	Status                       string                                     `json:"status"`
	HeadroomGate                 BackupScheduleHeadroomGate                 `json:"headroom_gate,omitempty"`
	Notification                 *BackupScheduleFirstRunNotification        `json:"notification,omitempty"`
	WebhookDelivery              *BackupScheduleFirstRunWebhookDelivery     `json:"webhook_delivery,omitempty"`
	OverdueWebhookDelivery       *BackupScheduleFirstRunWebhookDelivery     `json:"overdue_webhook_delivery,omitempty"`
	PendingDiagnostics           *BackupSchedulePendingDiagnostics          `json:"pending_diagnostics,omitempty"`
	FollowUp                     *BackupScheduleFirstRunFollowUp            `json:"follow_up,omitempty"`
	Recovery                     *BackupScheduleRecoveryReceipt             `json:"recovery,omitempty"`
	RecoveryNextStep             *BackupScheduleRecoveryNextStep            `json:"recovery_next_step,omitempty"`
	Scope                        string                                     `json:"scope"`
	ReviewedEnvironmentIDs       []string                                   `json:"reviewed_environment_ids,omitempty"`
	ErrorCode                    string                                     `json:"error_code,omitempty"`
	ScheduleRevision             string                                     `json:"schedule_revision,omitempty"`
	ScheduledAt                  *time.Time                                 `json:"scheduled_at,omitempty"`
	RunID                        string                                     `json:"run_id,omitempty"`
	StartedAt                    *time.Time                                 `json:"started_at,omitempty"`
	DeliveredAt                  *time.Time                                 `json:"delivered_at,omitempty"`
	VerificationRunID            string                                     `json:"verification_run_id,omitempty"`
	CompletedAt                  *time.Time                                 `json:"completed_at,omitempty"`
	MinimumHeadroomSeconds       int64                                      `json:"minimum_headroom_seconds"`
	LimitingEnvironmentID        string                                     `json:"limiting_environment_id,omitempty"`
	MinimumActualHeadroomSeconds *float64                                   `json:"minimum_actual_headroom_seconds,omitempty"`
	Environments                 []ProjectBackupScheduleFirstRunEnvironment `json:"environments"`
}

type ProjectBackupScheduleFirstRunEnvironment struct {
	Environment              string                             `json:"environment"`
	EnvironmentID            string                             `json:"environment_id"`
	Workloads                []ProjectEnvironmentBackupWorkload `json:"workloads"`
	PolicyRevision           int64                              `json:"policy_revision"`
	FreshUntil               *time.Time                         `json:"fresh_until,omitempty"`
	ProjectedHeadroomSeconds *float64                           `json:"projected_headroom_seconds,omitempty"`
	ActualHeadroomSeconds    *float64                           `json:"actual_headroom_seconds,omitempty"`
}

// GateOutcome classifies the recorded first run for automation.
func (r ProjectBackupScheduleFirstRun) GateOutcome() BackupScheduleHeadroomGate {
	switch r.Status {
	case "met_headroom":
		return BackupScheduleHeadroomPassed
	case "scheduled", "delivering", "awaiting_verification", "verifying":
		return BackupScheduleHeadroomPending
	case "missed_headroom", "delivery_failed", "verification_failed":
		return BackupScheduleHeadroomFailed
	default:
		return BackupScheduleHeadroomUnavailable
	}
}

func (r ProjectBackupScheduleFirstRun) Done() bool {
	return r.GateOutcome() != BackupScheduleHeadroomPending
}

// CompareVerifiedHeadroom uses the deadlines recorded in the reviewed plan.
func (r *ProjectBackupScheduleFirstRun) CompareVerifiedHeadroom() {
	r.Status, r.LimitingEnvironmentID, r.MinimumActualHeadroomSeconds = "tracking_unavailable", "", nil
	for i := range r.Environments {
		r.Environments[i].ActualHeadroomSeconds = nil
	}
	if r.CompletedAt == nil || len(r.Environments) == 0 {
		return
	}
	for _, row := range r.Environments {
		if row.FreshUntil == nil {
			return
		}
	}
	for i := range r.Environments {
		row := &r.Environments[i]
		actual := row.FreshUntil.Sub(*r.CompletedAt).Seconds()
		row.ActualHeadroomSeconds = &actual
		if least := r.MinimumActualHeadroomSeconds; least == nil || actual < *least || actual == *least && row.EnvironmentID < r.LimitingEnvironmentID {
			r.MinimumActualHeadroomSeconds, r.LimitingEnvironmentID = &actual, row.EnvironmentID
		}
	}
	r.Status = "met_headroom"
	if least := *r.MinimumActualHeadroomSeconds; least <= 0 || least < float64(r.MinimumHeadroomSeconds) {
		r.Status = "missed_headroom"
	}
}

func (c *Client) GetProjectBackupScheduleFirstRun(ctx context.Context, project, planID, database string) (ProjectBackupScheduleFirstRun, error) {
	var result ProjectBackupScheduleFirstRun
	if !ValidProjectSlug(project) || !validEnvironmentBackupUUID(planID) {
		return result, ErrValidation("a project slug and reviewed plan UUID are required")
	}
	if !validEnvironmentBackupUUID(database) && !ValidManagedPostgresDatabaseName(database) {
		return result, ErrValidation("database must be a name or canonical UUID")
	}
	query := url.Values{"database": {database}}
	path := "/v1/projects/" + url.PathEscape(project) + "/backup-schedule-changes/" + planID + "/first-run?" + query.Encode()
	if err := c.do(ctx, http.MethodGet, path, nil, &result); err != nil {
		return result, err
	}
	if !result.validFor(project, planID, database) {
		return ProjectBackupScheduleFirstRun{}, ErrValidation("first-run status did not match the requested plan")
	}
	gate := result.GateOutcome()
	if result.HeadroomGate != "" && result.HeadroomGate != gate {
		return ProjectBackupScheduleFirstRun{}, ErrValidation("headroom gate verdict did not match the first-run status")
	}
	if notice := result.Notification; notice != nil && !notice.validFor(result) {
		return ProjectBackupScheduleFirstRun{}, ErrValidation("first-run email receipt did not match the backup status")
	}
	if delivery := result.WebhookDelivery; delivery != nil && !delivery.validFor(result, false) {
		return ProjectBackupScheduleFirstRun{}, ErrValidation("first-run webhook receipt did not match the backup status")
	}
	if delivery := result.OverdueWebhookDelivery; delivery != nil && !delivery.validFor(result, true) {
		return ProjectBackupScheduleFirstRun{}, ErrValidation("first-run overdue webhook receipt did not match the backup status")
	}
	if diagnostic := result.PendingDiagnostics; diagnostic != nil && !diagnostic.validFor(result, c.ProjectOrganization()) {
		return ProjectBackupScheduleFirstRun{}, ErrValidation("pending diagnostics did not match the first-run status")
	}
	if action := result.FollowUp; action != nil &&
		!reflect.DeepEqual(action, result.RecoveryFollowUp(c.ProjectOrganization(), action.Code == "plan_backup_refresh")) {
		return ProjectBackupScheduleFirstRun{}, ErrValidation("first-run follow-up did not match the requested backup result")
	}
	if !result.validRecoveryMetadata(c.ProjectOrganization(), result.Recovery, result.RecoveryNextStep) {
		return ProjectBackupScheduleFirstRun{}, ErrValidation("first-run recovery evidence did not match the requested backup plan")
	}
	// Derive the verdict for servers from before it was added.
	result.HeadroomGate = gate
	return result, nil
}

func (n BackupScheduleFirstRunNotification) validFor(run ProjectBackupScheduleFirstRun) bool {
	if run.Status == "not_applied" || (n.SentAt != nil) != (n.Status == BackupScheduleNotificationSent) {
		return false
	}
	switch n.Status {
	case BackupScheduleNotificationWaiting:
		return !run.Done()
	case BackupScheduleNotificationQueued, BackupScheduleNotificationSent, BackupScheduleNotificationFailed, BackupScheduleNotificationSkipped:
		return run.Done()
	default:
		return false
	}
}

func (r ProjectBackupScheduleFirstRun) validFor(project, planID, database string) bool {
	ref := ProjectEnvironmentBackupSchedulePreview{DatabaseID: r.DatabaseID, DatabaseName: r.Database}
	if r.Project != project || r.PlanID != planID || !validEnvironmentBackupUUID(r.ProjectID) ||
		!validEnvironmentBackupUUID(r.DatabaseID) || !ValidManagedPostgresDatabaseName(r.Database) || !ref.MatchesDatabase(database) ||
		r.MinimumHeadroomSeconds < 0 || r.MinimumHeadroomSeconds > maxBackupScheduleHeadroomSeconds || len(r.Environments) == 0 ||
		r.Scope != BackupScheduleImpactProjectScope && r.Scope != BackupScheduleImpactSelectedScope {
		return false
	}
	for _, id := range []string{r.ScheduleRevision, r.RunID, r.VerificationRunID} {
		if id != "" && !validEnvironmentBackupUUID(id) {
			return false
		}
	}
	if len(r.ReviewedEnvironmentIDs) != 0 &&
		(r.Scope != BackupScheduleImpactSelectedScope || ValidateProjectBackupScheduleImpactEnvironmentIDs(r.ReviewedEnvironmentIDs) != nil) {
		return false
	}
	seen := make(map[string]bool, len(r.Environments))
	for _, row := range r.Environments {
		if seen[row.EnvironmentID] || !validEnvironmentBackupUUID(row.EnvironmentID) || !ValidProjectEnvironmentSlug(row.Environment) ||
			!validEnvironmentBackupWorkloads(row.Workloads) || len(row.Workloads) == 0 || row.PolicyRevision <= 0 ||
			len(r.ReviewedEnvironmentIDs) != 0 && !slices.Contains(r.ReviewedEnvironmentIDs, row.EnvironmentID) {
			return false
		}
		seen[row.EnvironmentID] = true
	}
	switch r.Status {
	case "not_applied":
		return r.ScheduleRevision == "" && r.ScheduledAt == nil
	case "tracking_unavailable":
		return r.ScheduledAt != nil && r.MinimumActualHeadroomSeconds == nil
	case "met_headroom", "missed_headroom":
		return r.validVerifiedHeadroom()
	case "scheduled", "delivering", "awaiting_verification", "verifying", "superseded",
		"delivery_failed", "verification_failed", "verification_unavailable":
		return r.ScheduleRevision != "" && r.ScheduledAt != nil && r.MinimumActualHeadroomSeconds == nil
	default:
		return false
	}
}

func (r ProjectBackupScheduleFirstRun) validVerifiedHeadroom() bool {
	if r.ScheduleRevision == "" || r.ScheduledAt == nil || r.RunID == "" || r.VerificationRunID == "" ||
		r.StartedAt == nil || r.DeliveredAt == nil || r.CompletedAt == nil || r.MinimumActualHeadroomSeconds == nil ||
		r.StartedAt.Before(*r.ScheduledAt) || r.DeliveredAt.Before(*r.StartedAt) || r.CompletedAt.Before(*r.DeliveredAt) {
		return false
	}
	expected := r
	expected.Environments = slices.Clone(r.Environments)
	expected.CompareVerifiedHeadroom()
	if expected.MinimumActualHeadroomSeconds == nil || expected.Status != r.Status ||
		*expected.MinimumActualHeadroomSeconds != *r.MinimumActualHeadroomSeconds || expected.LimitingEnvironmentID != r.LimitingEnvironmentID {
		return false
	}
	for i, row := range r.Environments {
		if row.ActualHeadroomSeconds == nil || *row.ActualHeadroomSeconds != *expected.Environments[i].ActualHeadroomSeconds {
			return false
		}
	}
	return true
}
