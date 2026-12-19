package s3replication

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/s3replication/backfilldb"
	"github.com/onebox-faas/faas/pkg/s3replication/metricsdb"
	"github.com/onebox-faas/faas/pkg/s3replication/workdb"
)

func (s Store) Enroll(ctx context.Context, p Policy) error {
	if err := p.Validate(); err != nil {
		return err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	// Both bucket roles are reserved in the same transaction. The role table
	// excludes overlapping and reverse policies even during enrollment races.
	tag, err := tx.Exec(ctx, `
INSERT INTO object_replication_policies
    (id,account_id,app_id,source_bucket_id,target_bucket_id,source_fingerprint,target_fingerprint,api_base,prefix)
SELECT $1::uuid,src.account_id,src.app_id,src.id,dst.id,src.backend_fingerprint,dst.backend_fingerprint,$5,$6
FROM object_buckets src
JOIN object_buckets dst ON src.account_id=dst.account_id AND src.app_id=dst.app_id AND src.scope=dst.scope
JOIN apps a ON a.id=src.app_id AND a.account_id=src.account_id AND a.status<>'deleted'
JOIN object_bucket_versioning sv ON sv.bucket_id=src.id
JOIN object_bucket_versioning dv ON dv.bucket_id=dst.id
WHERE src.id=$2::uuid AND dst.id=$3::uuid AND a.slug=$4 AND src.backend_id<>dst.backend_id
  AND src.state='ready' AND dst.state='ready' AND NOT dst.public_read
  AND sv.state='ready' AND dv.state='ready' AND sv.observed_status='Enabled' AND dv.observed_status='Enabled'`,
		p.ID, p.SourceBucket, p.TargetBucket, p.App, p.APIBase, p.Prefix)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrPolicyUnavailable
	}
	_, err = tx.Exec(ctx, `
INSERT INTO object_replication_bucket_roles (bucket_id,policy_id)
SELECT id,$1::uuid FROM unnest(ARRAY[$2::uuid,$3::uuid]) id ORDER BY id`, p.ID, p.SourceBucket, p.TargetBucket)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s Store) SetEnabled(ctx context.Context, policyID string, enabled bool) error {
	tag, err := s.Pool.Exec(ctx, `
UPDATE object_replication_policies SET enabled=$2
WHERE id=$1::uuid AND (lease_until IS NULL OR lease_until<=now())`, policyID, enabled)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrPolicyUnavailable
	}
	return err
}

func (s Store) EnableDeleteMarkers(ctx context.Context, policyID string) error {
	tag, err := s.Pool.Exec(ctx, `
UPDATE object_replication_policies SET replicate_delete_markers=true
WHERE id=$1::uuid AND (lease_until IS NULL OR lease_until<=now())`, policyID)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrPolicyUnavailable
	}
	return err
}

func (s Store) Retry(ctx context.Context, policyID string, id int64) error {
	return s.retry(ctx, policyID, id, "")
}

func (s Store) RetryRepair(ctx context.Context, policyID, repairID string) error {
	return s.retry(ctx, policyID, 0, repairID)
}

func (s Store) retry(ctx context.Context, policyID string, id int64, repairID string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var locked bool
	err = tx.QueryRow(ctx, `
SELECT true FROM object_replication_policies
WHERE id=$1::uuid AND (lease_until IS NULL OR lease_until<=now()) FOR UPDATE`, policyID).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrPolicyUnavailable
	}
	if err != nil {
		return err
	}
	q := workdb.New()
	var updated int64
	if repairID != "" {
		updated, err = q.RetryBlockedReplicationRepair(ctx, tx, workdb.RetryBlockedReplicationRepairParams{PolicyID: policyID, ID: repairID})
	} else {
		updated, err = q.RetryBlockedReplicationWork(ctx, tx, workdb.RetryBlockedReplicationWorkParams{PolicyID: policyID, ID: id})
	}
	if err != nil {
		return err
	}
	if updated != 1 {
		return errors.New("replication row is not blocked")
	}
	return tx.Commit(ctx)
}

type Failure struct {
	ID                int64      `json:"id"`
	Key               string     `json:"key"`
	State             string     `json:"state"`
	Code              string     `json:"code"`
	Attempts          int        `json:"attempts"`
	ConfirmedFailures int32      `json:"confirmed_failures"`
	Disposition       string     `json:"disposition"`
	NextRetryAt       *time.Time `json:"next_retry_at,omitempty"`
}

type BackfillStatus struct {
	Pages                       int64      `json:"pages"`
	VersionsScanned             int64      `json:"versions_scanned"`
	CurrentNullSkipped          int64      `json:"current_null_skipped"`
	CurrentDeleteMarkersSkipped int64      `json:"current_delete_markers_skipped"`
	EnumerationCompletedAt      *time.Time `json:"enumeration_completed_at,omitempty"`
	Pending                     int64      `json:"pending"`
	Blocked                     int64      `json:"blocked"`
	Completed                   int64      `json:"completed"`
	Superseded                  int64      `json:"superseded"`
}

