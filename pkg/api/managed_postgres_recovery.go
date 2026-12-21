package api

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

const ManagedPostgresRecoveryDefaultMaxAge = 7 * 24 * time.Hour

// ManagedPostgresRecoveryReport reports recorded restore evidence across the
// caller's managed PostgreSQL inventory.
type ManagedPostgresRecoveryReport struct {
	EvaluatedAt         time.Time                     `json:"evaluated_at"`
	MaxAgeSeconds       float64                       `json:"max_age_seconds"`
	NeedsAttentionCount int                           `json:"needs_attention_count"`
	Items               []ManagedPostgresRecoveryItem `json:"items"`
}

type ManagedPostgresRecoveryItem struct {
	DatabaseID          string                              `json:"database_id"`
	Name                string                              `json:"name"`
	DatabaseState       string                              `json:"database_state"`
	NeedsAttention      bool                                `json:"needs_attention"`
	Status              string                              `json:"status"`
	Code                string                              `json:"code"`
	NextAction          string                              `json:"next_action"`
	Evidence            *ManagedPostgresRestoreDrillCheck   `json:"evidence,omitempty"`
	ScheduledEvidence   *ManagedPostgresRestoreDrillCheck   `json:"scheduled_evidence,omitempty"`
	ScheduledGraceUntil *time.Time                          `json:"scheduled_grace_until,omitempty"`
	PortableBackup      *ManagedPostgresRecoveryBackup      `json:"portable_backup,omitempty"`
	Schedule            *ManagedPostgresRecoverySchedule    `json:"schedule,omitempty"`
	AlertPolicy         *ManagedPostgresRecoveryAlertPolicy `json:"alert_policy,omitempty"`
	Alerts              []ManagedPostgresRecoveryAlert      `json:"alerts,omitempty"`
}

// EffectiveEvidence returns the receipt used to assess recovery readiness.
func (d ManagedPostgresRecoveryItem) EffectiveEvidence() *ManagedPostgresRestoreDrillCheck {
	if d.ScheduledEvidence != nil {
		return d.ScheduledEvidence
	}
	return d.Evidence
}

func (p ManagedPostgresRecoveryAlertPolicy) RequiresScheduledChecks() bool {
	return p.RequireScheduledChecks != nil && *p.RequireScheduledChecks
}

// ManagedPostgresRecoveryBackup describes recorded portable backup evidence
// when the database has a schedule or verification history.
type ManagedPostgresRecoveryBackup struct {
	State               string                             `json:"state"`
	LastDeliveredAt     *time.Time                         `json:"last_delivered_at,omitempty"`
	LatestArchiveID     string                             `json:"latest_archive_id,omitempty"`
	VerifyAfterDelivery bool                               `json:"verify_after_delivery,omitempty"`
	VerificationPending bool                               `json:"verification_pending,omitempty"`
	VerificationBlocker string                             `json:"verification_blocker,omitempty"`
	VerifiedLatest      bool                               `json:"verified_latest"`
	LatestRun           *ManagedPostgresBackupVerification `json:"latest_run,omitempty"`
	FailedRun           *ManagedPostgresBackupVerification `json:"failed_run,omitempty"`
	LastPassed          *ManagedPostgresBackupVerification `json:"last_passed,omitempty"`
	Action              *ManagedPostgresRecoveryAction     `json:"action,omitempty"`
}

// ReadOnlyAction builds arguments for reading this delivery or a specific run.
func (b *ManagedPostgresRecoveryBackup) ReadOnlyAction(database, organization string) *ManagedPostgresRecoveryAction {
	if b == nil || b.State == "verified" {
		return nil
	}
	var runID string
	switch b.State {
	case "verification_running", "verification_failed", "cleanup_pending":
		run := b.LatestRun
		if b.State == "verification_failed" && b.FailedRun != nil {
			run = b.FailedRun
		}
		if run != nil {
			runID = run.RunID
		}
	}
	return portableBackupReadAction(database, organization, runID)
}

func portableBackupReadAction(database, organization, runID string) *ManagedPostgresRecoveryAction {
	a := &ManagedPostgresRecoveryAction{Code: "inspect_portable_backup", DatabaseID: database}
	args := []string{"gregale"}
	if organization != "" {
		args = append(args, "--org", organization)
	}
	args = append(args, "postgres", "backup", "status", database)
	if runID != "" {
		a.Code, a.RunID = "inspect_backup_verification_run", runID
		args = append(args, "--run-id", runID)
	}
	a.CommandArgs = append(args, "--json")
	return a
}

