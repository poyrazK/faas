package state

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
)

var _ ObjectMultipartCompletionStore = (*MemStore)(nil)
var _ OwnedMultipartCompletionReservationStore = (*MemStore)(nil)

func (m *MemStore) DispatchObjectMultipartCompletion(ctx context.Context, u ObjectMultipartUpload) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}

	old, ok := m.objectMultipartUploads[u.ID]
	if !ok || !m.ownedMultipartResultLocked(old, u) {
		return ErrConflict
	}
	if id, write := m.multipartCompletionHoldLocked(u.ID); id != "" {
		if old.CompletionDispatched || write.Settled || write.BucketID != u.BucketID || write.KeyHash != objectKeyHash(u.Key) {
			return ErrConflict
		}
		if !write.NativeVersion {
			m.commitMultipartKeyGrantLocked(u.BucketID, write.KeyHash, id, u.SizeBytes)
		}
		write.MultipartHold = multipartCompletionHold{}
		m.objectWriteAdmissions[id] = write
	}
	old.CompletionDispatched = true
	old.UpdatedAt = m.clock().UTC()
	m.objectMultipartUploads[u.ID] = old
	return nil
}

func (m *MemStore) multipartCompletionHoldLocked(uploadID string) (string, objectWriteAdmission) {
	for id, write := range m.objectWriteAdmissions {
		if write.MultipartID == uploadID && write.MultipartHold.Lease != "" {
			return id, write
		}
	}
	return "", objectWriteAdmission{}
}

func (m *MemStore) ReleaseUnstartedObjectMultipartCompletion(ctx context.Context, u ObjectMultipartUpload) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}
	old, ok := m.objectMultipartUploads[u.ID]
	now := m.clock().UTC()
	if !ok || !m.ownedMultipartResultLocked(old, u) || !canReleaseUnstartedMultipart(old, u, now) {
		return ErrConflict
	}
	id, write := m.multipartCompletionHoldLocked(u.ID)
	hold := write.MultipartHold
	usage := m.objectUsage[u.BucketID]
	if id == "" || write.Settled || write.BucketID != u.BucketID || write.KeyHash != objectKeyHash(u.Key) || hold.Lease != u.LeaseToken ||
		usage.GrantedBytes < hold.Bytes || usage.GrantedKeys < hold.Keys {
		return ErrConflict
	}
	usage.GrantedBytes -= hold.Bytes
	usage.GrantedKeys -= hold.Keys
	m.objectUsage[u.BucketID] = usage
	delete(m.objectWriteAdmissions, id)
	old.State, old.LeaseToken, old.LeaseUntil = ObjectMultipartActive, "", time.Time{}
	old.SizeBytes, old.Parts, old.CompletionConditions = 0, nil, api.ObjectWriteConditions{}
	old.Checksum = objectchecksum.Snapshot{Digest: objectchecksum.Digest{Policy: old.Checksum.Policy}}
	old.AttemptCount, old.LastErrorCode, old.RetryAt, old.UpdatedAt = 0, "", now, now
	old.recoveryFirstFailedAt = time.Time{}
	m.objectMultipartUploads[u.ID] = old
	return nil
}

