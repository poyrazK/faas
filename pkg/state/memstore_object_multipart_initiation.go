package state

import (
	"context"

	"github.com/onebox-faas/faas/pkg/objectrecovery"
)

func (m *MemStore) multipartInitiationLocked(u ObjectMultipartUpload) (ObjectMultipartInitiation, error) {
	old, ok := m.objectMultipartUploads[u.ID]
	if !ok || !validMultipartMutationScope(u) || !validMultipartInitiation(u) || !originalMultipartMutationAuthority(old, u, m.clock()) {
		return ObjectMultipartInitiation{}, ErrConflict
	}
	receipt, ok := m.objectMutations[u.ID]
	if !ok || receipt.MultipartUploadID != u.ID {
		return ObjectMultipartInitiation{}, ErrNotFound
	}
	if receipt.Kind != ObjectBucketMutationRequest || receipt.Bucket.ID != old.BucketID || !sameObjectMutationBucket(receipt.Bucket, m.objectBuckets[old.BucketID]) {
		return ObjectMultipartInitiation{}, ErrConflict
	}
	d, ok := m.objectMultipartInitiations[u.ID]
	if !ok {
		// A pre-existing journal cannot be classified as never dispatched.
		d.Dispatched = true
	}
	d.Receipt = receipt
	return d, nil
}

func (m *MemStore) ReadObjectMultipartInitiation(ctx context.Context, u ObjectMultipartUpload) (ObjectMultipartInitiation, error) {
	if err := ctx.Err(); err != nil {
		return ObjectMultipartInitiation{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		var zero0 ObjectMultipartInitiation
		return zero0, err
	}

	return m.multipartInitiationLocked(u)
}

func (m *MemStore) DispatchObjectMultipartInitiation(ctx context.Context, u ObjectMultipartUpload) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}

	d, err := m.multipartInitiationLocked(u)
	if err != nil {
		return err
	}
	if d.Dispatched {
		return ErrConflict
	}
	d.Dispatched, d.DispatchToken = true, u.LeaseToken
	m.objectMultipartInitiations[u.ID] = d
	return nil
}

func (m *MemStore) ObserveObjectMultipartInitiation(ctx context.Context, u ObjectMultipartUpload, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}

	d, err := m.multipartInitiationLocked(u)
	if err != nil {
		return err
	}
	if !validMultipartInitiationResult(id) || !d.Dispatched || d.DispatchToken != u.LeaseToken || d.ProviderUploadID != "" && d.ProviderUploadID != id {
		return ErrConflict
	}
	d.ProviderUploadID = id
	m.objectMultipartInitiations[u.ID] = d
	return nil
}

func (m *MemStore) ObserveRecoveredObjectMultipartInitiation(ctx context.Context, u ObjectMultipartUpload, proof objectrecovery.MultipartInitiationProof) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}
	d, err := m.multipartInitiationLocked(u)
	if err != nil {
		return err
	}
	if !d.acceptsRecovery(u, proof) {
		return ErrConflict
	}
	old, now := m.objectMultipartUploads[u.ID], m.clock()
	if proof.Status == objectrecovery.MultipartInitiationCancelled && old.ExpiresAt.After(now) {
		return ErrConflict
	}
	if proof.Status == objectrecovery.MultipartInitiationExpired {
		if old.ExpiresAt.After(now) {
			old.ExpiresAt = now
			m.objectMultipartUploads[u.ID] = old
		}
	}
	d.ProviderUploadID = proof.UploadID
	m.objectMultipartInitiations[u.ID] = d
	return nil
}
