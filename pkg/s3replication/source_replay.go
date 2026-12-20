package s3replication

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/s3replication/backfilldb"
	"github.com/onebox-faas/faas/pkg/s3replication/workdb"
)

const (
	DefaultSourceReplayLimit = 25
	MaxSourceReplayLimit     = 100
	sourceReplayKeyTimeout   = 30 * time.Second
)

var ErrSourceReplayIncomplete = errors.New("source replay batch incomplete")

type SourceReplayRequest struct {
	PolicyID, AuditID, After string
	Limit                    int
}

func (r SourceReplayRequest) Validate() error {
	if !immutableID(r.PolicyID) || !immutableID(r.AuditID) {
		return errors.New("provide canonical policy and source audit UUIDs for replay")
	}
	if r.Limit < 1 || r.Limit > MaxSourceReplayLimit {
		return fmt.Errorf("source replay limit must be between 1 and %d", MaxSourceReplayLimit)
	}
	if r.After != "" && !validKey(r.After) {
		return errors.New("provide a valid source key for --after")
	}
	return nil
}

type SourceReplayItem struct {
	Key             string `json:"key"`
	SourceVersionID string `json:"source_version_id"`
	Disposition     string `json:"disposition"`
	Code            string `json:"code,omitempty"`
	SizeBytes       *int64 `json:"size_bytes,omitempty"`
	WorkID          int64  `json:"work_id,omitempty"`
	WorkState       string `json:"work_state,omitempty"`
}

type SourceReplayReport struct {
	PolicyID  string             `json:"policy_id"`
	AuditID   string             `json:"audit_id"`
	Apply     bool               `json:"apply"`
	Items     []SourceReplayItem `json:"items"`
	NextAfter string             `json:"next_after,omitempty"`
}

type SourceReplayRunner struct {
	Store     Store
	Placement APIPlacement
}

// PlanBatch previews or enqueues one page of confirmed source gaps. An apply
// commits each item independently. Resume after the last settled finding if a
// later check or commit fails.
func (r SourceReplayRunner) PlanBatch(ctx context.Context, req SourceReplayRequest, apply bool) (SourceReplayReport, error) {
	if err := req.Validate(); err != nil {
		return SourceReplayReport{}, err
	}
	policy, gaps, err := r.Store.readSourceReplayBatch(ctx, req)
	if err != nil {
		return SourceReplayReport{}, err
	}
	report := SourceReplayReport{
		PolicyID: req.PolicyID, AuditID: req.AuditID, Apply: apply,
		Items: make([]SourceReplayItem, 0, min(req.Limit, len(gaps))),
	}
	// Already tracked findings can be reported even during a storage outage.
	placementChecked := false
	after := req.After
	for _, gap := range gaps[:min(req.Limit, len(gaps))] {
		keyCtx, cancel := context.WithTimeout(ctx, sourceReplayKeyTimeout)
		item, err := readSourceReplayItem(keyCtx, r.Store.Pool, req, gap.ObjectKey, gap.SourceVersionID)
		if err == nil && item.Disposition == "" {
			if !placementChecked {
				err = r.Placement.CheckVersioning(keyCtx, policy)
				placementChecked = err == nil
			}
			if err == nil {
				item, err = r.planSourceGap(keyCtx, policy, req.AuditID, item, apply)
			}
		}
		cancel()
		if err != nil {
			report.NextAfter = after
			return report, fmt.Errorf("%w at key %q: %w", ErrSourceReplayIncomplete, gap.ObjectKey, err)
		}
		report.Items = append(report.Items, item)
		after = gap.ObjectKey
	}
	if len(gaps) > req.Limit {
		report.NextAfter = after
	}
	return report, nil
}

func (s Store) readSourceReplayBatch(ctx context.Context, req SourceReplayRequest) (Policy, []workdb.ListReplicationSourceReplayGapsRow, error) {
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return Policy{}, nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	audit, err := readSourceAudit(ctx, tx, req.PolicyID, req.AuditID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Policy{}, nil, errors.New("source coverage audit was not found for this policy")
	}
	if err != nil {
		return Policy{}, nil, err
	}
	if !audit.CompletedAt.Valid {
		return Policy{}, nil, errors.New("source replay requires a completed coverage audit")
	}
	placement, err := readBackfill(ctx, tx, req.PolicyID)
	if err != nil {
		return Policy{}, nil, err
	}
	gaps, err := workdb.New().ListReplicationSourceReplayGaps(ctx, tx, workdb.ListReplicationSourceReplayGapsParams{
		AuditID: req.AuditID, AfterKey: req.After, PageSize: int32(req.Limit + 1),
	})
	if err != nil {
		return Policy{}, nil, err
	}
	return placement.policy, gaps, tx.Commit(ctx)
}

