package state

import (
	"context"
	"slices"
	"sort"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

var _ ObjectMultipartRecoveryStore = (*MemStore)(nil)
var _ ObjectFixedMultipartAdmissionStore = (*MemStore)(nil)

type objectMultipartRecoverySlot struct {
	token   string
	until   time.Time
	cooling bool
}

func objectMultipartLive(state string) bool {
	return state == ObjectMultipartInitiating || state == ObjectMultipartActive || ObjectMultipartIsCompleting(state) || state == ObjectMultipartAborting
}

func (m *MemStore) ReserveObjectMultipartUpload(ctx context.Context, upload ObjectMultipartUpload, limit int) (ObjectMultipartUpload, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		var zero0 ObjectMultipartUpload
		return zero0, err
	}

	return m.reserveObjectMultipartLocked(upload, limit, nil)
}

func (m *MemStore) ReserveAdmittedObjectMultipartUpload(ctx context.Context, upload ObjectMultipartUpload, limit int, policy api.ObjectStoragePolicy) (ObjectMultipartUpload, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		var zero0 ObjectMultipartUpload
		return zero0, err
	}

	return m.reserveObjectMultipartLocked(upload, limit, &policy)
}

func (m *MemStore) reserveObjectMultipartLocked(upload ObjectMultipartUpload, limit int, policy *api.ObjectStoragePolicy) (ObjectMultipartUpload, error) {
	if !validNodeSettlementEnrollment(upload.ID, upload.QueueNodeSettlement) ||
		policy == nil && (upload.Metadata.ResumeFingerprint != "" || !upload.Metadata.WriteConditions().Empty()) {
		return ObjectMultipartUpload{}, ErrConflict
	}
	if m.objectCapacityFencedForKeyLocked(upload.BucketID, upload.Key) {
		return ObjectMultipartUpload{}, ErrConflict
	}
	bucket, ok := m.objectBuckets[upload.BucketID]
	unknownSize := upload.SizeBytes == 0 && upload.PartSizeBytes == 0 && upload.PartCount == 0
	knownSize := upload.SizeBytes > 0 && upload.PartSizeBytes > 0 && upload.PartCount > 0
	if !upload.Checksum.Initial() || !upload.Protection.ValidInput() || upload.EncryptionDefaultRevision != 0 || upload.FixedAdmission || policy != nil && !validFixedMultipartLayout(upload) || !ok || bucket.AccountID != upload.AccountID || bucket.AppID != upload.AppID || bucket.State != "ready" || !m.cloneBucketAccessibleLocked(bucket) || upload.ID == "" || upload.Key == "" || !unknownSize && !knownSize || upload.SizeBytes < 0 || upload.SizeBytes > api.MaxObjectUploadBytes || upload.PartSizeBytes < 0 || upload.PartSizeBytes > api.MaxObjectSinglePutBytes || upload.PartCount < 0 || upload.PartCount > api.MaxMultipartParts || upload.ExpiresAt.IsZero() || limit < 1 || !emptyInitialMultipartResult(upload) || !upload.Encryption.ValidFor(upload.AccountID) {
		return ObjectMultipartUpload{}, ErrConflict
	}
	count := 0
	for _, old := range m.objectMultipartUploads {
		if old.BucketID != upload.BucketID || !objectMultipartLive(old.State) {
			continue
		}
		if old.Key == upload.Key {
			if old.Metadata.ResumeFingerprint != upload.Metadata.ResumeFingerprint {
				return ObjectMultipartUpload{}, ErrObjectMultipartResumeMismatch
			}
			if old.Checksum.Policy != upload.Checksum.Policy || old.SizeBytes != upload.SizeBytes || old.ContentType != upload.ContentType || !equalObjectMultipartMetadata(old.Metadata, upload.Metadata) || !sameMultipartProtectionRequest(old, upload.Protection) || !sameMultipartEncryptionRequest(old, upload.Encryption) {
				return ObjectMultipartUpload{}, ErrConflict
			}
			old.Parts = cloneMultipartParts(old.Parts)
			old.Metadata = cloneObjectMultipartMetadata(old.Metadata)
			return cloneObjectMultipartUpload(old), nil
		}
		count++
	}
	if _, exists := m.objectMultipartUploads[upload.ID]; exists || count >= limit || m.objectMutations[upload.ID].ID != "" {
		return ObjectMultipartUpload{}, ErrConflict
	}
	if _, held := m.objectWriteFences[upload.BucketID]; held {
		return ObjectMultipartUpload{}, ErrObjectBucketWriteFenced
	}
	job, err := m.nodeSettlementEnrollmentLocked(upload.ID, "multipart", bucket, upload.QueueNodeSettlement)
	if err != nil {
		return ObjectMultipartUpload{}, err
	}
	var captureErr error
	upload.Encryption, upload.EncryptionDefaultRevision, captureErr = m.captureObjectBucketDefaultLocked(upload.BucketID, upload.Encryption)
	if captureErr != nil {
		return ObjectMultipartUpload{}, captureErr
	}
	upload.Protection, captureErr = m.captureObjectWriteProtectionLocked(upload.BucketID, upload.Protection)
	if captureErr != nil {
		return ObjectMultipartUpload{}, captureErr
	}
	if policy != nil {
		if err := m.admitObjectURLLocked(upload.AccountID, upload.BucketID, upload.Key, upload.SizeBytes, true, *policy, upload.ID); err != nil {
			return ObjectMultipartUpload{}, err
		}
		if m.objectWriteAdmissions == nil {
			m.objectWriteAdmissions = map[string]objectWriteAdmission{}
		}
		all := m.objectUsage[upload.BucketID].InventoryScope == ObjectInventoryAllVersions
		m.objectWriteAdmissions[upload.ID] = objectWriteAdmission{BucketID: upload.BucketID, KeyHash: objectKeyHash(upload.Key), MultipartID: upload.ID, NativeVersion: all, NativeBytes: nativeGrantBytes(all, upload.SizeBytes)}
		upload.FixedAdmission = true
	}
	now := m.clock().UTC()
	upload.State, upload.CreatedAt, upload.UpdatedAt, upload.RetryAt = ObjectMultipartInitiating, now, now, now
	upload.QueueNodeSettlement = false
	upload.Parts = []api.ObjectMultipartCompletedPart{}
	upload.Metadata = cloneObjectMultipartMetadata(upload.Metadata)
	if m.objectMultipartUploads == nil {
		m.objectMultipartUploads = map[string]ObjectMultipartUpload{}
	}
	m.putObjectMutationLocked(ObjectBucketMutation{ID: upload.ID, MultipartUploadID: upload.ID, Bucket: bucket, Kind: ObjectBucketMutationRequest, CreatedAt: now})
	m.enrollObjectNodeSettlementLocked(job)
	m.objectMultipartUploads[upload.ID] = cloneObjectMultipartUpload(upload)
	if m.objectMultipartInitiations == nil {
		m.objectMultipartInitiations = map[string]ObjectMultipartInitiation{}
	}
	m.objectMultipartInitiations[upload.ID] = ObjectMultipartInitiation{}
	return cloneObjectMultipartUpload(upload), nil
}

