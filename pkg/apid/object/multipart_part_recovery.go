package object

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectrecovery"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/objectstorageactivity"
	"github.com/onebox-faas/faas/pkg/state"
)

const multipartPartRecoveryPage = 16

func (s *Service) runMultipartPartRecovery(ctx context.Context, observe func(string, string)) {
	ticker := time.NewTicker(objectRecoveryInterval)
	defer ticker.Stop()
	var after string
	for ctx.Err() == nil {
		var err error
		after, err = s.reconcileMultipartPartWrites(ctx, after, observe)
		if err != nil && ctx.Err() == nil {
			s.Host.Logger().Warn("object storage multipart part recovery failed", "err", logErr(err))
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
}

func (s *Service) reconcileMultipartPartWrites(parent context.Context, after string, observe func(string, string)) (string, error) {
	store, ok := s.Host.Store().(state.ObjectMultipartPartRecoveryStore)
	registry := s.Host.ObjectStorage()
	if !ok || registry == nil {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(parent, objectRecoveryInterval)
	defer cancel()
	page, err := store.ListObjectMultipartPartRecovery(ctx, after, multipartPartRecoveryPage)
	if err != nil {
		return after, err
	}
	var failures error
	for _, candidate := range page {
		if ctx.Err() != nil {
			return after, failures
		}
		after = candidate.Receipt.ID
		err := s.recoverMultipartPart(ctx, store, registry, candidate)
		if errors.Is(err, state.ErrConflict) {
			continue
		}
		outcome := "success"
		if err != nil {
			outcome = "deferred"
		}
		if observe != nil {
			observe("multipart_part", outcome)
		}
		if err != nil && !errors.Is(err, objectstorage.ErrNotFound) && !errors.Is(err, objectstorage.ErrUnavailable) && !errors.Is(err, objectstorage.ErrConfiguration) {
			failures = errors.Join(failures, err)
		}
	}
	if len(page) < multipartPartRecoveryPage {
		after = ""
	}
	return after, failures
}

func (s *Service) recoverMultipartPart(ctx context.Context, store state.ObjectMultipartPartRecoveryStore, registry *objectstorage.Registry, candidate state.ObjectMultipartPartRecoveryCandidate) error {
	receipt := candidate.Receipt
	bucket := receipt.Bucket
	backend, err := registry.Resolve(bucket.BackendID, bucket.BackendFingerprint)
	if err != nil || !objectstorage.SupportsOwnedMultipartPartProof(backend.Provider) {
		return objectstorage.ErrConfiguration
	}
	intent, err := readMultipartPartProofIntent(ctx, store, candidate)
	if err != nil {
		return err
	}
	expired := !candidate.UnsafeUntil.IsZero() && !candidate.UnsafeUntil.After(time.Now())
	canProve := intent.copySource != nil || intent.bodySHA256 != ""
	if !canProve && !expired {
		return state.ErrConflict
	}
	metrics, ok := s.Host.Store().(state.ObjectStorageProviderUsageStore)
	if !ok {
		return objectstorage.ErrConfiguration
	}
	request := objectrecovery.MultipartPart{
		ReceiptID: candidate.UploadID, Bucket: bucket.PhysicalName, Key: intent.key,
		UploadID: intent.uploadID, PartNumber: candidate.PartNumber, AttemptID: candidate.AttemptID,
	}
	var proof objectrecovery.MultipartPartProof
	if canProve {
		if err := metrics.RecordObjectStorageProviderRequest(ctx, bucket.ID, time.Now().UTC()); err != nil {
			return err
		}
		proof, err = objectstorage.ProveOwnedMultipartPart(ctx, backend.Provider, request)
		if err != nil && (!expired || !errors.Is(err, objectstorage.ErrNotFound)) {
			return err
		}
	}
	if !canProve || err != nil {
		if err := metrics.RecordObjectStorageProviderRequest(ctx, bucket.ID, time.Now().UTC()); err != nil {
			return err
		}
		proof, err = objectstorage.CancelOwnedMultipartPart(ctx, backend.Provider, objectrecovery.MultipartPartCancellation{
			MultipartPart: request, ExpiresAt: candidate.UnsafeUntil,
		})
	}
	if err != nil {
		return err
	}
	if intent.destinationGeneration != "" && proof.Generation != intent.destinationGeneration {
		return objectstorage.ErrUnavailable
	}
	if proof.Cancelled {
		finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), api.ObjectMutationObservationTimeout)
		defer cancel()
		return store.FinishCancelledObjectMultipartPart(finishCtx, receipt)
	}
	if !intent.matches(proof) {
		return objectstorage.ErrUnavailable
	}
	return objectstorageactivity.FinishMultipartPart(ctx, store, store, receipt)
}

type multipartPartProofIntent struct {
	key, uploadID, bodySHA256 string
	size                      int64
	copySource                *objectrecovery.MultipartPartCopySource
	destinationGeneration     string
}

func (i multipartPartProofIntent) matches(proof objectrecovery.MultipartPartProof) bool {
	if proof.Size != i.size {
		return false
	}
	if i.copySource != nil {
		return proof.CopySource != nil && *proof.CopySource == *i.copySource
	}
	return proof.CopySource == nil && i.bodySHA256 != "" && proof.SHA256 == i.bodySHA256
}

func readMultipartPartProofIntent(ctx context.Context, store state.ObjectMultipartPartRecoveryStore, candidate state.ObjectMultipartPartRecoveryCandidate) (multipartPartProofIntent, error) {
	if candidate.CopyAttempt {
		i, err := store.ReadObjectMultipartPartCopyIntent(ctx, candidate.Receipt)
		if err != nil {
			return multipartPartProofIntent{}, err
		}
		source, owned := i.OwnedPartCopySource(candidate.Receipt.Bucket)
		if !owned {
			return multipartPartProofIntent{}, state.ErrConflict
		}
		return multipartPartProofIntent{key: i.DestinationKey, uploadID: i.ProviderUploadID, size: i.ExpectedSize,
			copySource: &source, destinationGeneration: i.OwnedDestinationGeneration}, nil
	}
	i, err := store.ReadObjectMultipartPartPutIntent(ctx, candidate.Receipt)
	if err != nil {
		return multipartPartProofIntent{}, err
	}
	if !i.OwnedNodeProof {
		return multipartPartProofIntent{}, state.ErrConflict
	}
	return multipartPartProofIntent{key: i.DestinationKey, uploadID: i.ProviderUploadID, size: i.ExpectedSize, bodySHA256: i.BodySHA256}, nil
}
