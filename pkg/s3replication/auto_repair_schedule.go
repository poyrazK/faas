package s3replication

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/s3replication/workdb"
)

const maxHourlyAutoRepairs = 1000

var errAutomaticRepairAdmissionClosed = errors.New("automatic repair admission is no longer active for this scrub")

type automaticRepairRateWait struct {
	until time.Time
}

func (e *automaticRepairRateWait) Error() string {
	return "automatic repair hourly limit reached"
}

type AutoRepairScheduleConfig struct {
	Enabled     bool
	Limit       int
	MaxBytes    int64
	HourlyLimit int
}

func (c AutoRepairScheduleConfig) Validate() error {
	if err := validateRepairBatchLimit(c.Limit); err != nil {
		return err
	}
	if c.MaxBytes < 1 {
		return errors.New("automatic repair read budget must be positive")
	}
	if c.HourlyLimit < 0 || c.HourlyLimit > maxHourlyAutoRepairs || c.Enabled && c.HourlyLimit == 0 {
		return fmt.Errorf("automatic repair requires --max-repairs-per-hour between 1 and %d", maxHourlyAutoRepairs)
	}
	return nil
}

type AutoRepairStatus struct {
	PolicyID          string                 `json:"policy_id"`
	Enabled           bool                   `json:"enabled"`
	State             string                 `json:"state"`
	ScrubID           string                 `json:"scrub_id,omitempty"`
	BatchLimit        int32                  `json:"batch_limit"`
	BatchBytes        int64                  `json:"batch_bytes"`
	HourlyLimit       int32                  `json:"max_repairs_per_hour"`
	EnqueuedLastHour  int                    `json:"enqueued_last_hour"`
	Outcomes          RepairScheduleOutcomes `json:"outcomes"`
	ReservedReadBytes int64                  `json:"reserved_read_bytes"`
	NextReadBytes     int64                  `json:"next_read_bytes,omitempty"`
	NextAdmissionAt   *time.Time             `json:"next_admission_at,omitempty"`
	CompletedAt       *time.Time             `json:"completed_at,omitempty"`
	LastBatchFailed   bool                   `json:"last_batch_failed,omitempty"`
}

func (s Store) ConfigureAutoRepairSchedule(ctx context.Context, policyID string, config AutoRepairScheduleConfig) error {
	if err := config.Validate(); err != nil {
		return err
	}
	rows, err := workdb.New().ConfigureReplicationAutoRepairSchedule(ctx, s.Pool, workdb.ConfigureReplicationAutoRepairScheduleParams{
		PolicyID: policyID, Enabled: config.Enabled, BatchLimit: int32(config.Limit),
		BatchBytes: config.MaxBytes, HourlyLimit: int32(config.HourlyLimit),
	})
	if err != nil {
		return fmt.Errorf("configure automatic repair schedule: %w", err)
	}
	if rows == 0 {
		return ErrPolicyUnavailable
	}
	return nil
}

