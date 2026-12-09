package state

import (
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type reviewedBackupPendingEvidence struct {
	observedAt          time.Time
	appliedAt           *time.Time
	scheduleRetryAt     *time.Time
	exportState         string
	exportCreatedAt     *time.Time
	admissionPending    bool
	verificationActive  bool
	verificationState   string
	verificationCreated *time.Time
	verificationChecked *time.Time
	cleanupStarted      *time.Time
	verificationRetryAt *time.Time
}

func reviewedBackupPendingDiagnostics(run api.ProjectBackupScheduleFirstRun, evidence reviewedBackupPendingEvidence) *api.BackupSchedulePendingDiagnostics {
	if run.Done() {
		return nil
	}
	d := &api.BackupSchedulePendingDiagnostics{ObservedAt: evidence.observedAt.UTC(), ReasonCode: api.BackupSchedulePendingEvidenceUnavailable}
	progress := func(at *time.Time, code string) {
		if at != nil && !at.IsZero() && !at.After(d.ObservedAt) &&
			(d.LastProgressAt == nil || !at.Before(*d.LastProgressAt)) {
			stamp := at.UTC()
			d.LastProgressAt, d.LastProgressCode = &stamp, code
		}
	}
	progress(evidence.appliedAt, "plan_applied")
	progress(run.StartedAt, "delivery_started")
	progress(run.DeliveredAt, "archive_delivered")

	var phaseSince *time.Time
	switch run.Status {
	case "scheduled":
		phaseSince = evidence.appliedAt
		if run.ScheduledAt != nil && run.ScheduledAt.After(d.ObservedAt) {
			d.ReasonCode = api.BackupSchedulePendingScheduledStart
		} else if evidence.scheduleRetryAt != nil {
			d.ReasonCode, d.NextRetryAt = api.BackupSchedulePendingScheduleRetry, evidence.scheduleRetryAt
		}
	case "delivering":
		phaseSince = run.StartedAt
		progress(evidence.exportCreatedAt, "export_created")
		switch {
		case evidence.scheduleRetryAt != nil:
			d.ReasonCode, d.NextRetryAt = api.BackupSchedulePendingScheduleRetry, evidence.scheduleRetryAt
		case evidence.exportState == "queued":
			d.ReasonCode = api.BackupSchedulePendingExportQueued
		case evidence.exportState == "running":
			d.ReasonCode = api.BackupSchedulePendingExportRunning
		case evidence.exportState == "ready":
			d.ReasonCode = api.BackupSchedulePendingArchiveReady
		}
	case "awaiting_verification":
		phaseSince = run.DeliveredAt
		if evidence.admissionPending {
			d.ReasonCode = api.BackupSchedulePendingVerificationAdmission
			if evidence.verificationActive {
				d.ReasonCode = api.BackupSchedulePendingVerificationOccupied
			}
		}
	case "verifying":
		phaseSince = evidence.verificationCreated
		progress(evidence.verificationCreated, "verification_admitted")
		progress(evidence.verificationChecked, "sql_checked")
		progress(evidence.cleanupStarted, "cleanup_started")
		switch {
		case evidence.verificationRetryAt != nil:
			d.ReasonCode, d.NextRetryAt = api.BackupSchedulePendingVerificationRetry, evidence.verificationRetryAt
		case evidence.verificationState == "queued":
			d.ReasonCode = api.BackupSchedulePendingVerificationQueued
		case evidence.verificationState == "restoring":
			d.ReasonCode = api.BackupSchedulePendingVerificationRestoring
		case evidence.verificationState == "checking":
			d.ReasonCode = api.BackupSchedulePendingVerificationChecking
		case evidence.verificationState == "cleaning_up":
			d.ReasonCode = api.BackupSchedulePendingVerificationCleaningUp
		}
	}
	if phaseSince != nil && !phaseSince.IsZero() && !phaseSince.After(d.ObservedAt) {
		stamp := phaseSince.UTC()
		age := int64(d.ObservedAt.Sub(stamp) / time.Second)
		d.PhaseSince, d.PhaseAgeSeconds = &stamp, &age
	}
	if d.NextRetryAt != nil {
		stamp := d.NextRetryAt.UTC()
		d.NextRetryAt = &stamp
	}
	return d
}
