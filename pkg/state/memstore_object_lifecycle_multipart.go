package state

import (
	"context"
	"sort"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func (m *MemStore) lifecycleMultipartUploadsLocked(j ObjectLifecycleScan) []ObjectMultipartUpload {
	rows := []ObjectMultipartUpload{}
	for _, u := range m.objectMultipartUploads {
		if lifecycleMultipartCandidate(j, u) {
			u.Parts, u.Metadata = cloneMultipartParts(u.Parts), cloneObjectMultipartMetadata(u.Metadata)
			rows = append(rows, cloneObjectMultipartUpload(u))
		}
	}
	sort.Slice(rows, func(i, k int) bool { return rows[i].ID < rows[k].ID })
	if len(rows) > int(api.ObjectLifecycleMultipartPageSize) {
		rows = rows[:api.ObjectLifecycleMultipartPageSize]
	}
	return rows
}

func (m *MemStore) ListObjectLifecycleMultipartPreview(ctx context.Context, b ObjectBucket, asOf time.Time) ([]ObjectLifecycleMultipartPreviewCandidate, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return nil, false, err
	}
	rows := []ObjectLifecycleMultipartPreviewCandidate{}
	for _, u := range m.objectMultipartUploads {
		if lifecycleMultipartOwnedActive(u, b.AccountID, b.AppID, b.ID, asOf) {
			rows = append(rows, ObjectLifecycleMultipartPreviewCandidate{ID: u.ID, Key: u.Key, CreatedAt: u.CreatedAt, LeaseUntil: u.LeaseUntil})
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	limit := int(api.ObjectLifecycleMultipartPageSize)
	partial := len(rows) > limit
	if partial {
		rows = rows[:limit]
	}
	for i := range rows {
		u := m.objectMultipartUploads[rows[i].ID]
		rows[i].PartsBusy = u.PartURLUnsafeUntil.After(asOf) || m.multipartTransfersPendingLocked(u.ID)
		rows[i].ReservedPartBytes = m.trackedMultipartPartBytesLocked(u.ID)
	}
	return rows, partial, nil
}

func (m *MemStore) trackedMultipartPartBytesLocked(id string) int64 {
	var bytes int64
	for part, transfer := range m.objectMultipartTransfers[id] {
		if transfer.tracked {
			bytes += m.objectMultipartPartGrants[id][part]
		}
	}
	return bytes
}

func (m *MemStore) ListObjectLifecycleMultipartUploads(ctx context.Context, id, token string) ([]ObjectMultipartUpload, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		var zero0 []ObjectMultipartUpload
		return zero0, err
	}

	j, ok := m.objectLifecycleScans[id]
	if !ok {
		return nil, ErrNotFound
	}
	p, err := m.ownedLifecyclePolicyLocked(j.AccountID, j.AppID, j.BucketID)
	if err != nil || p.Revision != j.Revision || j.Phase != "multipart" || !validLifecycleScanLease(j, token, m.clock()) {
		return nil, ErrConflict
	}
	return m.lifecycleMultipartUploadsLocked(j), nil
}

// Admission and its checkpoint share the same mutex. The provider is called
// later by multipart recovery; reservation bytes are unchanged here.
func (m *MemStore) CheckpointObjectLifecycleMultipartUpload(ctx context.Context, id, token string, expected ObjectMultipartUpload) (ObjectLifecycleScan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		var zero0 ObjectLifecycleScan
		return zero0, err
	}

	var next ObjectMultipartUpload
	j, err := m.mutateLifecycleScanLocked(id, func(j ObjectLifecycleScan) (ObjectLifecycleScan, error) {
		now := m.clock()
		if j.Phase != "multipart" || !validLifecycleScanLease(j, token, now) {
			return j, ErrConflict
		}
		rows := m.lifecycleMultipartUploadsLocked(j)
		if expected.ID == "" {
			if len(rows) != 0 {
				return j, ErrConflict
			}
			j.State, j.FinishedAt, j.UpdatedAt, j.RetryAt = "completed", &now, now, now
			j.Token, j.LeaseUntil = "", time.Time{}
			return j, nil
		}
		if len(rows) != 0 && rows[0].ID < expected.ID {
			return j, ErrConflict
		}
		old, ok := m.objectMultipartUploads[expected.ID]
		if !ok {
			return j, ErrNotFound
		}
		var e error
		j, next, e = checkpointLifecycleMultipart(j, token, old, expected, now)
		return j, e
	})
	if err == nil {
		if next.ID != "" {
			m.objectMultipartUploads[next.ID] = next
		}
		if j.State == "completed" {
			p := m.objectLifecyclePolicies[j.BucketID]
			p.NextScanAt = m.clock().Add(api.ObjectLifecycleSweepInterval)
			m.objectLifecyclePolicies[j.BucketID] = p
		}
	}
	return j, err
}
