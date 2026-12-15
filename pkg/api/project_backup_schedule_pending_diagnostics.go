package api

import (
	"net/url"
	"slices"
	"time"
)

type BackupSchedulePendingReason string

const (
	BackupSchedulePendingEvidenceUnavailable    BackupSchedulePendingReason = "evidence_unavailable"
	BackupSchedulePendingScheduledStart         BackupSchedulePendingReason = "scheduled_start_pending"
	BackupSchedulePendingScheduleRetry          BackupSchedulePendingReason = "schedule_retry_backoff"
	BackupSchedulePendingExportQueued           BackupSchedulePendingReason = "export_queued"
	BackupSchedulePendingExportRunning          BackupSchedulePendingReason = "export_running"
	BackupSchedulePendingArchiveReady           BackupSchedulePendingReason = "archive_ready_for_delivery"
	BackupSchedulePendingVerificationAdmission  BackupSchedulePendingReason = "verification_admission_pending"
	BackupSchedulePendingVerificationOccupied   BackupSchedulePendingReason = "verification_slot_occupied"
	BackupSchedulePendingVerificationRetry      BackupSchedulePendingReason = "verification_retry_backoff"
	BackupSchedulePendingVerificationQueued     BackupSchedulePendingReason = "verification_queued"
	BackupSchedulePendingVerificationRestoring  BackupSchedulePendingReason = "verification_restoring"
	BackupSchedulePendingVerificationChecking   BackupSchedulePendingReason = "verification_checking"
	BackupSchedulePendingVerificationCleaningUp BackupSchedulePendingReason = "verification_cleaning_up"
)

type BackupSchedulePendingDiagnostics struct {
	ReasonCode       BackupSchedulePendingReason    `json:"reason_code"`
	ObservedAt       time.Time                      `json:"observed_at"`
	PhaseSince       *time.Time                     `json:"phase_since,omitempty"`
	PhaseAgeSeconds  *int64                         `json:"phase_age_seconds,omitempty"`
	LastProgressAt   *time.Time                     `json:"last_progress_at,omitempty"`
	LastProgressCode string                         `json:"last_progress_code,omitempty"`
	NextRetryAt      *time.Time                     `json:"next_retry_at,omitempty"`
	FollowUp         *BackupSchedulePendingFollowUp `json:"follow_up,omitempty"`
}

type BackupSchedulePendingFollowUp struct {
	Code        string   `json:"code"`
	APIPath     string   `json:"api_path"`
	CommandArgs []string `json:"command_args"`
}

func (r BackupSchedulePendingReason) Message() string {
	switch r {
	case BackupSchedulePendingScheduledStart:
		return "The reviewed start time is in the future."
	case BackupSchedulePendingScheduleRetry:
		return "The scheduled delivery is waiting for its recorded retry."
	case BackupSchedulePendingExportQueued:
		return "The export for this delivery is queued."
	case BackupSchedulePendingExportRunning:
		return "The export for this delivery is running."
	case BackupSchedulePendingArchiveReady:
		return "The export is ready and the scheduled delivery is pending."
	case BackupSchedulePendingVerificationAdmission:
		return "The delivered archive is waiting for automatic verification."
	case BackupSchedulePendingVerificationOccupied:
		return "An active verification is occupying this database's verification slot."
	case BackupSchedulePendingVerificationRetry:
		return "The pinned verification is waiting for its recorded retry."
	case BackupSchedulePendingVerificationQueued:
		return "The pinned verification is queued."
	case BackupSchedulePendingVerificationRestoring:
		return "The pinned verification is restoring the archive."
	case BackupSchedulePendingVerificationChecking:
		return "The pinned verification is running SQL checks."
	case BackupSchedulePendingVerificationCleaningUp:
		return "The pinned verification is cleaning up its temporary resources."
	default:
		return "Detailed evidence for the delay is unavailable."
	}
}