func (m *MemStore) ListObjectMultipartUploads(ctx context.Context, account, app, bucket string, limit int32, cursor string) ([]ObjectMultipartUpload, string, error) {
	if limit < 1 || limit > 100 {
		return nil, "", ErrConflict
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		var zero0 []ObjectMultipartUpload
		var zero1 string
		return zero0, zero1, err
	}

	rows := make([]ObjectMultipartUpload, 0)
	for _, upload := range m.objectMultipartUploads {
		if upload.AccountID != account || upload.AppID != app || upload.BucketID != bucket || cursor != "" && upload.ID <= cursor {
			continue
		}
		upload.Parts = cloneMultipartParts(upload.Parts)
		upload.Metadata = cloneObjectMultipartMetadata(upload.Metadata)
		rows = append(rows, cloneObjectMultipartUpload(upload))
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	next := ""
	if len(rows) > int(limit) {
		rows = rows[:limit]
		next = rows[len(rows)-1].ID
	}
	return rows, next, nil
}

func (m *MemStore) GetObjectMultipartUpload(ctx context.Context, account, app, bucket, id string) (ObjectMultipartUpload, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		var zero0 ObjectMultipartUpload
		return zero0, err
	}

	upload, ok := m.objectMultipartUploads[id]
	if !ok || upload.AccountID != account || upload.AppID != app || upload.BucketID != bucket {
		return ObjectMultipartUpload{}, ErrNotFound
	}
	upload.Parts = cloneMultipartParts(upload.Parts)
	upload.Metadata = cloneObjectMultipartMetadata(upload.Metadata)
	return cloneObjectMultipartUpload(upload), nil
}

func (m *MemStore) ClaimObjectMultipartUpload(ctx context.Context, account, app, bucket, id, token, operation string, parts []api.ObjectMultipartCompletedPart, recovery bool) (ObjectMultipartUpload, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		var zero0 ObjectMultipartUpload
		return zero0, err
	}

	return m.claimObjectMultipartLocked(account, app, bucket, id, token, operation, parts, recovery, api.ObjectWriteConditions{})
}

