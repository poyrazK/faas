package s3replication

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/s3replication/workdb"
)

// ConfigureScrubSchedule sets a policy's full scrub cadence and per-batch byte budget.
// A zero interval disables scheduled batches.
func (s Store) ConfigureScrubSchedule(ctx context.Context, policyID string, every time.Duration, batchBytes int64) error {
	if every != 0 && (every < time.Hour || every > 30*24*time.Hour || every%time.Second != 0) {
		return errors.New("scrub interval must be a whole number of seconds between 1h and 720h")
	}
	if batchBytes < 1 {
		return errors.New("scheduled scrub read budget must be positive")
	}
	rows, err := workdb.New().ConfigureReplicationScrubSchedule(ctx, s.Pool, workdb.ConfigureReplicationScrubScheduleParams{
		PolicyID: policyID, IntervalSeconds: int32(every / time.Second), BatchBytes: batchBytes,
	})
	if err != nil {
		return fmt.Errorf("configure replica scrub schedule: %w", err)
	}
	if rows == 0 {
		return ErrPolicyUnavailable
	}
	return nil
}

// RunScheduled processes one due batch using the policy's configured budget.
func (r ScrubRunner) RunScheduled(ctx context.Context, policyID string) (ScrubBatch, error) {
	claim, budget, err := r.Store.claimScheduledScrub(ctx, policyID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ScrubBatch{}, nil
	}
	if err != nil {
		return ScrubBatch{}, err
	}
	return r.runClaimedBatch(ctx, claim, budget, true)
}

func (s Store) claimScheduledScrub(ctx context.Context, policyID string) (workdb.ClaimReplicationScrubParams, int64, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return workdb.ClaimReplicationScrubParams{}, 0, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	q := workdb.New()
	due, err := q.ClaimReplicationScrubSchedule(ctx, tx, policyID)
	if err != nil {
		return workdb.ClaimReplicationScrubParams{}, 0, fmt.Errorf("claim replica scrub schedule: %w", err)
	}
	id := due.ActiveScrubID
	if id == "" {
		if _, err := s.readAuditTarget(ctx, tx, policyID); err != nil {
			return workdb.ClaimReplicationScrubParams{}, 0, err
		}
		id, err = q.StartReplicationScrub(ctx, tx, workdb.StartReplicationScrubParams{
			PolicyID: policyID, ScrubID: uuid.NewString(),
		})
		if err != nil {
			return workdb.ClaimReplicationScrubParams{}, 0, fmt.Errorf("start scheduled replica scrub: %w", err)
		}
	}

	claim := workdb.ClaimReplicationScrubParams{
		PolicyID: policyID, ScrubID: id, Token: uuid.NewString(), LeaseSeconds: scrubLeaseSeconds,
	}
	claimed, err := q.ClaimReplicationScrub(ctx, tx, claim)
	if err != nil {
		return workdb.ClaimReplicationScrubParams{}, 0, fmt.Errorf("lease scheduled replica scrub: %w", err)
	}
	if claimed == 0 {
		// An operator may have claimed or finished the same run. Roll
		// back the schedule slot so this worker does not delay a later batch.
		return workdb.ClaimReplicationScrubParams{}, 0, pgx.ErrNoRows
	}
	return claim, due.BatchBytes, tx.Commit(ctx)
}
