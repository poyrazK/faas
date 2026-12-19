package s3replication

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/s3replication/workdb"
)

type CorruptionRepairBatchRequest struct {
	PolicyID, ScrubID, Cursor string
	Limit                     int
	MaxBytes                  int64
}

func (r CorruptionRepairBatchRequest) Validate() error {
	_, err := r.afterKey()
	return err
}

func (r CorruptionRepairBatchRequest) cursorPrefix() string {
	return "scrub/1/" + r.PolicyID + "/" + r.ScrubID + "/"
}

func (r CorruptionRepairBatchRequest) afterKey() (string, error) {
	if !immutableID(r.PolicyID) || !immutableID(r.ScrubID) {
		return "", errors.New("provide canonical policy and scrub UUIDs for batch repair")
	}
	if err := validateRepairBatchLimit(r.Limit); err != nil {
		return "", err
	}
	if r.MaxBytes <= 0 {
		return "", errors.New("corruption repair batch read budget must be positive")
	}
	key, ok := decodeRepairBatchCursor(r.Cursor, r.cursorPrefix())
	if !ok {
		return "", errors.New("invalid repair batch cursor for this policy and scrub")
	}
	return key, nil
}

func (r CorruptionRepairBatchRequest) cursorAfter(key string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(r.cursorPrefix() + key))
}

type CorruptionRepairBatchResult struct {
	PolicyID          string            `json:"policy_id"`
	ScrubID           string            `json:"scrub_id"`
	Apply             bool              `json:"apply"`
	Items             []RepairBatchItem `json:"items"`
	ReservedReadBytes int64             `json:"reserved_read_bytes"`
	NextReadBytes     int64             `json:"next_read_bytes,omitempty"`
	NextCursor        string            `json:"next_cursor,omitempty"`
	nextAdmissionAt   time.Time
}

type corruptionRepairReadBudgetExceeded struct {
	required int64
}

func (e *corruptionRepairReadBudgetExceeded) Error() string {
	return fmt.Sprintf("corruption repair source requires %d bytes of read budget", e.required)
}

// PlanCorruptionBatch checks one page of a completed scrub. Each apply commits
// independently and the cursor advances only after a finding has an outcome.
func (r RepairRunner) PlanCorruptionBatch(ctx context.Context, req CorruptionRepairBatchRequest, apply bool) (CorruptionRepairBatchResult, error) {
	return r.planCorruptionBatch(ctx, req, apply, "", time.Time{})
}

// A scheduled page stops starting new items after ten minutes. An item already
// started can finish one maximum-size source read plus its control requests.
func scheduledCorruptionRepairTimeout() time.Duration {
	return multipartDeadline + replicaReadTimeout(MaxPilotObjectBytes) + 2*corruptionRepairControlTimeout
}

const scheduledCorruptionRepairLeaseSeconds = int32(multipartLeaseDuration / time.Second)

func (r RepairRunner) planScheduledCorruptionBatch(ctx context.Context, req CorruptionRepairBatchRequest, apply bool, autoToken string,
	renew func(context.Context) (int64, error),
) (CorruptionRepairBatchResult, error) {
	startUntil := time.Now().Add(multipartDeadline)
	batchCtx, cancel := context.WithTimeout(ctx, scheduledCorruptionRepairTimeout())
	defer cancel()
	renewal := make(chan error, 1)
	go func() {
		err := renewScheduledCorruptionRepairLease(batchCtx, renew)
		if err != nil {
			cancel()
		}
		renewal <- err
	}()
	result, err := r.planCorruptionBatch(batchCtx, req, apply, autoToken, startUntil)
	cancel()
	return result, errors.Join(err, <-renewal)
}

// The schedule lease is renewed during long reads. After a worker exits,
// takeover still waits at most one lease period after its last renewal.
func renewScheduledCorruptionRepairLease(ctx context.Context, renew func(context.Context) (int64, error)) error {
	ticker := time.NewTicker(multipartLeaseDuration / 2)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			renewCtx, stop := context.WithTimeout(ctx, transferPreflightTimeout)
			rows, err := renew(renewCtx)
			stop()
			if ctx.Err() != nil {
				return nil
			}
			if err != nil {
				return fmt.Errorf("renew scheduled corruption repair lease: %w", err)
			}
			if rows == 0 {
				return ErrLeaseLost
			}
		}
	}
}

