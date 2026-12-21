package managedpostgres

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type recoveryReportEvidence struct {
	restoreDrillSummaryEvidence
	source           Database
	schedule         *restoreDrillSchedule
	alerts           api.ManagedPostgresRecoveryAlerts
	backup           *api.ManagedPostgresRecoveryBackup
	scheduled        restoreDrillSummaryEvidence
	scheduleRevision string
	scheduledErr     error
	policyEnabledAt  time.Time
}

type portableBackupEvidenceKey struct{}

// WithPortableBackupEvidence includes recorded portable backup receipts in the
// recovery read. The request boundary checks the native preview before opting in.
func WithPortableBackupEvidence(ctx context.Context) context.Context {
	return context.WithValue(ctx, portableBackupEvidenceKey{}, true)
}

type recoveryReportStore interface {
	readRecoveryReportEvidence(context.Context, string, string) ([]recoveryReportEvidence, error)
}

func (s *Service) ReadRecoveryReport(ctx context.Context, accountID string, maxAge time.Duration) (api.ManagedPostgresRecoveryReport, error) {
	var report api.ManagedPostgresRecoveryReport
	snapshot, err := s.readRecoveryEvidence(ctx, accountID, "", maxAge)
	if err != nil {
		return report, err
	}
	report.EvaluatedAt, report.MaxAgeSeconds = s.now().UTC(), maxAge.Seconds()
	report.Items = make([]api.ManagedPostgresRecoveryItem, 0, len(snapshot))
	for _, recorded := range snapshot {
		item := assessRecoveryItem(recorded, report.EvaluatedAt, maxAge)
		if item.NeedsAttention {
			report.NeedsAttentionCount++
		}
		report.Items = append(report.Items, item)
	}
	slices.SortFunc(report.Items, func(left, right api.ManagedPostgresRecoveryItem) int {
		if left.NeedsAttention != right.NeedsAttention {
			if left.NeedsAttention {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(left.Name, right.Name), cmp.Compare(left.DatabaseID, right.DatabaseID))
	})
	return report, nil
}

// ReadRecoveryStatus assesses one database using the same evidence as the fleet report.
func (s *Service) ReadRecoveryStatus(ctx context.Context, accountID, databaseID string, maxAge time.Duration) (api.ManagedPostgresRecoveryBrief, error) {
	var status api.ManagedPostgresRecoveryBrief
	if databaseID == "" {
		return status, ErrInvalid
	}
	snapshot, err := s.readRecoveryEvidence(ctx, accountID, databaseID, maxAge)
	if err != nil {
		return status, err
	}
	if len(snapshot) == 0 {
		return status, ErrNotFound
	}
	status.EvaluatedAt, status.MaxAgeSeconds = s.now().UTC(), maxAge.Seconds()
	status.Database = assessRecoveryItem(snapshot[0], status.EvaluatedAt, maxAge)
	return status, nil
}

func (s *Service) readRecoveryEvidence(ctx context.Context, accountID, databaseID string, maxAge time.Duration) ([]recoveryReportEvidence, error) {
	if accountID == "" || maxAge <= 0 {
		return nil, ErrInvalid
	}
	store, ok := s.store.(recoveryReportStore)
	if !ok {
		return nil, ErrUnsupported
	}
	readCtx, cancel := context.WithTimeout(ctx, defaultStoreTimeout)
	defer cancel()
	return store.readRecoveryReportEvidence(readCtx, accountID, databaseID)
}

func assessRecoveryItem(recorded recoveryReportEvidence, at time.Time, maxAge time.Duration) api.ManagedPostgresRecoveryItem {
	source := recorded.source
	item := api.ManagedPostgresRecoveryItem{DatabaseID: source.ID, Name: source.Name, DatabaseState: string(source.State)}
	general := assessRestoreDrillCheck(source.ID, at, maxAge, recorded.attempt, recorded.success, nil)
	item.Evidence = &general
	evidence := general
	item.PortableBackup = recorded.backup
	item.AlertPolicy, item.Alerts = recorded.alerts.Policy, recorded.alerts.Alerts
	if policy := item.AlertPolicy; policy != nil && policy.RequiresScheduledChecks() {
		policyAge := time.Duration(policy.MaxAgeSeconds) * time.Second
		evidence = assessScheduledRestoreDrillCheck(source.ID, at, min(maxAge, policyAge), recorded.scheduleRevision,
			recorded.scheduled.attempt, recorded.scheduled.success, recorded.scheduledErr)
		item.ScheduledEvidence = &evidence
		if evidence.Status == "missing" && evidence.ScheduleRevision != "" && recorded.schedule != nil {
			graceStart := recorded.policyEnabledAt
			if recorded.schedule.revisionStartedAt.After(graceStart) {
				graceStart = recorded.schedule.revisionStartedAt
			}
			if until := graceStart.Add(policyAge); at.Before(until) {
				item.ScheduledGraceUntil = &until
			}
		}
	}
	item.Status, item.Code, item.NextAction = evidence.Status, evidence.Code, recoveryEvidenceNextAction(evidence.Status)
	if evidence.RequireScheduledChecks && (evidence.Status == "missing" || evidence.Status == "stale" || evidence.Status == "unavailable") {
		item.NextAction = "inspect_restore_drill_schedule"
	}
	item.NeedsAttention = !evidence.Passed
	if schedule := recorded.schedule; schedule != nil {
		item.Schedule = &api.ManagedPostgresRecoverySchedule{
			Status: "scheduled", NextDueAt: schedule.nextDue, LastRunID: schedule.lastRunID,
		}
		if schedule.code != "" {
			item.Schedule.Status, item.Schedule.Code, item.Schedule.NextAction = "blocked", schedule.code, schedule.nextAction
			item.Schedule.RetryAt = &schedule.retryAt
			item.Status, item.Code, item.NextAction = item.Schedule.Status, schedule.code, schedule.nextAction
			item.NeedsAttention = true
		}
	}
	switch {
	case !source.Preview.IsZero():
		item.Status, item.Code, item.NextAction = "not_applicable", "restore_preview_unsupported", "none"
		item.NeedsAttention = false
	case source.State == StateDeleting:
		item.Status, item.Code, item.NextAction = "not_applicable", "restore_source_retiring", "none"
		item.NeedsAttention = false
	case source.Spec.RestoreWindowSeconds <= 0:
		item.Status, item.Code, item.NextAction = "unavailable", "restore_window_disabled", "review_restore_configuration"
		item.NeedsAttention = true
	}
	return item
}

func recoveryEvidenceNextAction(status string) string {
	switch status {
	case "passed":
		return "none"
	case "pending":
		return "wait_for_restore_drill"
	case "failed":
		return "inspect_restore_drill_run"
	case "missing", "stale":
		return "plan_restore_drill"
	default:
		return "review_restore_evidence"
	}
}
