package state

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

var _ ObjectMultipartTransferStore = (*MemStore)(nil)

func (m *MemStore) BeginObjectMultipartPart(ctx context.Context, account, bucket, id, token string, part int32, size, maxObject int64, p api.ObjectStoragePolicy) error {
	if token == "" || len(token) > 128 {
		return ErrConflict
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}

	return m.admitMultipartPartLocked(account, bucket, id, token, part, size, maxObject, p)
}

func (m *MemStore) SettleObjectMultipartPart(ctx context.Context, account, id string, part int32, token string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}

	u := m.objectMultipartUploads[id]
	transfer := m.objectMultipartTransfers[id][part]
	if u.AccountID != account || token == "" || transfer.token != token || m.multipartPartWriterPendingLocked(id, part) {
		return ErrConflict
	}
	m.settleMultipartPartLocked(id, part)
	return nil
}

func (m *MemStore) settleMultipartPartLocked(id string, part int32) {
	transfer := m.objectMultipartTransfers[id][part]
	key := multipartPartWriterKey{id, part, transfer.token}
	if d, ok := m.objectMultipartPartWriters[key]; ok {
		d.settled = true
		m.objectMultipartPartWriters[key] = d
	}
	transfer.token, transfer.unsafeUntil = "", time.Time{}
	m.objectMultipartTransfers[id][part] = transfer
}

func (m *MemStore) multipartTransfersPendingLocked(id string) bool {
	if m.multipartPartWriterPendingLocked(id, 0) {
		return true
	}
	for _, transfer := range m.objectMultipartTransfers[id] {
		if transfer.token != "" && transfer.unsafeUntil.After(m.clock()) {
			return true
		}
	}
	return false
}

func (m *MemStore) PrepareObjectMultipartCompletion(ctx context.Context, u ObjectMultipartUpload, token string, size int64, parts []api.ObjectMultipartCompletedPart, p api.ObjectStoragePolicy) (ObjectMultipartUpload, error) {
	return m.prepareObjectMultipartCompletion(ctx, u, token, size, parts, p, false)
}

func (m *MemStore) PrepareOwnedObjectMultipartCompletion(ctx context.Context, u ObjectMultipartUpload, token string, size int64, parts []api.ObjectMultipartCompletedPart, p api.ObjectStoragePolicy) (ObjectMultipartUpload, error) {
	return m.prepareObjectMultipartCompletion(ctx, u, token, size, parts, p, true)
}

func (m *MemStore) prepareObjectMultipartCompletion(ctx context.Context, u ObjectMultipartUpload, token string, size int64, parts []api.ObjectMultipartCompletedPart, p api.ObjectStoragePolicy, provisional bool) (ObjectMultipartUpload, error) {
	if !validMultipartChecksumCompletion(u, parts, size) || !u.CompletionConditions.Valid() || token == "" || len(token) > 128 || size < 1 || size > api.MaxObjectUploadBytes || len(parts) < 1 || len(parts) > api.MaxMultipartParts {
		return ObjectMultipartUpload{}, ErrConflict
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		var zero0 ObjectMultipartUpload
		return zero0, err
	}

	current, ok := m.objectMultipartUploads[u.ID]
	if provisional && !canPrepareOwnedMultipartCompletion(current) {
		return ObjectMultipartUpload{}, ErrConflict
	}
	if !ok || current.Checksum.Policy != u.Checksum.Policy || ObjectMultipartIsCompleting(current.State) && !current.Checksum.Equal(u.Checksum) || !current.Protection.Equal(u.Protection) || current.EncryptionDefaultRevision != u.EncryptionDefaultRevision || !current.Encryption.Equal(u.Encryption) || current.PartRevision != u.PartRevision || m.multipartTransfersPendingLocked(u.ID) || ObjectMultipartIsCompleting(current.State) && (current.CompletionConditions != u.CompletionConditions || current.SizeBytes != size) {
		return ObjectMultipartUpload{}, ErrConflict
	}
	// Validate the claim before changing the capacity ledger.
	claimed, err := m.claimObjectMultipartLocked(u.AccountID, u.AppID, u.BucketID, u.ID, token, multipartCompletionOperation(u.CompletionConditions), parts, false, u.CompletionConditions)
	if err != nil {
		return ObjectMultipartUpload{}, err
	}
	var holdLease string
	if provisional {
		holdLease = token
	}
	if err = m.admitMultipartCompletionLocked(u.AccountID, u.BucketID, u.ID, u.Key, size, p, uuid.NewString(), holdLease); err != nil {
		m.objectMultipartUploads[u.ID] = current
		return ObjectMultipartUpload{}, err
	}
	claimed.SizeBytes = size
	claimed.Checksum = u.Checksum.Clone()
	m.objectMultipartUploads[u.ID] = claimed
	return cloneObjectMultipartUpload(claimed), nil
}

