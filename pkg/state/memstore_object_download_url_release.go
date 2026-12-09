package state

import (
	"context"
	"time"
)

func (m *MemStore) ReleaseObjectDownloadURLBatch(ctx context.Context, id ObjectDownloadBatchID) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	b, ok := m.objectBuckets[id.BucketID]
	if !ok || b.AccountID != id.AccountID || b.State != "ready" || !m.cloneBucketAccessibleLocked(b) {
		return 0, ErrNotFound
	}

	now := m.clock()
	key := memDownloadBatchID{id.BucketID, id.ID}
	if _, released := m.objectDownloadBatchReleases[key]; released {
		return 0, nil
	}
	if m.objectDownloadBatchReleases == nil {
		m.objectDownloadBatchReleases = make(map[memDownloadBatchID]time.Time)
	}
	m.objectDownloadBatchReleases[key] = now.Add(15 * time.Minute)

	receipt, ok := m.objectDownloadBatchReceipts[key]
	if !ok {
		return 0, nil
	}
	receipt.sealed = nil
	m.objectDownloadBatchReceipts[key] = receipt
	var freed int64
	for _, grant := range receipt.grants {
		c, ok := m.objectS3Credentials[grant]
		if ok && c.BucketID == b.ID && c.AccountID == b.AccountID && c.Status == ObjectS3CredentialStatusActive &&
			c.URL != nil && c.URL.SingleUseDownload && c.URL.downloadClaimUntil.IsZero() && c.URL.ExpiresAt.After(now) {
			delete(m.objectS3Credentials, grant)
			freed++
		}
	}
	return freed, nil
}