func (m *MemStore) FinishObjectMultipartCompletion(ctx context.Context, u ObjectMultipartUpload, result ObjectMultipartCompletionResult) (ObjectMultipartUpload, error) {
	if !validMultipartFinalResult(u, result) {
		return ObjectMultipartUpload{}, ErrConflict
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		var zero0 ObjectMultipartUpload
		return zero0, err
	}

	old, ok := m.objectMultipartUploads[u.ID]
	b, owned := m.objectBuckets[u.BucketID]
	if !ok || !owned || m.multipartPartWriterPendingLocked(u.ID, 0) || b.AccountID != u.AccountID || b.State != "ready" || !validMultipartResultOwner(old, u) || !old.CompletionDispatched {
		return ObjectMultipartUpload{}, ErrConflict
	}
	var version ObjectVersionIdentity
	if result.ProviderVersionID != "" {
		version = m.prepareObjectVersionLocked(u.BucketID, ObjectVersionIdentity{Key: u.Key, ProviderVersionID: result.ProviderVersionID})
		old.CompletionVersionID = publicPreparedVersionID(version)
	}
	old.CompletionETag, old.CompletionRecoveryCursor = result.ETag, ""
	old.CompletionVersionsObserved = old.CompletionVersionsObserved || result.VersionsObserved || result.ProviderVersionID != "" && result.ProviderVersionID != "null"
	old.State, old.LeaseToken, old.LeaseUntil = ObjectMultipartCompleted, "", time.Time{}
	old.AttemptCount, old.LastErrorCode = 0, ""
	old.recoveryFirstFailedAt = time.Time{}
	old.UpdatedAt, old.RetryAt = m.clock().UTC(), m.clock().UTC()
	commitSettlement, err := m.prepareMultipartNodeSettlementLocked(old)
	if err != nil {
		return ObjectMultipartUpload{}, err
	}
	if err := m.publishObjectEventLocked(old.AccountID, "multipart:"+old.ID, api.ObjectEventCreated, multipartCompletionEvent(old), old.UpdatedAt); err != nil {
		return ObjectMultipartUpload{}, err
	}
	if version.ProviderVersionID != "" {
		m.commitObjectVersionLocked(old.BucketID, version)
	}
	m.objectMultipartUploads[u.ID] = old
	commitSettlement()
	m.retireMultipartMutationLocked(u.ID)
	old.Parts, old.Metadata = cloneMultipartParts(old.Parts), cloneObjectMultipartMetadata(old.Metadata)
	return cloneObjectMultipartUpload(old), nil
}

func (m *MemStore) RetryObjectMultipartCompletion(ctx context.Context, u ObjectMultipartUpload, result ObjectMultipartCompletionResult, code string, delay time.Duration) error {
	if !validMultipartRecoveryResult(result) || !validObjectMultipartRetry(code, delay) {
		return ErrConflict
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}

	old, ok := m.objectMultipartUploads[u.ID]
	if !ok || !m.ownedMultipartResultLocked(old, u) || !old.CompletionDispatched {
		return ErrConflict
	}
	old.CompletionRecoveryCursor = result.RecoveryCursor
	old.CompletionVersionsObserved = old.CompletionVersionsObserved || result.VersionsObserved
	old.deferRecovery(m.clock().UTC(), code, delay)
	m.objectMultipartUploads[u.ID] = old
	return nil
}

func (m *MemStore) RejectObjectMultipartCompletionResult(ctx context.Context, u ObjectMultipartUpload, result ObjectMultipartCompletionResult, code string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}

	old, ok := m.objectMultipartUploads[u.ID]
	if !ok || !m.ownedMultipartResultLocked(old, u) || !old.CompletionDispatched || old.State != ObjectMultipartCompletingConditional || !validMultipartCompletionFailure(code) {
		return ErrConflict
	}
	old.CompletionVersionsObserved = old.CompletionVersionsObserved || result.VersionsObserved
	old.CompletionRecoveryCursor = ""
	old.State, old.CompletionErrorCode = ObjectMultipartAborting, code
	old.LeaseToken, old.LeaseUntil = "", time.Time{}
	old.AttemptCount, old.LastErrorCode = 0, code
	old.recoveryFirstFailedAt = time.Time{}
	old.UpdatedAt, old.RetryAt = m.clock().UTC(), m.clock().UTC()
	m.objectMultipartUploads[u.ID] = old
	return nil
}

func (m *MemStore) ownedMultipartResultLocked(old, u ObjectMultipartUpload) bool {
	b, ok := m.objectBuckets[u.BucketID]
	return ok && b.AccountID == u.AccountID && b.State == "ready" && validMultipartResultOwner(old, u)
}
