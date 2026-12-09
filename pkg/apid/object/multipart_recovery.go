package object

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	multipartRecoveryConcurrency = 4
	multipartRecoveryBatch       = 20
)

type multipartRecoveryResult struct {
	backendID string
	operation string
	outcome   string
	err       error
}

func (s *Service) ReconcileObjectMultipartUploads(ctx context.Context, observe func(string, string)) error {
	return s.runMultipartRecovery(ctx, observe, nil, nil)
}

// Run up to four recoveries per process and one per backend across replicas.
// A free slot can refill while another backend is stalled.
// A nil tick channel runs a single batch for callers that need to await it.
func (s *Service) runMultipartRecovery(ctx context.Context, observe func(string, string), ticks <-chan time.Time, metrics *multipartRecoveryMetrics) error {
	store, ok := s.Host.Store().(state.ObjectMultipartRecoveryStore)
	buckets, hasBuckets := s.Host.Store().(state.ObjectBucketStore)
	if !ok || !hasBuckets {
		return nil
	}
	active := map[string]struct{}{}
	var skipped []string
	results := make(chan multipartRecoveryResult, multipartRecoveryConcurrency)
	var batchErr error
	reportError := func(err error) {
		if err == nil || ctx.Err() != nil {
			return
		}
		if ticks == nil {
			batchErr = errors.Join(batchErr, err)
		} else {
			s.Host.Logger().Warn("object storage multipart recovery failed", "err", logErr(err))
		}
	}
	finish := func(result multipartRecoveryResult) {
		delete(active, result.backendID)
		if result.outcome != "" && observe != nil {
			observe("multipart_"+result.operation, result.outcome)
		}
		reportError(result.err)
	}
	defer func() {
		for len(active) != 0 {
			finish(<-results)
		}
	}()

	remaining, exhausted := multipartRecoveryBatch, false
	s.observeMultipartRecoveryBacklog(ctx, store, metrics)
	for ctx.Err() == nil {
		if remaining > 0 && !exhausted && len(active) < multipartRecoveryConcurrency && s.Host.ObjectStorage() != nil {
			excluded := make([]string, 0, len(active))
			for backend := range active {
				excluded = append(excluded, backend)
			}
			candidate, err := store.NextObjectMultipartRecovery(ctx, excluded, skipped, !s.ObjectStorageEnabled())
			switch {
			case errors.Is(err, state.ErrNotFound):
				exhausted = true
			case err != nil:
				reportError(err)
				remaining = 0
			default:
				remaining--
				// Each upload gets one attempt per sweep. If completion
				// transitions to abort, cleanup starts in the next sweep.
				skipped = append(skipped, candidate.Upload.ID)
				active[candidate.BackendID] = struct{}{}
				go func(ctx context.Context) {
					results <- s.recoverMultipartCandidate(ctx, store, buckets, candidate)
				}(ctx)
				continue
			}
		}
		if ticks == nil && len(active) == 0 {
			return batchErr
		}
		select {
		case <-ctx.Done():
		case <-ticks:
			remaining, exhausted = multipartRecoveryBatch, false
			skipped = skipped[:0]
			s.observeMultipartRecoveryBacklog(ctx, store, metrics)
		case result := <-results:
			finish(result)
			exhausted = false
		}
	}
	return ctx.Err()
}

func (s *Service) recoverMultipartCandidate(ctx context.Context, store state.ObjectMultipartRecoveryStore, buckets state.ObjectBucketStore, candidate state.ObjectMultipartRecoveryCandidate) multipartRecoveryResult {
	result := multipartRecoveryResult{backendID: candidate.BackendID}
	u := candidate.Upload
	// Pausing new signing must still allow an expired initiation to
	// recover its provider identity so a later sweep can abort it.
	if u.State == state.ObjectMultipartInitiating && !s.ObjectStorageEnabled() && u.ExpiresAt.After(time.Now()) {
		return result
	}
	// Keep claim and provider settlement within the upload's lease window.
	claimCtx, cancelClaim := context.WithTimeout(ctx, api.ObjectUploadSettlementTimeout)
	defer cancelClaim()
	bucket, err := buckets.GetObjectBucket(claimCtx, u.AccountID, u.AppID, u.BucketID)
	if err != nil {
		result.err = err
		return result
	}
	if ctx.Err() != nil || bucket.BackendID != candidate.BackendID {
		return result
	}
	claimed, err := store.ClaimObjectMultipartRecovery(claimCtx, candidate, uuid.NewString())
	cancelClaim()
	if errors.Is(err, state.ErrConflict) || errors.Is(err, state.ErrNotFound) || errors.Is(err, state.ErrObjectMultipartBackendBusy) {
		return result
	}
	if err != nil {
		result.err = err
		return result
	}
	result.operation, result.outcome = claimed.State, "success"
	if err = s.ExecuteObjectMultipartOperation(ctx, store, bucket, claimed); err != nil {
		result.outcome = "deferred"
	}
	result.err = finishObjectMultipartOperation(ctx, func(releaseCtx context.Context) error {
		var throttled *objectstorage.BackendThrottleError
		if errors.As(err, &throttled) {
			delay := throttled.RetryAfter
			if delay <= 0 {
				delay = 30 * time.Second
			}
			delay = min(delay, state.ObjectMultipartRecoveryMaxCooldown)
			delay = (delay + time.Second - 1).Truncate(time.Second)
			return store.DeferObjectMultipartRecoverySlot(releaseCtx, candidate.BackendID, claimed.LeaseToken, delay)
		}
		return store.ReleaseObjectMultipartRecoverySlot(releaseCtx, candidate.BackendID, claimed.LeaseToken)
	})
	return result
}