func (m *MemStore) claimObjectMultipartLocked(account, app, bucket, id, token, operation string, parts []api.ObjectMultipartCompletedPart, recovery bool, conditions api.ObjectWriteConditions) (ObjectMultipartUpload, error) {
	upload, ok := m.objectMultipartUploads[id]
	now := m.clock()
	if !ok || upload.AccountID != account || upload.AppID != app || upload.BucketID != bucket {
		return ObjectMultipartUpload{}, ErrNotFound
	}
	if token == "" || (!upload.Encryption.Empty() || !upload.Protection.Empty()) && len(token) > api.MaxObjectEncryptionLeaseTokenBytes || !validObjectMultipartOperation(operation) || upload.LeaseUntil.After(now) || upload.State == operation && upload.RetryAt.After(now) {
		return ObjectMultipartUpload{}, ErrConflict
	}
	if recovery && upload.State != operation && (upload.State != ObjectMultipartActive || operation != ObjectMultipartAborting) {
		return ObjectMultipartUpload{}, ErrConflict
	}
	oldState := upload.State
	switch operation {
	case ObjectMultipartInitiating:
		if oldState != ObjectMultipartInitiating || upload.ProviderUploadID != "" {
			return ObjectMultipartUpload{}, ErrConflict
		}
	case ObjectMultipartCompleting, ObjectMultipartCompletingConditional:
		if m.multipartTransfersPendingLocked(id) {
			return ObjectMultipartUpload{}, ErrConflict
		}
		if oldState != ObjectMultipartActive && oldState != operation || oldState == ObjectMultipartActive && !upload.ExpiresAt.After(now) {
			return ObjectMultipartUpload{}, ErrConflict
		}
		if oldState == ObjectMultipartActive {
			bound := upload.Metadata.WriteConditions()
			if !conditions.Valid() || operation != multipartCompletionOperation(conditions) ||
				upload.PartCount != 0 && conditions != bound {
				return ObjectMultipartUpload{}, ErrConflict
			}
			upload.CompletionConditions = conditions
			if len(parts) == 0 {
				return ObjectMultipartUpload{}, ErrConflict
			}
			upload.Parts = cloneMultipartParts(parts)
		} else if len(parts) != 0 && !slices.Equal(upload.Parts, parts) {
			return ObjectMultipartUpload{}, ErrConflict
		}
	case ObjectMultipartAborting:
		if oldState != ObjectMultipartActive && oldState != ObjectMultipartAborting || upload.ProviderUploadID == "" {
			return ObjectMultipartUpload{}, ErrConflict
		}
	}
	if oldState != operation {
		upload.AttemptCount, upload.LastErrorCode = 0, ""
		upload.recoveryFirstFailedAt = time.Time{}
	}
	if upload.AttemptCount < 30 {
		upload.AttemptCount++
	}
	upload.State, upload.LeaseToken = operation, token
	upload.UpdatedAt, upload.RetryAt = now.UTC(), now.UTC()
	upload.LeaseUntil = now.Add(ObjectMultipartLeaseDuration)
	m.objectMultipartUploads[id] = upload
	upload.Parts = cloneMultipartParts(upload.Parts)
	upload.Metadata = cloneObjectMultipartMetadata(upload.Metadata)
	return cloneObjectMultipartUpload(upload), nil
}

func (m *MemStore) ActivateObjectMultipartUpload(ctx context.Context, id, token, providerID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}

	upload, ok := m.objectMultipartUploads[id]
	if !ok || upload.State != ObjectMultipartInitiating || token == "" || upload.LeaseToken != token || providerID == "" {
		return ErrConflict
	}
	if d := m.objectMultipartInitiations[id]; d.Dispatched && d.DispatchToken != "" && (d.ProviderUploadID != providerID || !upload.LeaseUntil.After(m.clock())) {
		return ErrConflict
	}
	upload.State, upload.ProviderUploadID = ObjectMultipartActive, providerID
	upload.LeaseToken, upload.LeaseUntil = "", time.Time{}
	upload.AttemptCount, upload.LastErrorCode = 0, ""
	upload.recoveryFirstFailedAt = time.Time{}
	upload.UpdatedAt, upload.RetryAt = m.clock().UTC(), m.clock().UTC()
	m.objectMultipartUploads[id] = upload
	return nil
}

