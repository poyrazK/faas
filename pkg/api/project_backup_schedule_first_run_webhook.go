package api

import (
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	PostgresBackupFirstRunWebhookEvent        = "postgres.backup.first_run.finished"
	PostgresBackupFirstRunOverdueWebhookEvent = "postgres.backup.first_run.overdue"
)

type BackupScheduleFirstRunWebhookRef struct {
	App       string `json:"app"`
	WebhookID string `json:"webhook_id"`
}

func ParseBackupScheduleFirstRunWebhook(ref string) (BackupScheduleFirstRunWebhookRef, error) {
	app, webhookID, _ := strings.Cut(ref, "/")
	destination := BackupScheduleFirstRunWebhookRef{App: app, WebhookID: webhookID}
	return destination.Canonical()
}

func (r BackupScheduleFirstRunWebhookRef) Canonical() (BackupScheduleFirstRunWebhookRef, error) {
	id, err := uuid.Parse(r.WebhookID)
	if !ValidAppSlug(r.App) || len(r.WebhookID) != 32 && len(r.WebhookID) != 36 || err != nil || id == uuid.Nil {
		return BackupScheduleFirstRunWebhookRef{}, ErrValidation("first-run webhook must be APP/WEBHOOK_ID with an app slug and webhook UUID")
	}
	r.WebhookID = id.String()
	return r, nil
}

type BackupScheduleFirstRunWebhookDeliveryStatus string

const (
	BackupScheduleWebhookWaiting     BackupScheduleFirstRunWebhookDeliveryStatus = "waiting"
	BackupScheduleWebhookQueued      BackupScheduleFirstRunWebhookDeliveryStatus = "queued"
	BackupScheduleWebhookPending     BackupScheduleFirstRunWebhookDeliveryStatus = "pending"
	BackupScheduleWebhookInFlight    BackupScheduleFirstRunWebhookDeliveryStatus = "in_flight"
	BackupScheduleWebhookSucceeded   BackupScheduleFirstRunWebhookDeliveryStatus = "succeeded"
	BackupScheduleWebhookFailed      BackupScheduleFirstRunWebhookDeliveryStatus = "failed"
	BackupScheduleWebhookDead        BackupScheduleFirstRunWebhookDeliveryStatus = "dead"
	BackupScheduleWebhookSkipped     BackupScheduleFirstRunWebhookDeliveryStatus = "skipped"
	BackupScheduleWebhookUnavailable BackupScheduleFirstRunWebhookDeliveryStatus = "unavailable"
)

type BackupScheduleFirstRunWebhookDelivery struct {
	AppID       string                                      `json:"app_id"`
	WebhookID   string                                      `json:"webhook_id"`
	DeliveryID  string                                      `json:"delivery_id,omitempty"`
	Status      BackupScheduleFirstRunWebhookDeliveryStatus `json:"status"`
	Attempt     int                                         `json:"attempt"`
	DeliveredAt *time.Time                                  `json:"delivered_at,omitempty"`
}

func (d BackupScheduleFirstRunWebhookDelivery) validFor(run ProjectBackupScheduleFirstRun, overdue bool) bool {
	return run.Status != "not_applied" && d.validForOutcome(run.Done(), overdue)
}

func (d BackupScheduleFirstRunWebhookDelivery) validForOutcome(done, overdue bool) bool {
	if !validEnvironmentBackupUUID(d.AppID) || !validEnvironmentBackupUUID(d.WebhookID) ||
		d.Attempt < 0 || (d.DeliveredAt != nil) != (d.Status == BackupScheduleWebhookSucceeded) {
		return false
	}
	switch d.Status {
	case BackupScheduleWebhookWaiting:
		return !done && d.DeliveryID == "" && d.Attempt == 0
	case BackupScheduleWebhookQueued:
		return overdue != done && d.DeliveryID == "" && d.Attempt == 0
	case BackupScheduleWebhookSkipped:
		return (overdue || done) && d.DeliveryID == "" && d.Attempt == 0
	case BackupScheduleWebhookPending, BackupScheduleWebhookInFlight, BackupScheduleWebhookSucceeded,
		BackupScheduleWebhookFailed, BackupScheduleWebhookDead, BackupScheduleWebhookUnavailable:
		return (overdue || done) && validEnvironmentBackupUUID(d.DeliveryID)
	default:
		return false
	}
}

type PostgresBackupFirstRunWebhookPayload struct {
	EventID      string                     `json:"event_id"`
	PlanID       string                     `json:"plan_id"`
	ProjectID    string                     `json:"project_id"`
	DatabaseID   string                     `json:"database_id"`
	HeadroomGate BackupScheduleHeadroomGate `json:"headroom_gate"`
	Status       string                     `json:"status"`
	ErrorCode    string                     `json:"error_code,omitempty"`
	CompletedAt  *time.Time                 `json:"completed_at,omitempty"`
	CheckPath    string                     `json:"check_path"`
}

type PostgresBackupFirstRunOverdueWebhookPayload struct {
	EventID               string                     `json:"event_id"`
	PlanID                string                     `json:"plan_id"`
	ProjectID             string                     `json:"project_id"`
	DatabaseID            string                     `json:"database_id"`
	HeadroomGate          BackupScheduleHeadroomGate `json:"headroom_gate"`
	Status                string                     `json:"status"`
	IssueCode             string                     `json:"issue_code"`
	DeadlineAt            time.Time                  `json:"deadline_at"`
	ObservedAt            time.Time                  `json:"observed_at"`
	LimitingEnvironmentID string                     `json:"limiting_environment_id"`
	CheckPath             string                     `json:"check_path"`
}
