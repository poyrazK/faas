package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"golang.org/x/sync/errgroup"
)

type bucketDownloadBatchClient interface {
	SignPlannedBucketObjectParts(context.Context, string, string, api.ObjectDownloadPartBatchRequest) (api.ObjectDownloadPartBatch, error)
}

type bucketDownloadBatchReleaser interface {
	ReleasePlannedBucketObjectParts(context.Context, string, string, api.ObjectDownloadPartBatchReleaseRequest) (api.ObjectDownloadPartBatchRelease, error)
}

// Give nearby completions one signing request while a slower part streams.
const bucketDownloadRefillWindow = 25 * time.Millisecond

func transferBucketPartBatches(ctx context.Context, c bucketTransferClient, client bucketDownloadBatchClient, o bucketTransferOptions, file bucketDownloadPartFile, plan bucketDownloadPlan, queue *bucketDownloadQueue, markComplete func(int32) error) error {
	group, partCtx := errgroup.WithContext(ctx)
	finished := make(chan struct{}, o.parallel)
	// Refills and individual part retries share the signer.
	plan.signingSlot = make(chan struct{}, 1)

	releaser, _ := client.(bucketDownloadBatchReleaser)
	var batchesMu sync.Mutex
	outstanding := make(map[string]int)
	launch := func(work bucketDownloadWorkPart, grant api.ObjectSignedRequest, token string) {
		group.Go(func() error {
			if err := downloadAndMarkBucketPart(partCtx, c, o, file, plan, work, grant, markComplete); err != nil {
				return err
			}
			if token != "" {
				batchesMu.Lock()
				outstanding[token]--
				if outstanding[token] == 0 {
					delete(outstanding, token)
				}
				batchesMu.Unlock()
			}
			finished <- struct{}{}
			return nil
		})
	}
	group.Go(func() error {
		active := 0
		batching := queue.len() > 1
		for queue.len() > 0 || queue.repairs != nil {
			if err := partCtx.Err(); err != nil {
				return err
			}
			hadWork := queue.len() != 0
			if !hadWork {
				select {
				case work, ok := <-queue.repairs:
					queue.acceptRepair(work, ok)
				case <-finished:
					active--
				case <-partCtx.Done():
					return partCtx.Err()
				}
				if queue.len() == 0 {
					continue
				}
			}
			// A repair arriving into an idle queue can use any spare slot
			// while the existing parts are still streaming.
			if hadWork || active == o.parallel {
				var err error
				active, err = waitForBucketDownloadRefill(partCtx, finished, active)
				if err != nil {
					return err
				}
			}
			queue.collectRepairs()
			batching = batching || queue.len() > 1
			// Workers with saved prefixes need individual range URLs.
			for active < o.parallel && len(queue.ranges) != 0 {
				launch(queue.ranges[0], api.ObjectSignedRequest{}, "")
				queue.ranges = queue.ranges[1:]
				active++
			}
			if active == o.parallel || len(queue.whole) == 0 {
				continue
			}
			if !batching {
				// An isolated part can use individual signing while the next
				// repair is still being checked.
				launch(queue.whole[0], api.ObjectSignedRequest{}, "")
				queue.whole = queue.whole[1:]
				active++
				continue
			}
			// The active count includes workers retrying an interrupted part.
			// Newly granted URLs always have a worker ready to open them.
			requested := queue.whole[:min(o.parallel-active, len(queue.whole))]
			batch, token, err := plan.signPartBatch(partCtx, client, o, requested)
			if releaser == nil {
				token = ""
			}
			if token != "" {
				// A canceled or failed signing call may still have committed.
				batchesMu.Lock()
				outstanding[token] = len(batch.Parts)
				batchesMu.Unlock()
			}
			if err != nil {
				if bucketDownloadPlanUnavailable(err) {
					// Wait for the active workers before falling back for the suffix.
					return nil
				}
				return err
			}
			if err := validateBucketDownloadGrants(requested, batch.Parts); err != nil {
				return err
			}
			for i, part := range batch.Parts {
				launch(requested[i], part.Signed, token)
			}
			active += len(batch.Parts)
			queue.whole = queue.whole[len(batch.Parts):]
		}
		return nil
	})
	err := group.Wait()
	if len(outstanding) > 0 {
		releaseUnusedBucketDownloadBatches(ctx, releaser, o, outstanding)
	}
	if err != nil {
		return err
	}
	return ctx.Err()
}

func (q *bucketDownloadQueue) collectRepairs() {
	for q.repairs != nil {
		select {
		case work, ok := <-q.repairs:
			q.acceptRepair(work, ok)
		default:
			return
		}
	}
}

func releaseUnusedBucketDownloadBatches(ctx context.Context, client bucketDownloadBatchReleaser, o bucketTransferOptions, outstanding map[string]int) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()

	var group sync.WaitGroup
	for token := range outstanding {
		group.Go(func() {
			_, _ = client.ReleasePlannedBucketObjectParts(cleanup, o.app, o.bucket, api.ObjectDownloadPartBatchReleaseRequest{RecoveryToken: token})
		})
	}
	group.Wait()
}

