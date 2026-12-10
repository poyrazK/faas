package state

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

var _ ObjectMultipartCapacityStore = (*MemStore)(nil)

func (m *MemStore) AdmitObjectMultipartPart(ctx context.Context, account, bucket, id string, part int32, size, maxObject int64, p api.ObjectStoragePolicy) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}

	return m.admitMultipartPartLocked(account, bucket, id, "", part, size, maxObject, p)
}

func (m *MemStore) admitMultipartPartLocked(account, bucket, id, token string, part int32, size, maxObject int64, p api.ObjectStoragePolicy) error {
	now := m.clock().UTC()
	if _, held := m.objectWriteFences[bucket]; held && token != "" {
		return ErrObjectBucketWriteFenced
	}
	if !validMultipartCapacityUpload(m.objectMultipartUploads[id], account, bucket, false, now) || part < 1 || part > api.MaxMultipartParts || size < 1 || size > api.MaxObjectSinglePutBytes || maxObject < 1 || maxObject > api.MaxObjectUploadBytes {
		return ErrConflict
	}
	transfer, exists := m.objectMultipartTransfers[id][part]
	_, reused := m.objectMultipartPartWriters[multipartPartWriterKey{id, part, token}]
	if token != "" && (reused || m.multipartPartWriterPendingLocked(id, part) || transfer.token != "" && transfer.unsafeUntil.After(now)) {
		return ErrConflict
	}
	old := m.objectMultipartPartGrants[id][part]
	delta := max(int64(0), size-old)
	var total int64
	for _, v := range m.objectMultipartPartGrants[id] {
		total = boundedObjectAdd(total, v)
	}
	if total > maxObject-delta {
		return ErrObjectCapacity
	}
	if _, _, err := checkObjectAdmission(m.objectUsageLocked(m.objectBillingSubjectLocked(m.objectBuckets[bucket]), now), bucket, delta, 0, true, true, p, now); err != nil {
		return err
	}
	if m.objectMultipartPartGrants == nil {
		m.objectMultipartPartGrants = map[string]map[int32]int64{}
	}
	if m.objectMultipartPartGrants[id] == nil {
		m.objectMultipartPartGrants[id] = map[int32]int64{}
	}
	m.objectMultipartPartGrants[id][part] = max(old, size)
	if m.objectMultipartTransfers == nil {
		m.objectMultipartTransfers = map[string]map[int32]multipartPartTransfer{}
	}
	if m.objectMultipartTransfers[id] == nil {
		m.objectMultipartTransfers[id] = map[int32]multipartPartTransfer{}
	}
	if token != "" {
		transfer.token, transfer.unsafeUntil = token, now.Add(multipartTransferWindow())
		transfer.copySource = ObjectMultipartCopySource{}
		if !exists && old == 0 {
			transfer.tracked = true
		}
	} else {
		transfer.tracked = false
	}
	m.objectMultipartTransfers[id][part] = transfer
	if token != "" {
		m.reserveMultipartPartWriterLocked(id, part, token)
	}
	upload := m.objectMultipartUploads[id]
	upload.PartRevision++
	upload.UpdatedAt = now
	m.objectMultipartUploads[id] = upload
	m.authorizeMultipartLocked(bucket, now)
	return nil
}

func (m *MemStore) authorizeMultipartLocked(bucket string, now time.Time) {
	if m.objectAuthorizations == nil {
		m.objectAuthorizations = map[string]int64{}
	}
	m.objectAuthorizations[m.objectBillingSubjectLocked(m.objectBuckets[bucket])+ObjectStoragePeriod(now).String()]++
}

func (m *MemStore) AdmitObjectMultipartCompletion(ctx context.Context, account, bucket, id, key string, size int64, p api.ObjectStoragePolicy) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}

	return m.admitMultipartCompletionLocked(account, bucket, id, key, size, p, "", "")
}