// RunScheduledAutoRepair applies one bounded page. The batch lease scopes each
// admission to the enabled policy and scrub. The journal and quota commit together.
func (r RepairRunner) RunScheduledAutoRepair(ctx context.Context, policyID string) (*AutoRepairStatus, error) {
	q := workdb.New()
	token := uuid.NewString()
	claim, err := q.ClaimReplicationAutoRepairSchedule(ctx, r.Store.Pool, workdb.ClaimReplicationAutoRepairScheduleParams{
		PolicyID: policyID, Token: token, LeaseSeconds: scheduledCorruptionRepairLeaseSeconds,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("claim automatic repair batch: %w", err)
	}
	var outcomes RepairScheduleOutcomes
	if err := json.Unmarshal(claim.Outcomes, &outcomes); err != nil {
		return nil, fmt.Errorf("read automatic repair outcomes: %w", err)
	}

	batch, batchErr := r.planScheduledCorruptionBatch(ctx, CorruptionRepairBatchRequest{
		PolicyID: policyID, ScrubID: claim.ScrubID.String(), Cursor: claim.Cursor,
		Limit: int(claim.BatchLimit), MaxBytes: claim.BatchBytes,
	}, true, token, func(ctx context.Context) (int64, error) {
		return q.RenewReplicationAutoRepairSchedule(ctx, r.Store.Pool, workdb.RenewReplicationAutoRepairScheduleParams{
			PolicyID: policyID, Token: token, LeaseSeconds: scheduledCorruptionRepairLeaseSeconds,
		})
	})
	for i := range batch.Items {
		item := &batch.Items[i]
		// An earlier worker may have committed the job before its page checkpoint.
		if item.Disposition == "existing" && item.Repair.Automatic && item.Repair.ScrubID == batch.ScrubID {
			item.Disposition = "enqueued"
		}
	}
	outcomes.add(batch.Items)
	raw, err := json.Marshal(outcomes)
	if err != nil {
		return nil, errors.Join(batchErr, err)
	}
	interruptedByPolicy := errors.Is(batchErr, errAutomaticRepairAdmissionClosed)
	finish := workdb.FinishReplicationAutoRepairScheduleParams{
		PolicyID: policyID, Token: token, Cursor: claim.Cursor, Outcomes: raw,
		NextReadBytes: claim.NextReadBytes, NextAdmissionAt: claim.NextAdmissionAt,
		LastBatchFailed: batchErr != nil && !interruptedByPolicy,
	}
	if batch.ScrubID != "" {
		finish.Cursor = batch.NextCursor
		finish.NextReadBytes = batch.NextReadBytes
		finish.NextAdmissionAt = pgtype.Timestamptz{Time: batch.nextAdmissionAt, Valid: !batch.nextAdmissionAt.IsZero()}
		finish.ReservedReadBytes = batch.ReservedReadBytes
		finish.Done = batchErr == nil && batch.NextCursor == ""
	}
	finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer finishCancel()
	row, err := q.FinishReplicationAutoRepairSchedule(finishCtx, r.Store.Pool, finish)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrLeaseLost
	}
	if err != nil {
		return nil, errors.Join(batchErr, fmt.Errorf("checkpoint automatic repair batch: %w", err))
	}
	if interruptedByPolicy {
		batchErr = nil
	}
	status, err := summarizeAutoRepair(row.ObjectReplicationAutoRepairSchedule, row.PolicyEnabled)
	return status, errors.Join(batchErr, err)
}

func (s Store) autoRepairStatus(ctx context.Context, policyID string, policyEnabled bool) (*AutoRepairStatus, error) {
	row, err := workdb.New().ReadReplicationAutoRepairSchedule(ctx, s.Pool, policyID)
	var pgErr *pgconn.PgError
	if errors.Is(err, pgx.ErrNoRows) || (errors.As(err, &pgErr) && pgErr.Code == "42501") {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read automatic repair schedule: %w", err)
	}
	return summarizeAutoRepair(row, policyEnabled)
}

func summarizeAutoRepair(row workdb.ObjectReplicationAutoRepairSchedule, policyEnabled bool) (*AutoRepairStatus, error) {
	result := &AutoRepairStatus{
		PolicyID: row.PolicyID.String(), Enabled: row.Enabled, ScrubID: row.ScrubID.String(),
		BatchLimit: row.BatchLimit, BatchBytes: row.BatchBytes, HourlyLimit: row.HourlyLimit,
		ReservedReadBytes: row.ReservedReadBytes, NextReadBytes: row.NextReadBytes, LastBatchFailed: row.LastBatchFailed,
	}
	if err := json.Unmarshal(row.Outcomes, &result.Outcomes); err != nil {
		return nil, fmt.Errorf("read automatic repair outcomes: %w", err)
	}
	now := time.Now()
	for _, admission := range row.RecentAdmissions {
		if admission.Time.Add(time.Hour).After(now) {
			result.EnqueuedLastHour++
		}
	}
	if row.CompletedAt.Valid {
		result.CompletedAt = &row.CompletedAt.Time
	}
	if row.NextAdmissionAt.Valid && row.NextAdmissionAt.Time.After(now) {
		result.NextAdmissionAt = &row.NextAdmissionAt.Time
	}
	switch {
	case !policyEnabled || !row.Enabled:
		result.State = "paused"
	case !row.ScrubID.Valid:
		result.State = "awaiting_scrub"
	case row.CompletedAt.Valid:
		result.State = "completed"
	case row.NextReadBytes > row.BatchBytes:
		result.State = "budget_wait"
	case result.NextAdmissionAt != nil:
		result.State = "rate_wait"
	default:
		result.State = "pending"
	}
	return result, nil
}