func (b *ManagedPostgresRecoveryBackup) validFor(database, organization string) bool {
	if b == nil {
		return true
	}
	for _, receipt := range []*ManagedPostgresBackupVerification{b.LatestRun, b.FailedRun, b.LastPassed} {
		if receipt != nil && (!strings.EqualFold(receipt.DatabaseID, database) || receipt.RunID == "" || receipt.ArchiveID == "") {
			return false
		}
	}
	if b.VerificationPending && (!b.VerifyAfterDelivery || b.LastDeliveredAt == nil || b.LatestArchiveID == "" || b.VerifiedLatest) ||
		b.VerificationBlocker != "" && !b.VerificationPending {
		return false
	}
	if fail := b.FailedRun; fail != nil && (b.State != "verification_failed" || b.VerifiedLatest ||
		fail.State != "failed" || fail.ArchiveID != b.LatestArchiveID ||
		b.LastDeliveredAt == nil || !b.LastDeliveredAt.Equal(fail.DeliveredAt)) {
		return false
	}
	if b.LastPassed != nil && (b.LastPassed.State != "passed" || b.LastPassed.CheckedAt == nil) {
		return false
	}
	if b.VerifiedLatest && (b.LastPassed == nil || b.LastPassed.ArchiveID != b.LatestArchiveID ||
		b.LastDeliveredAt == nil || !b.LastDeliveredAt.Equal(b.LastPassed.DeliveredAt)) {
		return false
	}
	switch b.State {
	case "no_delivery":
		if b.LastDeliveredAt != nil {
			return false
		}
	case "delivered_unverified", "delivery_unverifiable":
		if b.LastDeliveredAt == nil || b.VerifiedLatest {
			return false
		}
	case "verified":
		if !b.VerifiedLatest {
			return false
		}
	case "verification_running", "verification_failed", "cleanup_pending":
		if b.LatestRun == nil {
			return false
		}
	default:
		return false
	}
	org, ok := backupReadActionOrganization(b.Action, organization)
	return ok && sameBackupReadAction(b.ReadOnlyAction(database, org), b.Action)
}

func backupReadActionOrganization(action *ManagedPostgresRecoveryAction, organization string) (string, bool) {
	if organization == "" && action != nil && len(action.CommandArgs) > 2 && action.CommandArgs[1] == "--org" {
		organization = action.CommandArgs[2]
		return organization, ValidAppSlug(organization)
	}
	return organization, true
}

func sameBackupReadAction(expected, received *ManagedPostgresRecoveryAction) bool {
	if expected == nil || received == nil {
		return expected == nil && received == nil
	}
	return expected.Code == received.Code && strings.EqualFold(expected.DatabaseID, received.DatabaseID) &&
		expected.RunID == received.RunID && slices.Equal(expected.CommandArgs, received.CommandArgs)
}

type ManagedPostgresRecoverySchedule struct {
	Status     string     `json:"status"`
	NextDueAt  time.Time  `json:"next_due_at"`
	RetryAt    *time.Time `json:"retry_at,omitempty"`
	Code       string     `json:"code,omitempty"`
	NextAction string     `json:"next_action,omitempty"`
	LastRunID  string     `json:"last_run_id,omitempty"`
}

type ManagedPostgresRecoveryBrief struct {
	EvaluatedAt   time.Time                      `json:"evaluated_at"`
	MaxAgeSeconds float64                        `json:"max_age_seconds"`
	Database      ManagedPostgresRecoveryItem    `json:"database"`
	Action        *ManagedPostgresRecoveryAction `json:"action,omitempty"`
}

// ManagedPostgresRecoveryAction describes a CLI follow-up.
type ManagedPostgresRecoveryAction struct {
	Code        string   `json:"code"`
	DatabaseID  string   `json:"database_id"`
	RunID       string   `json:"run_id,omitempty"`
	CommandArgs []string `json:"command_args"`
}

func (d ManagedPostgresRecoveryItem) validScheduledEvidence(organization string, at time.Time, maxAge float64) bool {
	proof := d.ScheduledEvidence
	if d.AlertPolicy == nil || !d.AlertPolicy.RequiresScheduledChecks() {
		return proof == nil && d.ScheduledGraceUntil == nil
	}
	if proof == nil || !proof.RequireScheduledChecks || !strings.EqualFold(proof.SourceDatabaseID, d.DatabaseID) ||
		!proof.EvaluatedAt.Equal(at) || proof.MaxAgeSeconds != min(maxAge, float64(d.AlertPolicy.MaxAgeSeconds)) ||
		proof.Passed != (proof.Status == "passed") || (d.Status == "passed" && !proof.Passed) {
		return false
	}
	if proof.ScheduleRevision != "" {
		revision, err := uuid.Parse(proof.ScheduleRevision)
		if err != nil || revision == uuid.Nil || revision.String() != proof.ScheduleRevision {
			return false
		}
	}
	for _, run := range []*ManagedPostgresRestoreDrillRun{proof.LatestAttempt, proof.LastSuccess} {
		if run != nil && (!strings.EqualFold(run.SourceDatabaseID, d.DatabaseID) || proof.ScheduleRevision == "" ||
			run.ScheduleRevision != proof.ScheduleRevision || !run.RestoreDrillRowChecksConsistent()) {
			return false
		}
	}
	if d.ScheduledGraceUntil != nil && (proof.Status != "missing" || proof.ScheduleRevision == "" || !at.Before(*d.ScheduledGraceUntil)) {
		return false
	}
	if len(proof.RunNowCommandArgs) != 0 {
		org, ok := backupReadActionOrganization(&ManagedPostgresRecoveryAction{CommandArgs: proof.RunNowCommandArgs}, organization)
		return ok && d.NextAction == "inspect_restore_drill_schedule" && slices.Equal(proof.RunNowCommandArgs, proof.ScheduledRunNowArgs(org))
	}
	return true
}