func (m *MemStore) admitMultipartCompletionLocked(account, bucket, id, key string, size int64, p api.ObjectStoragePolicy, writeID, holdLease string) error {
	now := m.clock().UTC()
	upload := m.objectMultipartUploads[id]
	if m.objectWriteKeyFencedLocked(bucket, key, id) || !validMultipartCapacityUpload(upload, account, bucket, true, now) || upload.Key != key || size < 1 || size > api.MaxObjectUploadBytes {
		return ErrConflict
	}
	if upload.FixedAdmission {
		if size != upload.SizeBytes || m.objectWriteAdmissions[id].MultipartID != id {
			return ErrConflict
		}
		return nil
	}
	var reserved int64
	for _, v := range m.objectMultipartPartGrants[id] {
		reserved = boundedObjectAdd(reserved, v)
	}
	snapshot := withoutMultipartReservation(m.objectUsageLocked(m.objectBillingSubjectLocked(m.objectBuckets[bucket]), now), bucket, reserved)
	hash := objectKeyHash(key)
	old, exists := m.objectGrants[bucket][hash]
	all := versionAdmissionMode(snapshot, bucket)
	if m.versionAccountingStatusLocked(bucket).VersionsObserved && !all || all && writeID == "" {
		return ErrConflict
	}
	if all {
		old = 0
		exists = false
	}
	delta, keys, err := checkObjectAdmission(snapshot, bucket, size, old, exists, true, p, now)
	if err != nil {
		return err
	}
	if !all && holdLease == "" {
		m.commitMultipartKeyGrantLocked(bucket, hash, writeID, size)
	}
	if writeID != "" {
		if m.objectWriteAdmissions == nil {
			m.objectWriteAdmissions = map[string]objectWriteAdmission{}
		}
		write := objectWriteAdmission{BucketID: bucket, KeyHash: hash, MultipartID: id, NativeVersion: all, NativeBytes: nativeGrantBytes(all, size)}
		if holdLease != "" {
			write.MultipartHold = multipartCompletionHold{Lease: holdLease, Bytes: delta, Keys: keys}
		}
		m.objectWriteAdmissions[writeID] = write
	}
	u := m.objectUsage[bucket]
	u.GrantedBytes += delta
	u.GrantedKeys += keys
	m.objectUsage[bucket] = u
	m.authorizeMultipartLocked(bucket, now)
	return nil
}

func (m *MemStore) commitMultipartKeyGrantLocked(bucket, hash, writeID string, size int64) {
	if m.objectGrants == nil {
		m.objectGrants = map[string]map[string]int64{}
	}
	if m.objectGrants[bucket] == nil {
		m.objectGrants[bucket] = map[string]int64{}
	}
	old, exists := m.objectGrants[bucket][hash]
	m.objectGrants[bucket][hash] = max(old, size)
	m.trackObjectGrantLocked(bucket, hash, writeID, !exists)
}

func (m *MemStore) ListObjectS3MultipartUploads(ctx context.Context, account, app, bucket, prefix, keyMarker, uploadMarker string, limit int32) ([]ObjectMultipartUpload, error) {
	if limit < 1 || limit > api.MaxObjectS3ListItems+1 {
		return nil, ErrConflict
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		var zero0 []ObjectMultipartUpload
		return zero0, err
	}

	out := []ObjectMultipartUpload{}
	for _, u := range m.objectMultipartUploads {
		if u.AccountID != account || u.AppID != app || u.BucketID != bucket || u.PartCount != 0 || u.State == ObjectMultipartInitiating || !objectMultipartLive(u.State) || !strings.HasPrefix(u.Key, prefix) {
			continue
		}
		if keyMarker != "" && (u.Key < keyMarker || u.Key == keyMarker && (uploadMarker == "" || u.ID <= uploadMarker)) {
			continue
		}
		u.Parts = cloneMultipartParts(u.Parts)
		u.Metadata = cloneObjectMultipartMetadata(u.Metadata)
		out = append(out, cloneObjectMultipartUpload(u))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Key < out[j].Key || out[i].Key == out[j].Key && out[i].ID < out[j].ID
	})
	if len(out) > int(limit) {
		out = out[:limit]
	}
	return out, nil
}
