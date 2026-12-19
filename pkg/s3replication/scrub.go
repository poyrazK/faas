package s3replication

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/s3replication/workdb"
)

const (
	// The extra byte lets a bounded read detect an unexpected trailing byte.
	DefaultScrubReadBudget = int64(singlePutLimit) + 1
	scrubBatchHeads        = 8
	scrubLeaseSeconds      = int32(multipartLeaseDuration / time.Second)
)

var ErrScrubBusy = errors.New("another worker holds the replica scrub lease")
var errScrubLeaseLost = errors.New("replica scrub lease was lost")

type ScrubRunner struct {
	Store     Store
	Placement APIPlacement
}

type ScrubBatch struct {
	BatchBytesRead int64 `json:"batch_bytes_read"`
	NextReadBytes  int64 `json:"next_read_bytes,omitempty"`
}

// Start resumes the active scrub or captures a new upper key boundary.
func (r ScrubRunner) Start(ctx context.Context, policyID string) (string, error) {
	if _, err := r.Store.readAuditTarget(ctx, r.Store.Pool, policyID); err != nil {
		return "", err
	}
	id, err := workdb.New().StartReplicationScrub(ctx, r.Store.Pool, workdb.StartReplicationScrubParams{
		PolicyID: policyID, ScrubID: uuid.NewString(),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrPolicyUnavailable
	}
	return id, err
}

// RunBatch checks a bounded number of data heads and checkpoints each result.
// The budget bounds bytes read by this invocation, including full reads of
// failed objects and a byte to detect data longer than the recorded size.
func (r ScrubRunner) RunBatch(ctx context.Context, policyID, scrubID string, maxBytes int64) (ScrubBatch, error) {
	if maxBytes < 1 {
		return ScrubBatch{}, errors.New("replica scrub read budget must be positive")
	}
	pool := r.Store.Pool
	claim := workdb.ClaimReplicationScrubParams{
		PolicyID: policyID, ScrubID: scrubID, Token: uuid.NewString(), LeaseSeconds: scrubLeaseSeconds,
	}
	claimed, err := workdb.New().ClaimReplicationScrub(ctx, pool, claim)
	if err != nil {
		return ScrubBatch{}, fmt.Errorf("claim replica scrub: %w", err)
	}
	if claimed == 0 {
		current, err := readScrub(ctx, pool, policyID, scrubID)
		if err != nil || current.CompletedAt.Valid {
			return ScrubBatch{}, err
		}
		return ScrubBatch{}, ErrScrubBusy
	}
	return r.runClaimedBatch(ctx, claim, maxBytes, false)
}

func (r ScrubRunner) runClaimedBatch(ctx context.Context, claim workdb.ClaimReplicationScrubParams,
	maxBytes int64, scheduled bool,
) (batch ScrubBatch, err error) {
	q, pool := workdb.New(), r.Store.Pool
	policyID, scrubID, token := claim.PolicyID, claim.ScrubID, claim.Token
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if releaseErr := q.ReleaseReplicationScrub(cleanup, pool, workdb.ReleaseReplicationScrubParams{
			ScrubID: scrubID, Token: token,
		}); releaseErr != nil {
			err = errors.Join(err, fmt.Errorf("release replica scrub: %w", releaseErr))
		}
	}()

	scan, err := readScrub(ctx, pool, policyID, scrubID)
	if err != nil {
		return batch, err
	}
	policy, err := r.Store.readAuditTarget(ctx, pool, policyID)
	if err != nil {
		return batch, err
	}
	preflight, stop := context.WithTimeout(ctx, auditPreflightTimeout)
	err = r.Placement.CheckAuditTarget(preflight, policy)
	stop()
	if err != nil {
		return batch, fmt.Errorf("check replica scrub placement: %w", err)
	}
	heads, err := q.ListReplicationScrubHeads(ctx, pool, workdb.ListReplicationScrubHeadsParams{
		PolicyID: policyID, AfterKey: scan.CursorKey, EndKey: scan.EndKey, PageSize: scrubBatchHeads + 1,
	})
	if err != nil {
		return batch, fmt.Errorf("list replica scrub heads: %w", err)
	}

	cursor, remaining := scan.CursorKey, maxBytes
	for _, head := range heads[:min(len(heads), scrubBatchHeads)] {
		outcome := "unproven"
		var bytesRead int64
		if hasScrubProof(head) {
			reserved := head.SizeBytes + 1
			if reserved > remaining {
				batch.NextReadBytes = reserved
				if scheduled && reserved > maxBytes {
					updated, err := q.MarkReplicationScrubBudgetWait(ctx, pool, workdb.MarkReplicationScrubBudgetWaitParams{
						ScrubID: scrubID, Token: token, NextReadBytes: reserved,
					})
					if err != nil {
						return batch, fmt.Errorf("record scheduled scrub budget wait: %w", err)
					}
					if updated == 0 {
						return batch, errScrubLeaseLost
					}
				}
				return batch, nil
			}
			readLease := claim
			readLease.LeaseSeconds = max(claim.LeaseSeconds,
				int32((replicaReadTimeout(head.SizeBytes)+multipartLeaseDuration-multipartDeadline)/time.Second))
			claimed, err := q.ClaimReplicationScrub(ctx, pool, readLease)
			if err != nil {
				return batch, fmt.Errorf("renew replica scrub lease: %w", err)
			}
			if claimed == 0 {
				return batch, errScrubLeaseLost
			}
			remaining -= reserved
			outcome, bytesRead = r.readReplica(ctx, policy, head)
			if err := ctx.Err(); err != nil {
				return batch, err
			}
		}
		current, err := r.Store.readAuditTarget(ctx, pool, policyID)
		if err != nil {
			return batch, err
		}
		if current != policy {
			return batch, ErrPolicyUnavailable
		}
		_, err = q.CheckpointReplicationScrub(ctx, pool, workdb.CheckpointReplicationScrubParams{
			PolicyID: policyID, ScrubID: scrubID, Token: token, PreviousKey: cursor, ObjectKey: head.ObjectKey,
			SourceVersionID: head.SourceVersionID, TargetVersionID: head.TargetVersionID, TargetEtag: head.TargetEtag,
			Outcome: outcome, BytesRead: bytesRead,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return batch, errScrubLeaseLost
		}
		if err != nil {
			return batch, fmt.Errorf("checkpoint replica scrub: %w", err)
		}
		cursor = head.ObjectKey
		batch.BatchBytesRead += bytesRead
	}
	if len(heads) <= scrubBatchHeads {
		updated, err := q.CompleteReplicationScrub(ctx, pool, workdb.CompleteReplicationScrubParams{
			PolicyID: policyID, ScrubID: scrubID, Token: token,
		})
		if err != nil {
			return batch, fmt.Errorf("complete replica scrub: %w", err)
		}
		if updated == 0 {
			return batch, errScrubLeaseLost
		}
	}
	return batch, nil
}

func hasScrubProof(head workdb.ListReplicationScrubHeadsRow) bool {
	digest, err := base64.StdEncoding.Strict().DecodeString(head.Sha256)
	return err == nil && len(digest) == sha256.Size && base64.StdEncoding.EncodeToString(digest) == head.Sha256 &&
		head.SizeBytes >= 0 && head.SizeBytes <= MaxPilotObjectBytes && validETag(head.TargetEtag)
}

type scrubByteCounter int64

func (n *scrubByteCounter) Write(p []byte) (int, error) {
	*n += scrubByteCounter(len(p))
	return len(p), nil
}

func (r ScrubRunner) readReplica(ctx context.Context, policy Policy, head workdb.ListReplicationScrubHeadsRow) (string, int64) {
	readCtx, cancel := context.WithTimeout(ctx, replicaReadTimeout(head.SizeBytes))
	defer cancel()
	var bytesRead scrubByteCounter
	digest, err := r.Placement.read(readCtx, policy.App, policy.TargetBucket, head.ObjectKey,
		head.TargetVersionID, head.TargetEtag, head.SizeBytes, &bytesRead)
	if err != nil {
		return "unverified", int64(bytesRead)
	}
	if digest != head.Sha256 {
		return "checksum_mismatch", int64(bytesRead)
	}
	return "verified", int64(bytesRead)
}