func readSourceReplayItem(ctx context.Context, db workdb.DBTX, req SourceReplayRequest, key, version string) (SourceReplayItem, error) {
	item := SourceReplayItem{Key: key, SourceVersionID: version}
	if err := ctx.Err(); err != nil {
		return item, err
	}
	if !validKey(key) || !immutableID(version) {
		item.Disposition, item.Code = "skipped", "invalid_identity"
		return item, nil
	}
	state, err := workdb.New().ReadReplicationSourceReplayState(ctx, db, workdb.ReadReplicationSourceReplayStateParams{
		PolicyID: req.PolicyID, AuditID: req.AuditID, ObjectKey: key, SourceVersionID: version,
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		item.Disposition, item.Code = "skipped", "stale_finding"
	case err != nil:
		return item, err
	case state.WorkID != 0 && (state.WorkKey != key || !state.WorkIsCopy):
		item.Disposition, item.Code = "skipped", "work_identity_conflict"
	case state.WorkID != 0 && !state.CanRearm:
		item.Disposition, item.WorkID, item.WorkState = "existing", state.WorkID, state.WorkState
	case state.HasHead:
		item.Disposition, item.Code = "skipped", "replica_recorded"
	}
	return item, nil
}

func (r SourceReplayRunner) planSourceGap(ctx context.Context, policy Policy, auditID string, item SourceReplayItem, apply bool) (SourceReplayItem, error) {
	exact, found, err := r.Placement.head(ctx, policy.App, policy.SourceBucket, item.Key, item.SourceVersionID, "")
	if err != nil {
		return item, fmt.Errorf("read audited source version: %w", err)
	}
	if !found {
		item.Disposition, item.Code = "skipped", "source_changed"
		return item, nil
	}
	if *exact.SizeBytes > MaxPilotObjectBytes {
		item.Disposition, item.Code = "skipped", "size_limit"
		return item, nil
	}
	// Check the current head after reading the immutable version's metadata.
	current, err := r.Placement.Current(ctx, policy.App, policy.SourceBucket, item.Key)
	if err != nil {
		return item, fmt.Errorf("check current source version: %w", err)
	}
	if current.Deleted || current.ID != item.SourceVersionID || current.ETag != exact.ETag {
		item.Disposition, item.Code = "skipped", "source_changed"
		return item, nil
	}
	item.SizeBytes = exact.SizeBytes
	if !apply {
		item.Disposition = "eligible"
		return item, nil
	}
	return r.Store.enqueueSourceReplay(ctx, policy, auditID, item, exact.ETag, *exact.SizeBytes)
}

func (s Store) enqueueSourceReplay(ctx context.Context, policy Policy, auditID string, item SourceReplayItem,
	etag string, size int64,
) (SourceReplayItem, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return item, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := backfilldb.New().LockBackfillPolicy(ctx, tx, policy.ID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			err = ErrPolicyUnavailable
		}
		return item, err
	}
	actual, err := readBackfill(ctx, tx, policy.ID)
	if err != nil {
		return item, err
	}
	if actual.policy != policy {
		return item, ErrPolicyUnavailable
	}
	row, err := workdb.New().EnqueueReplicationSourceReplay(ctx, tx, workdb.EnqueueReplicationSourceReplayParams{
		PolicyID: policy.ID, AuditID: auditID, ObjectKey: item.Key, SourceVersionID: item.SourceVersionID,
		SourceEtag: etag, SizeBytes: size,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// The upsert may have waited on live capture or another replay.
		// A separate statement can see the winning row after it commits.
		found, err := readSourceReplayItem(ctx, tx, SourceReplayRequest{PolicyID: policy.ID, AuditID: auditID}, item.Key, item.SourceVersionID)
		if err != nil {
			return item, err
		}
		if found.Disposition == "" {
			found.Disposition, found.Code = "skipped", "coverage_changed"
		}
		return found, tx.Commit(ctx)
	}
	if err != nil {
		return item, err
	}
	item.Disposition, item.WorkID, item.WorkState = "enqueued", row.ID, row.State
	return item, tx.Commit(ctx)
}