func (m *MemStore) SetObjectMultipartUploadSize(ctx context.Context, id, token string, size int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}

	upload, ok := m.objectMultipartUploads[id]
	if !ok || !ObjectMultipartIsCompleting(upload.State) || upload.LeaseToken != token || size < 1 || size > api.MaxObjectUploadBytes || upload.FixedAdmission && size != upload.SizeBytes {
		return ErrConflict
	}
	upload.SizeBytes = size
	upload.UpdatedAt = m.clock().UTC()
	m.objectMultipartUploads[id] = upload
	return nil
}

func (m *MemStore) FinishObjectMultipartUpload(ctx context.Context, id, token, next string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}

	upload, ok := m.objectMultipartUploads[id]
	valid := ObjectMultipartIsCompleting(upload.State) && next == ObjectMultipartCompleted
	if _, enrolled := m.objectNodeSettlements[id]; enrolled {
		return ErrConflict // Enrolled writes require the verified result owner.
	}
	if !ok || token == "" || upload.LeaseToken != token || !valid || m.multipartPartWriterPendingLocked(id, 0) || next == ObjectMultipartCompleted && (upload.CompletionDispatched || !upload.Checksum.Empty() || !upload.Encryption.Empty() || !upload.Protection.Empty()) {
		return ErrConflict
	}
	upload.State, upload.LeaseToken, upload.LeaseUntil = next, "", time.Time{}
	upload.AttemptCount, upload.LastErrorCode = 0, ""
	upload.recoveryFirstFailedAt = time.Time{}
	upload.UpdatedAt, upload.RetryAt = m.clock().UTC(), m.clock().UTC()
	m.objectMultipartUploads[id] = upload
	m.retireMultipartMutationLocked(id)
	return nil
}

func (m *MemStore) RetryObjectMultipartUpload(ctx context.Context, id, token, code string, delay time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}

	upload, ok := m.objectMultipartUploads[id]
	if !ok || token == "" || upload.LeaseToken != token || !validObjectMultipartOperation(upload.State) || !validObjectMultipartRetry(code, delay) {
		return ErrConflict
	}
	upload.deferRecovery(m.clock().UTC(), code, delay)
	m.objectMultipartUploads[id] = upload
	return nil
}

func (m *MemStore) DueObjectMultipartUploads(ctx context.Context, limit int32) ([]ObjectMultipartUpload, error) {
	if limit < 1 || limit > 100 {
		return nil, ErrConflict
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		var zero0 []ObjectMultipartUpload
		return zero0, err
	}

	now := m.clock()
	rows := make([]ObjectMultipartUpload, 0)
	for _, upload := range m.objectMultipartUploads {
		if objectMultipartRecoveryDue(upload, now, false) {
			rows = append(rows, cloneObjectMultipartUpload(upload))
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		return objectMultipartRecoveryEarlier(rows[i], rows[j])
	})
	if len(rows) > int(limit) {
		rows = rows[:limit]
	}
	return rows, nil
}

func objectMultipartRecoveryDue(upload ObjectMultipartUpload, now time.Time, pauseInitiation bool) bool {
	if pauseInitiation && upload.State == ObjectMultipartInitiating && upload.ExpiresAt.After(now) {
		return false
	}
	dueOperation := upload.State == ObjectMultipartInitiating || ObjectMultipartIsCompleting(upload.State) || upload.State == ObjectMultipartAborting
	return (dueOperation && !upload.RetryAt.After(now) || upload.State == ObjectMultipartActive && !upload.ExpiresAt.After(now)) && !upload.LeaseUntil.After(now)
}

func objectMultipartRecoveryEarlier(a, b ObjectMultipartUpload) bool {
	return a.RetryAt.Before(b.RetryAt) || a.RetryAt.Equal(b.RetryAt) && a.ID < b.ID
}