// RepairQueueStatus summarizes all outstanding repairs for a policy.
type RepairQueueStatus struct {
	Ready              int64      `json:"ready"`
	Delayed            int64      `json:"delayed"`
	KeyWait            int64      `json:"key_wait"`
	Blocked            int64      `json:"blocked"`
	OldestReadySeconds float64    `json:"oldest_ready_seconds"`
	LastVerifiedAt     *time.Time `json:"last_verified_at,omitempty"`
}

type AuditScheduleStatus struct {
	IntervalSeconds   int32     `json:"interval_seconds"`
	FreshnessDeadline time.Time `json:"freshness_deadline,omitzero"`
}

type ScrubScheduleStatus struct {
	IntervalSeconds   int32     `json:"interval_seconds"`
	BatchBytes        int64     `json:"batch_bytes"`
	FreshnessDeadline time.Time `json:"freshness_deadline"`
	NextReadBytes     int64     `json:"next_read_bytes,omitempty"`
}

type Status struct {
	DeleteMarkersEnabled bool                 `json:"delete_markers_enabled"`
	PolicyID             string               `json:"policy_id"`
	Enabled              bool                 `json:"enabled"`
	Pending              int64                `json:"pending"`
	Blocked              int64                `json:"blocked"`
	Completed            int64                `json:"completed"`
	Superseded           int64                `json:"superseded"`
	OldestPending        *time.Time           `json:"oldest_pending_at,omitempty"`
	OldestPendingSeconds *float64             `json:"oldest_pending_seconds,omitempty"`
	LastVerified         *time.Time           `json:"last_verified_at,omitempty"`
	Failures             []Failure            `json:"recent_failures,omitempty"`
	Backfill             *BackfillStatus      `json:"backfill,omitempty"`
	Audit                *AuditSummary        `json:"audit,omitempty"`
	AuditSchedule        *AuditScheduleStatus `json:"audit_schedule,omitempty"`
	SourceAudit          *SourceAuditSummary  `json:"source_audit,omitempty"`
	SourceAuditSchedule  *AuditScheduleStatus `json:"source_audit_schedule,omitempty"`
	Scrub                *ScrubSummary        `json:"scrub,omitempty"`
	ScrubSchedule        *ScrubScheduleStatus `json:"scrub_schedule,omitempty"`
	Integrity            *IntegritySummary    `json:"integrity,omitempty"`
	RepairPreview        *RepairPreviewStatus `json:"repair_preview,omitempty"`
	AutoRepair           *AutoRepairStatus    `json:"auto_repair,omitempty"`
	RepairQueue          RepairQueueStatus    `json:"repair_queue"`
	Repairs              []RepairResult       `json:"recent_repairs,omitempty"`
}