func (c *Client) GetManagedPostgresRecoveryReport(ctx context.Context, organization string, maxAge time.Duration) (ManagedPostgresRecoveryReport, error) {
	var report ManagedPostgresRecoveryReport
	path := "/v1/postgres/recovery"
	if organization != "" {
		path = "/v1/orgs/" + url.PathEscape(organization) + "/postgres/recovery"
	}
	if maxAge != 0 {
		path += "?" + url.Values{"max_age": {maxAge.String()}}.Encode()
	}
	if err := c.do(ctx, http.MethodGet, path, nil, &report); err != nil {
		return report, err
	}
	expectedAge := maxAge
	if expectedAge == 0 {
		expectedAge = ManagedPostgresRecoveryDefaultMaxAge
	}
	if report.EvaluatedAt.IsZero() || report.Items == nil || report.MaxAgeSeconds != expectedAge.Seconds() ||
		report.NeedsAttentionCount < 0 || report.NeedsAttentionCount > len(report.Items) {
		return ManagedPostgresRecoveryReport{}, ErrValidation("invalid PostgreSQL recovery report")
	}
	for _, item := range report.Items {
		if !item.validScheduledEvidence(organization, report.EvaluatedAt, report.MaxAgeSeconds) {
			return ManagedPostgresRecoveryReport{}, ErrValidation("scheduled evidence did not match the recovery report")
		}
		if !item.PortableBackup.validFor(item.DatabaseID, organization) || !validRecoveryAlertActions(item.Alerts, item.DatabaseID, organization) {
			return ManagedPostgresRecoveryReport{}, ErrValidation("portable backup evidence did not match the recovery report")
		}
	}
	return report, nil
}

func (c *Client) GetManagedPostgresRecoveryStatus(ctx context.Context, organization, databaseID string, maxAge time.Duration) (ManagedPostgresRecoveryBrief, error) {
	var status ManagedPostgresRecoveryBrief
	path := managedPostgresRestoreDrillPath(organization, databaseID) + "/recovery-status"
	if maxAge == 0 {
		maxAge = ManagedPostgresRecoveryDefaultMaxAge
	}
	path += "?" + url.Values{"max_age": {maxAge.String()}}.Encode()
	if err := c.do(ctx, http.MethodGet, path, nil, &status); err != nil {
		return status, err
	}
	db := status.Database
	if status.EvaluatedAt.IsZero() || status.MaxAgeSeconds != maxAge.Seconds() ||
		!strings.EqualFold(db.DatabaseID, databaseID) || db.Evidence == nil ||
		!strings.EqualFold(db.Evidence.SourceDatabaseID, databaseID) || !db.Evidence.EvaluatedAt.Equal(status.EvaluatedAt) ||
		db.Evidence.MaxAgeSeconds != status.MaxAgeSeconds || db.Code == "" || db.NextAction == "" {
		return ManagedPostgresRecoveryBrief{}, ErrValidation("PostgreSQL recovery status response did not match the requested database or inputs")
	}
	for _, run := range []*ManagedPostgresRestoreDrillRun{db.Evidence.LatestAttempt, db.Evidence.LastSuccess} {
		if run != nil && !strings.EqualFold(run.SourceDatabaseID, databaseID) {
			return ManagedPostgresRecoveryBrief{}, ErrValidation("restore drill belongs to another database")
		}
	}
	if !db.validScheduledEvidence(organization, status.EvaluatedAt, status.MaxAgeSeconds) {
		return ManagedPostgresRecoveryBrief{}, ErrValidation("scheduled evidence did not match the requested database")
	}
	if action := status.Action; action != nil {
		if action.Code != db.NextAction || action.Code == "none" ||
			!strings.EqualFold(action.DatabaseID, databaseID) || len(action.CommandArgs) < 2 || action.CommandArgs[0] != "gregale" ||
			action.RunID != "" && (db.Evidence.LatestAttempt == nil || action.RunID != db.Evidence.LatestAttempt.RunID) {
			return ManagedPostgresRecoveryBrief{}, ErrValidation("recovery action did not match the recovery verdict")
		}
	} else if db.NextAction != "none" {
		return ManagedPostgresRecoveryBrief{}, ErrValidation("recovery status is missing its next action")
	}
	if !db.PortableBackup.validFor(db.DatabaseID, organization) || !validRecoveryAlertActions(db.Alerts, db.DatabaseID, organization) {
		return ManagedPostgresRecoveryBrief{}, ErrValidation("portable backup evidence did not match the requested database")
	}
	return status, nil
}