func (m *MemStore) NextObjectMultipartRecovery(ctx context.Context, excludedBackends, skippedUploads []string, pauseInitiation bool) (ObjectMultipartRecoveryCandidate, error) {
	if err := ctx.Err(); err != nil {
		return ObjectMultipartRecoveryCandidate{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return ObjectMultipartRecoveryCandidate{}, err
	}
	now := m.clock()
	var next ObjectMultipartRecoveryCandidate
	for _, upload := range m.objectMultipartUploads {
		if !objectMultipartRecoveryDue(upload, now, pauseInitiation) || slices.Contains(skippedUploads, upload.ID) {
			continue
		}
		bucket, ok := m.objectBuckets[upload.BucketID]
		if !ok || slices.Contains(excludedBackends, bucket.BackendID) || m.objectMultipartRecoverySlots[bucket.BackendID].until.After(now) {
			continue
		}
		if next.Upload.ID == "" || objectMultipartRecoveryEarlier(upload, next.Upload) {
			next = ObjectMultipartRecoveryCandidate{Upload: upload, BackendID: bucket.BackendID}
		}
	}
	if next.Upload.ID == "" {
		return ObjectMultipartRecoveryCandidate{}, ErrNotFound
	}
	next.Upload = cloneObjectMultipartUpload(next.Upload)
	return next, nil
}

func (m *MemStore) ClaimObjectMultipartRecovery(ctx context.Context, candidate ObjectMultipartRecoveryCandidate, token string) (ObjectMultipartUpload, error) {
	if err := ctx.Err(); err != nil {
		return ObjectMultipartUpload{}, err
	}
	if candidate.BackendID == "" || token == "" || len(token) > 128 {
		return ObjectMultipartUpload{}, ErrConflict
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return ObjectMultipartUpload{}, err
	}
	u := candidate.Upload
	bucket, ok := m.objectBuckets[u.BucketID]
	if !ok || bucket.BackendID != candidate.BackendID {
		return ObjectMultipartUpload{}, ErrConflict
	}
	if m.objectMultipartRecoverySlots[bucket.BackendID].until.After(m.clock()) {
		return ObjectMultipartUpload{}, ErrObjectMultipartBackendBusy
	}
	claimed, err := m.claimObjectMultipartLocked(u.AccountID, u.AppID, u.BucketID, u.ID, token, candidate.operation(), u.Parts, true, api.ObjectWriteConditions{})
	if err != nil {
		return ObjectMultipartUpload{}, err
	}
	if m.objectMultipartRecoverySlots == nil {
		m.objectMultipartRecoverySlots = make(map[string]objectMultipartRecoverySlot)
	}
	m.objectMultipartRecoverySlots[bucket.BackendID] = objectMultipartRecoverySlot{token: token, until: claimed.LeaseUntil}
	return claimed, nil
}

func (m *MemStore) ReleaseObjectMultipartRecoverySlot(ctx context.Context, backendID, token string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}
	if slot, ok := m.objectMultipartRecoverySlots[backendID]; ok && slot.token == token {
		delete(m.objectMultipartRecoverySlots, backendID)
	}
	return nil
}

func (m *MemStore) DeferObjectMultipartRecoverySlot(ctx context.Context, backendID, token string, delay time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !validMultipartRecoveryCooldown(delay) {
		return ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}
	slot, ok := m.objectMultipartRecoverySlots[backendID]
	now := m.clock()
	if !ok || slot.token != token || !slot.until.After(now) {
		return ErrConflict
	}
	m.objectMultipartRecoverySlots[backendID] = objectMultipartRecoverySlot{token: uuid.NewString(), until: now.Add(delay), cooling: true}
	return nil
}

func (m *MemStore) OldestDueObjectMultipartRecovery(ctx context.Context, pauseInitiation bool) (time.Time, error) {
	backlog, err := m.ObjectMultipartRecoveryBacklog(ctx, pauseInitiation)
	return backlog.OldestDueAt(), err
}

func (m *MemStore) ObjectMultipartRecoveryBacklog(ctx context.Context, pauseInitiation bool) (ObjectMultipartRecoveryBacklog, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return nil, err
	}
	now := m.clock()
	backlog := make(ObjectMultipartRecoveryBacklog)
	for _, upload := range m.objectMultipartUploads {
		due := objectMultipartRecoveryDue(upload, now, pauseInitiation)
		failed := validObjectMultipartOperation(upload.State) && !upload.recoveryFirstFailedAt.IsZero()
		if !due && !failed {
			continue
		}
		backendID := m.objectBuckets[upload.BucketID].BackendID
		stats := backlog[backendID]
		if due {
			at := upload.RetryAt
			if upload.State == ObjectMultipartActive {
				at = upload.ExpiresAt
			}
			at = maxTime(at, upload.LeaseUntil)
			stats.DueUploads++
			if stats.OldestDueAt.IsZero() || at.Before(stats.OldestDueAt) {
				stats.OldestDueAt = at
			}
		}
		if failed {
			failure := ObjectMultipartRecoveryFailure{FirstFailedAt: upload.recoveryFirstFailedAt, Operation: upload.State, ErrorCode: upload.LastErrorCode}
			if failure.earlierThan(stats.OldestFailure) {
				stats.OldestFailure = failure
			}
		}
		backlog[backendID] = stats
	}
	for backendID, slot := range m.objectMultipartRecoverySlots {
		if slot.until.After(now) && !slot.cooling {
			stats := backlog[backendID]
			stats.SlotBusy = true
			backlog[backendID] = stats
		}
	}
	return backlog, nil
}