func (r RepairRunner) planCorruptionBatch(ctx context.Context, req CorruptionRepairBatchRequest, apply bool, autoToken string, startUntil time.Time) (CorruptionRepairBatchResult, error) {
	after, err := req.afterKey()
	if err != nil {
		return CorruptionRepairBatchResult{}, err
	}
	findings, err := r.Store.readCorruptionRepairBatch(ctx, req, after)
	if err != nil {
		return CorruptionRepairBatchResult{}, err
	}
	report := CorruptionRepairBatchResult{
		PolicyID: req.PolicyID, ScrubID: req.ScrubID, Apply: apply,
		Items: make([]RepairBatchItem, 0, min(req.Limit, len(findings))),
	}
	remaining := req.MaxBytes
	for _, finding := range findings[:min(req.Limit, len(findings))] {
		if len(report.Items) > 0 && !startUntil.IsZero() && !time.Now().Before(startUntil) {
			report.NextCursor = req.cursorAfter(after)
			return report, nil
		}
		item, err := r.planCorruptionBatchItem(ctx, req, finding, apply, &remaining, autoToken)
		report.ReservedReadBytes = req.MaxBytes - remaining
		if err != nil {
			report.NextCursor = req.cursorAfter(after)
			var budget *corruptionRepairReadBudgetExceeded
			if errors.As(err, &budget) {
				report.NextReadBytes = budget.required
				return report, nil
			}
			var rate *automaticRepairRateWait
			if errors.As(err, &rate) {
				report.nextAdmissionAt = rate.until
				return report, nil
			}
			return report, fmt.Errorf("%w at key %q: %w", ErrRepairBatchIncomplete, finding.ObjectKey, err)
		}
		report.Items = append(report.Items, item)
		after = finding.ObjectKey
	}
	if len(findings) > req.Limit {
		report.NextCursor = req.cursorAfter(after)
	}
	return report, nil
}

func (r RepairRunner) planCorruptionBatchItem(ctx context.Context, req CorruptionRepairBatchRequest,
	finding workdb.ListReplicationCorruptionRepairFindingsRow, apply bool, remaining *int64, autoToken string,
) (RepairBatchItem, error) {
	item := RepairBatchItem{Key: finding.ObjectKey, DamagedTargetVersion: finding.TargetVersionID}
	if err := ctx.Err(); err != nil {
		return item, err
	}
	if !validKey(finding.ObjectKey) {
		item.Disposition, item.Code, item.Detail = "skipped", "invalid_key", "repair does not support this object key"
		return item, nil
	}
	repair, err := r.planCorruption(ctx, CorruptionRepairRequest{
		PolicyID: req.PolicyID, ScrubID: req.ScrubID, Key: finding.ObjectKey,
	}, apply, remaining, autoToken)
	if err != nil {
		code := corruptionRepairSkipCode(err)
		if code == "" {
			return item, err
		}
		item.Disposition, item.Code, item.Detail = "skipped", code, err.Error()
		return item, nil
	}
	item.setRepair(repair)
	return item, nil
}

func corruptionRepairSkipCode(err error) string {
	switch {
	case errors.Is(err, errCorruptionRepairUnavailable):
		return "stale_or_ineligible"
	case errors.Is(err, errCorruptionRepairSize):
		return "size_limit"
	case errors.Is(err, errRevisionChanged):
		return "conflict"
	default:
		return repairSkipCode(err)
	}
}

func (s Store) readCorruptionRepairBatch(ctx context.Context, req CorruptionRepairBatchRequest, after string) ([]workdb.ListReplicationCorruptionRepairFindingsRow, error) {
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	scrub, err := readScrub(ctx, tx, req.PolicyID, req.ScrubID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errors.New("replica scrub was not found for this policy")
	}
	if err != nil {
		return nil, err
	}
	if !scrub.CompletedAt.Valid {
		return nil, errors.New("batch repair requires a completed replica scrub")
	}
	rows, err := workdb.New().ListReplicationCorruptionRepairFindings(ctx, tx, workdb.ListReplicationCorruptionRepairFindingsParams{
		ScrubID: req.ScrubID, AfterKey: after, PageSize: int32(req.Limit + 1),
	})
	if err != nil {
		return nil, err
	}
	return rows, tx.Commit(ctx)
}