func waitForBucketDownloadRefill(ctx context.Context, finished <-chan struct{}, active int) (int, error) {
	var refill <-chan time.Time
	for active > 0 {
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-finished:
			active--
			if refill == nil && active > 0 {
				timer := time.NewTimer(bucketDownloadRefillWindow)
				defer timer.Stop()
				refill = timer.C
			}
		case <-refill:
			return active, nil
		}
	}
	return 0, ctx.Err()
}

func validateBucketDownloadGrants(requested []bucketDownloadWorkPart, granted []api.ObjectDownloadSignedPart) error {
	if len(granted) == 0 || len(granted) > len(requested) {
		return errors.New("invalid download part batch size")
	}
	for i, part := range granted {
		if part.PartNumber != requested[i].part.PartNumber || part.Signed.URL == "" || part.Signed.ExpiresAt.IsZero() {
			return errors.New("download part batch did not match the requested prefix")
		}
	}
	return nil
}

func (p bucketDownloadPlan) batchProofs(ctx context.Context, o bucketTransferOptions, parts []bucketDownloadWorkPart, expired string) ([]api.ObjectDownloadPartProof, error) {
	cache := p.proofs
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if !time.Now().Before(cache.expires) || cache.proofs[parts[0].part.PartNumber-1] == expired {
		if err := p.refreshPartProofs(ctx, o); err != nil {
			return nil, err
		}
	}
	proofs := make([]api.ObjectDownloadPartProof, len(parts))
	for i, work := range parts {
		number := work.part.PartNumber
		proofs[i] = api.ObjectDownloadPartProof{PartNumber: number, Proof: cache.proofs[number-1]}
	}
	return proofs, nil
}

func (p bucketDownloadPlan) signPartBatch(ctx context.Context, client bucketDownloadBatchClient, o bucketTransferOptions, parts []bucketDownloadWorkPart) (api.ObjectDownloadPartBatch, string, error) {
	request := api.ObjectDownloadPartBatchRequest{
		ObjectDownloadPlanRequest: api.ObjectDownloadPlanRequest{Key: o.key, VersionID: o.versionID},
		ExpiresIn:                 bucketDownloadURLTTL,
	}
	if o.versionID == "" {
		request.IfMatch = p.ETag
	}
	if p.proofs.batchRecovery {
		var token [32]byte
		if _, err := rand.Read(token[:]); err != nil {
			return api.ObjectDownloadPartBatch{}, "", err
		}
		request.RecoveryToken = base64.RawURLEncoding.EncodeToString(token[:])
	}
	batch, err := retryBucketTransferSigning(ctx, p.signingSlot, func() (api.ObjectDownloadPartBatch, error) {
		proofs, err := p.batchProofs(ctx, o, parts, "")
		if err != nil {
			return api.ObjectDownloadPartBatch{}, err
		}
		request.Parts = proofs
		batch, err := signBucketDownloadBatchRequest(ctx, client, o, request)
		var problem *api.APIError
		if !errors.As(err, &problem) || problem.Problem.Code != api.ObjectDownloadPlanExpiredCode {
			return batch, err
		}
		request.Parts, err = p.batchProofs(ctx, o, parts, proofs[0].Proof)
		if err != nil {
			return api.ObjectDownloadPartBatch{}, err
		}
		return signBucketDownloadBatchRequest(ctx, client, o, request)
	})
	return batch, request.RecoveryToken, err
}

func signBucketDownloadBatchRequest(ctx context.Context, client bucketDownloadBatchClient, o bucketTransferOptions, request api.ObjectDownloadPartBatchRequest) (api.ObjectDownloadPartBatch, error) {
	batch, err := client.SignPlannedBucketObjectParts(ctx, o.app, o.bucket, request)
	if err == nil && len(batch.Parts) == 0 && request.RecoveryToken != "" {
		err = io.ErrUnexpectedEOF
	}
	if err == nil || request.RecoveryToken == "" || ctx.Err() != nil {
		return batch, err
	}
	var problem *api.APIError
	if errors.As(err, &problem) && problem.Problem.Status == http.StatusBadRequest && problem.Problem.Code == "object_storage_invalid" {
		// An older replica can reject the unknown field before reserving any grants.
		request.RecoveryToken = ""
		return client.SignPlannedBucketObjectParts(ctx, o.app, o.bucket, request)
	}
	if !ambiguousBucketDownloadBatchResponse(err) {
		return batch, err
	}
	if err := waitBucketTransfer(ctx, 100*time.Millisecond); err != nil {
		return api.ObjectDownloadPartBatch{}, err
	}
	batch, err = client.SignPlannedBucketObjectParts(ctx, o.app, o.bucket, request)
	if err != nil && ctx.Err() == nil {
		// An unconfirmed commit must not trigger signing with a fresh token
		// or fall back to individual signing.
		return api.ObjectDownloadPartBatch{}, fmt.Errorf("could not recover the download signing batch: %v", err)
	}
	return batch, err
}

func ambiguousBucketDownloadBatchResponse(err error) bool {
	var truncated *api.ResponseTruncatedError
	var invalidJSON *json.SyntaxError
	if isTransportError(err) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.As(err, &truncated) || errors.As(err, &invalidJSON) {
		return true
	}
	var problem *api.APIError
	return errors.As(err, &problem) &&
		(problem.Problem.Status == http.StatusBadGateway || problem.Problem.Status == http.StatusGatewayTimeout ||
			problem.Problem.Status == http.StatusServiceUnavailable && problem.Problem.Code == "object_storage_unavailable")
}
