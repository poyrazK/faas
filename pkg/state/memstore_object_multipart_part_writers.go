package state

import (
	"context"
	"github.com/google/uuid"
)

var _ ObjectMultipartPartCopyMutationStore = (*MemStore)(nil)

var _ ObjectMultipartPartMutationStore = (*MemStore)(nil)

func (m *MemStore) multipartPartWriterPendingLocked(id string, part int32) bool {
	for key, d := range m.objectMultipartPartWriters {
		if key.upload == id && (part == 0 || key.part == part) && d.dispatched && !d.settled {
			return true
		}
	}
	return false
}

func (m *MemStore) reserveMultipartPartWriterLocked(id string, part int32, token string) {
	for key, d := range m.objectMultipartPartWriters {
		if key.upload == id && key.part == part && !d.dispatched {
			d.settled = true
			m.objectMultipartPartWriters[key] = d
		}
	}
	if m.objectMultipartPartWriters == nil {
		m.objectMultipartPartWriters = map[multipartPartWriterKey]multipartPartWriter{}
	}
	writerID := uuid.NewString()
	m.objectMultipartPartWriters[multipartPartWriterKey{id, part, token}] = multipartPartWriter{receipt: ObjectBucketMutation{ID: writerID, MultipartPartWriterID: writerID, Bucket: m.objectBuckets[m.objectMultipartUploads[id].BucketID], Kind: ObjectBucketMutationRequest, CreatedAt: m.clock().UTC()}}
}

func (m *MemStore) DispatchObjectMultipartPartMutation(ctx context.Context, b ObjectBucket, id string, part int32, token string) (ObjectBucketMutation, error) {
	return m.dispatchMultipartPart(ctx, b, id, part, token, nil, nil)
}

func (m *MemStore) DispatchObjectMultipartPartCopyMutation(ctx context.Context, b ObjectBucket, id string, part int32, token string, intent ObjectMultipartPartCopyIntent) (ObjectBucketMutation, error) {
	if !validMultipartPartCopyDispatch(b, token, intent) {
		return ObjectBucketMutation{}, ErrConflict
	}
	return m.dispatchMultipartPart(ctx, b, id, part, token, &intent, nil)
}

func (m *MemStore) dispatchMultipartPart(ctx context.Context, b ObjectBucket, id string, part int32, token string, intent *ObjectMultipartPartCopyIntent, putIntent *ObjectMultipartPartPutIntent) (ObjectBucketMutation, error) {
	if err := ctx.Err(); err != nil {
		return ObjectBucketMutation{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		var zero0 ObjectBucketMutation
		return zero0, err
	}

	key := multipartPartWriterKey{id, part, token}
	d, ok := m.objectMultipartPartWriters[key]
	u := m.objectMultipartUploads[id]
	t := m.objectMultipartTransfers[id][part]
	if !ok || d.dispatched || d.settled || !sameObjectMutationBucket(b, d.receipt.Bucket) || !sameObjectMutationBucket(b, m.objectBuckets[b.ID]) || u.AccountID != b.AccountID || u.AppID != b.AppID || u.BucketID != b.ID || u.State != ObjectMultipartActive || !u.ExpiresAt.After(m.clock()) || t.token != token || !t.unsafeUntil.After(m.clock()) {
		return ObjectBucketMutation{}, ErrConflict
	}
	if authority := t.copySource; authority.BucketID != "" {
		grant, _, err := m.resolveObjectS3CopySourceLocked(b.AccountID, authority.SubjectID, authority.BucketID, authority.Key)
		if err != nil || grant.ID != authority.GrantID || grant.BucketID != b.ID {
			return ObjectBucketMutation{}, ErrConflict
		}
	}
	if intent != nil {
		source := m.objectBuckets[intent.SourceBucketID]
		if source.AccountID != b.AccountID || source.State != "ready" || source.BackendID != intent.SourceBackendID || source.BackendFingerprint != intent.SourceBackendFingerprint || source.PhysicalName != intent.SourcePhysicalName || u.Key != intent.DestinationKey || u.ProviderUploadID != intent.ProviderUploadID || intent.ExpectedSize > m.objectMultipartPartGrants[id][part] || (t.copySource.BucketID == "" && intent.SourceBucketID != b.ID) || (t.copySource.BucketID != "" && (intent.SourceBucketID != t.copySource.BucketID || intent.SourceKey != t.copySource.Key)) {
			return ObjectBucketMutation{}, ErrConflict
		}
		value := *intent
		d.copyIntent = &value
	}
	if putIntent != nil {
		if u.Key != putIntent.DestinationKey || u.ProviderUploadID != putIntent.ProviderUploadID || !m.validMultipartPartPutSizeLocked(u, part, putIntent.ExpectedSize) || t.copySource.BucketID != "" {
			return ObjectBucketMutation{}, ErrConflict
		}
		value := *putIntent
		d.putIntent = &value
	}
	d.dispatched = true
	m.objectMultipartPartWriters[key] = d
	m.putObjectMutationLocked(d.receipt)
	return d.receipt, nil
}

func (m *MemStore) FinishObjectMultipartPartMutation(ctx context.Context, r ObjectBucketMutation) error {
	return m.finishObjectMultipartPartMutation(ctx, r, false)
}

// FinishCancelledObjectMultipartPart settles the exact expired writer after
// the caller has verified a durable owned-node cancellation.
func (m *MemStore) FinishCancelledObjectMultipartPart(ctx context.Context, r ObjectBucketMutation) error {
	return m.finishObjectMultipartPartMutation(ctx, r, true)
}

func (m *MemStore) finishObjectMultipartPartMutation(ctx context.Context, r ObjectBucketMutation, cancelled bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}

	if !validMultipartPartReceipt(r) || !sameObjectMutationBucket(r.Bucket, m.objectBuckets[r.Bucket.ID]) {
		return ErrConflict
	}
	for key, d := range m.objectMultipartPartWriters {
		if d.receipt.ID != r.ID || !sameObjectMutationBucket(r.Bucket, d.receipt.Bucket) || !d.dispatched {
			continue
		}
		// A recovery worker may settle the exact owned write while the
		// synchronous provider acknowledgement is still on its way back.
		if !cancelled && d.settled && d.canProveOwnedPart() {
			return nil
		}
		actual, ok := m.objectMutations[r.ID]
		t := m.objectMultipartTransfers[key.upload][key.part]
		if !ok || actual.MultipartPartWriterID != r.ID || !sameObjectMutationBucket(r.Bucket, actual.Bucket) || d.settled || t.token != key.token {
			return ErrConflict
		}
		if cancelled && (!d.ownedCopy() && !d.ownedPut() || t.unsafeUntil.IsZero() || t.unsafeUntil.After(m.clock())) {
			return ErrConflict
		}
		d.settled = true
		m.objectMultipartPartWriters[key] = d
		m.settleMultipartPartLocked(key.upload, key.part)
		m.dropObjectMutationLocked(r.ID)
		return nil
	}
	return ErrConflict
}