func (m *MemStore) ObjectMultipartAbortReady(ctx context.Context, id, token string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		var zero0 bool
		return zero0, err
	}

	u := m.objectMultipartUploads[id]
	if token == "" || u.LeaseToken != token || u.State != ObjectMultipartAborting {
		return false, ErrConflict
	}
	return !u.PartURLUnsafeUntil.After(m.clock()) && !m.multipartTransfersPendingLocked(id), nil
}

func (m *MemStore) FinishVerifiedObjectMultipartAbort(ctx context.Context, id, token string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}

	u := m.objectMultipartUploads[id]
	if token == "" || u.LeaseToken != token || u.State != ObjectMultipartAborting || u.PartURLUnsafeUntil.After(m.clock()) || m.multipartTransfersPendingLocked(id) {
		return ErrConflict
	}
	u.State, u.LeaseToken, u.LeaseUntil = ObjectMultipartAborted, "", time.Time{}
	u.AttemptCount, u.LastErrorCode = 0, ""
	u.recoveryFirstFailedAt = time.Time{}
	u.UpdatedAt, u.RetryAt = m.clock().UTC(), m.clock().UTC()
	commitSettlement, err := m.prepareMultipartNodeSettlementLocked(u)
	if err != nil {
		return err
	}
	if u.LifecycleAbort.ScanID != "" {
		released := m.trackedMultipartPartBytesLocked(id)
		u.lifecycleReleasedPartBytes = &released
	}
	m.objectMultipartUploads[id] = u
	commitSettlement()
	m.retireMultipartMutationLocked(id)
	for part, transfer := range m.objectMultipartTransfers[id] {
		m.settleMultipartPartLocked(id, part)
		if transfer.tracked {
			delete(m.objectMultipartPartGrants[id], part)
			delete(m.objectMultipartTransfers[id], part)
		} else {
			transfer.token, transfer.unsafeUntil = "", time.Time{}
			m.objectMultipartTransfers[id][part] = transfer
		}
	}
	return nil
}

func (m *MemStore) RejectObjectMultipartCompletion(ctx context.Context, id, token, code string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}

	u := m.objectMultipartUploads[id]
	if token == "" || u.LeaseToken != token || u.State != ObjectMultipartCompletingConditional || !validMultipartCompletionFailure(code) {
		return ErrConflict
	}
	u.State, u.CompletionErrorCode = ObjectMultipartAborting, code
	u.LeaseToken, u.LeaseUntil = "", time.Time{}
	u.AttemptCount, u.LastErrorCode = 0, code
	u.recoveryFirstFailedAt = time.Time{}
	u.UpdatedAt, u.RetryAt = m.clock().UTC(), m.clock().UTC()
	m.objectMultipartUploads[id] = u
	return nil
}

var _ ObjectCrossBucketMultipartStore = (*MemStore)(nil)

func (m *MemStore) BeginObjectCrossBucketMultipartPart(ctx context.Context, account, bucket, id, token string, part int32, size, maxObject int64, p api.ObjectStoragePolicy, source ObjectMultipartCopySource) error {
	if token == "" || len(token) > 128 || !validMultipartCopyAuthority(source, bucket) {
		return ErrConflict
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}

	g, _, err := m.resolveObjectS3CopySourceLocked(account, source.SubjectID, source.BucketID, source.Key)
	if err != nil || g.ID != source.GrantID || g.BucketID != bucket {
		return ErrConflict
	}
	if err = m.admitMultipartPartLocked(account, bucket, id, token, part, size, maxObject, p); err != nil {
		return err
	}
	transfer := m.objectMultipartTransfers[id][part]
	transfer.copySource = source
	m.objectMultipartTransfers[id][part] = transfer
	return nil
}