func (s Store) Status(ctx context.Context, policyID string) (Status, error) {
	status := Status{PolicyID: policyID}
	err := s.Pool.QueryRow(ctx, `
SELECT p.enabled, p.replicate_delete_markers,
    count(*) FILTER (WHERE w.state='pending'),count(*) FILTER (WHERE w.state='blocked'),
    count(*) FILTER (WHERE w.state='completed'),count(*) FILTER (WHERE w.state='superseded'),
    min(w.enqueued_at) FILTER (WHERE w.state IN ('pending','blocked')),
    extract(epoch FROM now()-min(w.enqueued_at) FILTER (WHERE w.state IN ('pending','blocked')))::float8,
    max(w.finished_at) FILTER (WHERE w.state='completed')
FROM object_replication_policies p LEFT JOIN object_replication_work w ON w.policy_id=p.id
WHERE p.id=$1::uuid GROUP BY p.id,p.enabled`, policyID).
		Scan(&status.Enabled, &status.DeleteMarkersEnabled, &status.Pending, &status.Blocked, &status.Completed, &status.Superseded,
			&status.OldestPending, &status.OldestPendingSeconds, &status.LastVerified)
	if errors.Is(err, pgx.ErrNoRows) {
		return status, ErrPolicyUnavailable
	}
	if err != nil {
		return status, err
	}
	rows, err := workdb.New().ListRecentReplicationFailures(ctx, s.Pool, policyID)
	if err != nil {
		return status, err
	}
	for _, row := range rows {
		f := Failure{
			ID: row.ID, Key: row.ObjectKey, State: row.State, Code: row.ErrorCode, Attempts: int(row.Attempts),
			ConfirmedFailures: row.ConfirmedFailures, Disposition: "blocked",
		}
		switch {
		case row.NextRetryAt.Valid:
			f.NextRetryAt = &row.NextRetryAt.Time
			f.Disposition = retryDisposition(f.Code)
		case f.Code == "destination_conflict":
			f.Disposition = "conflict"
		}
		status.Failures = append(status.Failures, f)
	}
	status.Backfill, err = s.backfillStatus(ctx, policyID)
	if err != nil {
		return status, err
	}
	audit, err := s.readAudit(ctx, policyID, "")
	if err == nil {
		summary := summarizeAudit(audit)
		status.Audit = &summary
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return status, err
	}
	sourceAudit, err := readSourceAudit(ctx, s.Pool, policyID, "")
	if err == nil {
		summary := summarizeSourceAudit(sourceAudit)
		status.SourceAudit = &summary
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return status, err
	}
	replicaScrub, err := readScrub(ctx, s.Pool, policyID, "")
	if err == nil {
		summary := summarizeScrub(replicaScrub)
		status.Scrub = &summary
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return status, err
	}
	auditMetrics, err := metricsdb.New().ReplicationMetricAudits(ctx, s.Pool, policyID)
	if err != nil {
		return status, err
	}
	if len(auditMetrics) == 0 {
		return status, ErrPolicyUnavailable
	}
	if schedule := auditMetrics[0]; schedule.IntervalSeconds > 0 {
		status.AuditSchedule = &AuditScheduleStatus{
			IntervalSeconds: schedule.IntervalSeconds, FreshnessDeadline: schedule.FreshnessDeadline.Time,
		}
	}
	sourceAuditMetrics, err := metricsdb.New().ReplicationMetricSourceAudits(ctx, s.Pool, policyID)
	if err != nil {
		return status, err
	}
	if len(sourceAuditMetrics) == 0 {
		return status, ErrPolicyUnavailable
	}
	if schedule := sourceAuditMetrics[0]; schedule.IntervalSeconds > 0 {
		status.SourceAuditSchedule = &AuditScheduleStatus{
			IntervalSeconds: schedule.IntervalSeconds, FreshnessDeadline: schedule.FreshnessDeadline.Time,
		}
	}
	scrubMetrics, err := metricsdb.New().ReplicationMetricScrubs(ctx, s.Pool, policyID)
	if err != nil {
		return status, err
	}
	if len(scrubMetrics) == 0 {
		return status, ErrPolicyUnavailable
	}
	if schedule := scrubMetrics[0]; schedule.IntervalSeconds > 0 {
		status.ScrubSchedule = &ScrubScheduleStatus{
			IntervalSeconds: schedule.IntervalSeconds, BatchBytes: schedule.BatchBytes,
			FreshnessDeadline: schedule.FreshnessDeadline.Time, NextReadBytes: schedule.NextReadBytes,
		}
	}
	status.Integrity, err = readIntegritySummary(ctx, s.Pool, policyID)
	if err != nil {
		return status, err
	}
	status.RepairPreview, err = s.repairPreviewStatus(ctx, policyID, status.Enabled)
	if err != nil {
		return status, err
	}
	status.AutoRepair, err = s.autoRepairStatus(ctx, policyID, status.Enabled)
	if err != nil {
		return status, err
	}
	queue, err := metricsdb.New().ReplicationRepairQueue(ctx, s.Pool, policyID)
	if err != nil {
		return status, err
	}
	if len(queue) == 0 {
		return status, ErrPolicyUnavailable
	}
	row := queue[0]
	status.RepairQueue = RepairQueueStatus{
		Ready: row.Ready, Delayed: row.Delayed, KeyWait: row.KeyWait, Blocked: row.Blocked,
		OldestReadySeconds: row.OldestReadySeconds,
	}
	if row.LastVerifiedAt.Valid {
		status.RepairQueue.LastVerifiedAt = &row.LastVerifiedAt.Time
	}

	repairs, err := workdb.New().ListRecentReplicationRepairs(ctx, s.Pool, policyID)
	if err != nil {
		return status, err
	}
	for _, repair := range repairs {
		status.Repairs = append(status.Repairs, summarizeRepair(repair.ObjectReplicationRepair))
	}
	return status, nil
}

func (s Store) backfillStatus(ctx context.Context, policyID string) (*BackfillStatus, error) {
	return readBackfillStatus(ctx, s.Pool, policyID)
}

func readBackfillStatus(ctx context.Context, db backfilldb.DBTX, policyID string) (*BackfillStatus, error) {
	row, err := backfilldb.New().GetBackfillStatus(ctx, db, policyID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	b := BackfillStatus{
		Pages: row.Pages, VersionsScanned: row.VersionsScanned,
		CurrentNullSkipped: row.CurrentNullSkipped, CurrentDeleteMarkersSkipped: row.CurrentDeleteMarkersSkipped,
		Pending: row.Pending, Blocked: row.Blocked, Completed: row.Completed, Superseded: row.Superseded,
	}
	if row.CompletedAt.Valid {
		b.EnumerationCompletedAt = &row.CompletedAt.Time
	}
	return &b, nil
}