func (r ProjectBackupScheduleFirstRun) PendingDiagnosticFollowUp(org string) *BackupSchedulePendingFollowUp {
	if r.PendingDiagnostics == nil || r.Done() || !ValidProjectSlug(r.Project) ||
		!validEnvironmentBackupUUID(r.DatabaseID) || !validEnvironmentBackupUUID(r.PlanID) ||
		org != "" && ValidateOrgSlug(org) != "" {
		return nil
	}
	args := append(backupRefreshCommand(org), "postgres")
	if r.Status == "verifying" && validEnvironmentBackupUUID(r.VerificationRunID) {
		return &BackupSchedulePendingFollowUp{
			Code: "inspect_backup_verification", APIPath: postgresBackupVerificationsPath(org, r.DatabaseID) + "/" + url.PathEscape(r.VerificationRunID),
			CommandArgs: append(args, "backup", "status", r.DatabaseID, "--run-id", r.VerificationRunID, "--json"),
		}
	}
	if r.PendingDiagnostics.ReasonCode == BackupSchedulePendingScheduleRetry {
		return &BackupSchedulePendingFollowUp{
			Code: "inspect_backup_schedule", APIPath: managedPostgresBackupSchedulePath(org, r.DatabaseID),
			CommandArgs: append(args, "backup-schedule", r.DatabaseID, "--json"),
		}
	}
	check := (ProjectBackupScheduleHistoryItem{PlanID: r.PlanID, DatabaseID: r.DatabaseID}).FirstRunCheck(r.Project, org)
	return &BackupSchedulePendingFollowUp{Code: "recheck_first_run", APIPath: check.APIPath, CommandArgs: check.CommandArgs}
}

func (d BackupSchedulePendingDiagnostics) validFor(run ProjectBackupScheduleFirstRun, org string) bool {
	if run.Done() || d.ObservedAt.IsZero() || !d.validReasonFor(run) ||
		(d.PhaseSince == nil) != (d.PhaseAgeSeconds == nil) ||
		(d.LastProgressAt == nil) != (d.LastProgressCode == "") {
		return false
	}
	if d.PhaseSince != nil && (d.PhaseSince.IsZero() || d.PhaseSince.After(d.ObservedAt) ||
		*d.PhaseAgeSeconds != int64(d.ObservedAt.Sub(*d.PhaseSince)/time.Second)) {
		return false
	}
	if d.LastProgressAt != nil && (d.LastProgressAt.IsZero() || d.LastProgressAt.After(d.ObservedAt) ||
		!slices.Contains([]string{"plan_applied", "delivery_started", "export_created", "archive_delivered",
			"verification_admitted", "sql_checked", "cleanup_started"}, d.LastProgressCode)) {
		return false
	}
	retrying := d.ReasonCode == BackupSchedulePendingScheduleRetry || d.ReasonCode == BackupSchedulePendingVerificationRetry
	if retrying != (d.NextRetryAt != nil) || retrying && !d.NextRetryAt.After(d.ObservedAt) {
		return false
	}
	want := run.PendingDiagnosticFollowUp(org)
	return want != nil && d.FollowUp != nil && d.FollowUp.Code == want.Code && d.FollowUp.APIPath == want.APIPath &&
		slices.Equal(d.FollowUp.CommandArgs, want.CommandArgs)
}

func (d BackupSchedulePendingDiagnostics) validReasonFor(run ProjectBackupScheduleFirstRun) bool {
	switch d.ReasonCode {
	case BackupSchedulePendingEvidenceUnavailable:
		return true
	case BackupSchedulePendingScheduledStart:
		return run.Status == "scheduled" && run.ScheduledAt != nil && run.ScheduledAt.After(d.ObservedAt)
	case BackupSchedulePendingScheduleRetry:
		return run.Status == "scheduled" || run.Status == "delivering"
	case BackupSchedulePendingExportQueued, BackupSchedulePendingExportRunning, BackupSchedulePendingArchiveReady:
		return run.Status == "delivering"
	case BackupSchedulePendingVerificationAdmission, BackupSchedulePendingVerificationOccupied:
		return run.Status == "awaiting_verification"
	case BackupSchedulePendingVerificationQueued, BackupSchedulePendingVerificationRestoring, BackupSchedulePendingVerificationChecking,
		BackupSchedulePendingVerificationCleaningUp, BackupSchedulePendingVerificationRetry:
		return run.Status == "verifying" && validEnvironmentBackupUUID(run.VerificationRunID)
	default:
		return false
	}
}