func (m *MemStore) ReadObjectMultipartPartCopyIntent(ctx context.Context, r ObjectBucketMutation) (ObjectMultipartPartCopyIntent, error) {
	if err := ctx.Err(); err != nil {
		return ObjectMultipartPartCopyIntent{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		var zero0 ObjectMultipartPartCopyIntent
		return zero0, err
	}

	if r.ID == "" || r.ID != r.MultipartPartWriterID || r.Kind != ObjectBucketMutationRequest || r.UploadID != "" || r.MultipartUploadID != "" || !sameObjectMutationBucket(r.Bucket, m.objectBuckets[r.Bucket.ID]) {
		return ObjectMultipartPartCopyIntent{}, ErrConflict
	}
	for _, d := range m.objectMultipartPartWriters {
		if d.receipt.ID == r.ID && sameObjectMutationBucket(r.Bucket, d.receipt.Bucket) && d.dispatched && d.copyIntent != nil {
			return *d.copyIntent, nil
		}
	}
	return ObjectMultipartPartCopyIntent{}, ErrConflict
}

func (m *MemStore) validMultipartPartPutSizeLocked(u ObjectMultipartUpload, part int32, size int64) bool {
	if u.PartCount > 0 {
		return validFixedMultipartLayout(u) && part <= u.PartCount && size == min(u.PartSizeBytes, u.SizeBytes-int64(part-1)*u.PartSizeBytes)
	}
	return size <= m.objectMultipartPartGrants[u.ID][part]
}

func (m *MemStore) SettleAbandonedObjectMultipartPartWriters(ctx context.Context, id, token string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return 0, err
	}
	u := m.objectMultipartUploads[id]
	if token == "" || u.LeaseToken != token || u.State != ObjectMultipartAborting {
		return 0, ErrConflict
	}
	settled := 0
	for key, d := range m.objectMultipartPartWriters {
		if key.upload != id || !d.dispatched || d.settled {
			continue
		}
		t := m.objectMultipartTransfers[id][key.part]
		if t.token != key.token || t.unsafeUntil.IsZero() || t.unsafeUntil.After(m.clock()) {
			continue
		}
		d.settled = true
		m.objectMultipartPartWriters[key] = d
		m.settleMultipartPartLocked(id, key.part)
		m.dropObjectMutationLocked(d.receipt.ID)
		settled++
	}
	return settled, nil
}
