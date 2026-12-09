package objectstorageactivity

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectrecovery"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

// ExecuteMultipartInitiation retains the original receipt through dispatch,
// observation and activation. Unknown replies cannot cause a second creation.
// A nil dispatch callback is reserved for ordinary legacy admission.
func ExecuteMultipartInitiation(ctx context.Context, store, journal any, bucket state.ObjectBucket, u state.ObjectMultipartUpload, call func(context.Context, func(context.Context) error) (string, error), provider objectstorage.Provider) (string, error) {
	legacy := func(callCtx context.Context) (string, error) { return call(callCtx, nil) }
	st, ok := journal.(state.ObjectMultipartInitiationStore)
	if !ok {
		return Execute(ctx, store, bucket, legacy)
	}
	d, err := st.ReadObjectMultipartInitiation(ctx, u)
	if errors.Is(err, state.ErrNotFound) {
		return Execute(ctx, store, bucket, legacy)
	}
	if err != nil {
		return "", err
	}
	b := d.Receipt.Bucket
	if b.ID != bucket.ID || b.AccountID != bucket.AccountID || b.AppID != bucket.AppID || b.BackendID != bucket.BackendID || b.BackendFingerprint != bucket.BackendFingerprint || b.PhysicalName != bucket.PhysicalName {
		return "", objectstorage.ErrConfiguration
	}
	if d.Dispatched {
		if d.ProviderUploadID != "" {
			return d.ProviderUploadID, nil
		}
		recovery, ok := journal.(state.ObjectMultipartInitiationRecoveryStore)
		request := objectrecovery.MultipartInitiation{
			ReceiptID: u.ID, Bucket: bucket.PhysicalName, Key: u.Key,
		}
		prove := objectstorage.OwnedMultipartInitiationProver(provider, request, time.Time{})
		if !ok || prove == nil || d.DispatchToken == "" {
			return "", objectstorage.ErrUnavailable
		}
		metrics, ok := store.(state.ObjectStorageProviderUsageStore)
		if !ok {
			return "", objectstorage.ErrConfiguration
		}
		probe := func(lookup func(context.Context) (objectrecovery.MultipartInitiationProof, error)) (objectrecovery.MultipartInitiationProof, error) {
			if err := metrics.RecordObjectStorageProviderRequest(ctx, bucket.ID, time.Now().UTC()); err != nil {
				return objectrecovery.MultipartInitiationProof{}, err
			}
			return lookup(ctx)
		}
		proof, err := probe(prove)
		if errors.Is(err, objectstorage.ErrNotFound) {
			if _, bounded := objectrecovery.IssuedAt(u.ID); !bounded || u.ExpiresAt.After(time.Now()) {
				return "", objectstorage.ErrUnavailable
			}
			proof, err = probe(objectstorage.OwnedMultipartInitiationProver(provider, request, u.ExpiresAt))
		}
		if err != nil {
			return "", err
		}
		observeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), api.ObjectMutationObservationTimeout)
		defer cancel()
		if err := recovery.ObserveRecoveredObjectMultipartInitiation(observeCtx, u, proof); err != nil {
			return "", err
		}
		return proof.UploadID, nil
	}
	id, err := call(ctx, func(dispatchCtx context.Context) error {
		return st.DispatchObjectMultipartInitiation(dispatchCtx, u)
	})
	if err != nil {
		return "", err
	}
	observeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), api.ObjectMutationObservationTimeout)
	defer cancel()
	if err := st.ObserveObjectMultipartInitiation(observeCtx, u, id); err != nil {
		return "", err
	}
	return id, nil
}
