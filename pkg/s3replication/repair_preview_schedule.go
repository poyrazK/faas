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
	"github.com/onebox-faas/faas/pkg/s3replication/workdb"
)

type RepairPreviewScheduleConfig struct {
	Enabled  bool
	Limit    int
	MaxBytes int64
}

func (c RepairPreviewScheduleConfig) Validate() error {
	if err := validateRepairBatchLimit(c.Limit); err != nil {
		return err
	}
	if c.MaxBytes < 1 {
		return errors.New("repair preview read budget must be positive")
	}
	return nil
}

type RepairScheduleOutcomes struct {
	Eligible int64            `json:"eligible"`
	Existing int64            `json:"existing"`
	Enqueued int64            `json:"enqueued,omitempty"`
	Skipped  map[string]int64 `json:"skipped,omitempty"`
}

func (o *RepairScheduleOutcomes) add(items []RepairBatchItem) {
	for _, item := range items {
		switch item.Disposition {
		case "eligible":
			o.Eligible++
		case "existing":
			o.Existing++
		case "enqueued":
			o.Enqueued++
		case "skipped":
			if o.Skipped == nil {
				o.Skipped = make(map[string]int64)
			}
			o.Skipped[item.Code]++
		}
	}
}

type RepairPreviewStatus struct {
	PolicyID          string                 `json:"policy_id"`
	Enabled           bool                   `json:"enabled"`
	State             string                 `json:"state"`
	ScrubID           string                 `json:"scrub_id,omitempty"`
	BatchLimit        int32                  `json:"batch_limit"`
	BatchBytes        int64                  `json:"batch_bytes"`
	Outcomes          RepairScheduleOutcomes `json:"outcomes"`
	ReservedReadBytes int64                  `json:"reserved_read_bytes"`
	NextReadBytes     int64                  `json:"next_read_bytes,omitempty"`
	CompletedAt       *time.Time             `json:"completed_at,omitempty"`
	LastBatchFailed   bool                   `json:"last_batch_failed,omitempty"`
}

func (s Store) ConfigureRepairPreviewSchedule(ctx context.Context, policyID string, config RepairPreviewScheduleConfig) error {
	if err := config.Validate(); err != nil {
		return err
	}
	rows, err := workdb.New().ConfigureReplicationRepairPreviewSchedule(ctx, s.Pool, workdb.ConfigureReplicationRepairPreviewScheduleParams{
		PolicyID: policyID, Enabled: config.Enabled, BatchLimit: int32(config.Limit), BatchBytes: config.MaxBytes,
	})
	if err != nil {
		return fmt.Errorf("configure repair preview schedule: %w", err)
	}
	if rows == 0 {
		return ErrPolicyUnavailable
	}
	return nil
}

// RunScheduledPreview checks one page of the latest completed scrub and
// checkpoints its outcomes under the batch lease. It never applies repairs.
func (r RepairRunner) RunScheduledPreview(ctx context.Context, policyID string) (*RepairPreviewStatus, error) {
	q := workdb.New()
	token := uuid.NewString()
	claim, err := q.ClaimReplicationRepairPreviewSchedule(ctx, r.Store.Pool, workdb.ClaimReplicationRepairPreviewScheduleParams{
		PolicyID: policyID, Token: token, LeaseSeconds: scheduledCorruptionRepairLeaseSeconds,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("claim repair preview batch: %w", err)
	}
	var outcomes RepairScheduleOutcomes
	if err := json.Unmarshal(claim.Outcomes, &outcomes); err != nil {
		return nil, fmt.Errorf("read repair preview outcomes: %w", err)
	}

	batch, batchErr := r.planScheduledCorruptionBatch(ctx, CorruptionRepairBatchRequest{
		PolicyID: policyID, ScrubID: claim.ScrubID.String(), Cursor: claim.Cursor,
		Limit: int(claim.BatchLimit), MaxBytes: claim.BatchBytes,
	}, false, "", func(ctx context.Context) (int64, error) {
		return q.RenewReplicationRepairPreviewSchedule(ctx, r.Store.Pool, workdb.RenewReplicationRepairPreviewScheduleParams{
			PolicyID: policyID, Token: token, LeaseSeconds: scheduledCorruptionRepairLeaseSeconds,
		})
	})
	outcomes.add(batch.Items)
	raw, err := json.Marshal(outcomes)
	if err != nil {
		return nil, errors.Join(batchErr, err)
	}
	finish := workdb.FinishReplicationRepairPreviewScheduleParams{
		PolicyID: policyID, Token: token, Cursor: claim.Cursor, Outcomes: raw,
		NextReadBytes: claim.NextReadBytes, LastBatchFailed: batchErr != nil,
	}
	if batch.ScrubID != "" {
		finish.Cursor = batch.NextCursor
		finish.NextReadBytes = batch.NextReadBytes
		finish.ReservedReadBytes = batch.ReservedReadBytes
		finish.Done = batchErr == nil && batch.NextCursor == ""
	}
	// Preserve completed outcomes even when the operator stops the worker.
	finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer finishCancel()
	row, err := q.FinishReplicationRepairPreviewSchedule(finishCtx, r.Store.Pool, finish)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrLeaseLost
	}
	if err != nil {
		return nil, errors.Join(batchErr, fmt.Errorf("checkpoint repair preview batch: %w", err))
	}
	status, err := summarizeRepairPreview(row, true)
	return status, errors.Join(batchErr, err)
}

func (s Store) repairPreviewStatus(ctx context.Context, policyID string, policyEnabled bool) (*RepairPreviewStatus, error) {
	row, err := workdb.New().ReadReplicationRepairPreviewSchedule(ctx, s.Pool, policyID)
	var pgErr *pgconn.PgError
	if errors.Is(err, pgx.ErrNoRows) || (errors.As(err, &pgErr) && pgErr.Code == "42501") {
		// Roles that can inspect replication may have narrower grants than the preview worker.
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read repair preview schedule: %w", err)
	}
	return summarizeRepairPreview(row, policyEnabled)
}

func summarizeRepairPreview(row workdb.ObjectReplicationRepairPreviewSchedule, policyEnabled bool) (*RepairPreviewStatus, error) {
	result := &RepairPreviewStatus{
		PolicyID: row.PolicyID.String(), Enabled: row.Enabled, ScrubID: row.ScrubID.String(),
		BatchLimit: row.BatchLimit, BatchBytes: row.BatchBytes, ReservedReadBytes: row.ReservedReadBytes,
		NextReadBytes: row.NextReadBytes, LastBatchFailed: row.LastBatchFailed,
	}
	if err := json.Unmarshal(row.Outcomes, &result.Outcomes); err != nil {
		return nil, fmt.Errorf("read repair preview outcomes: %w", err)
	}
	if row.CompletedAt.Valid {
		result.CompletedAt = &row.CompletedAt.Time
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
	default:
		result.State = "pending"
	}
	return result, nil
}
