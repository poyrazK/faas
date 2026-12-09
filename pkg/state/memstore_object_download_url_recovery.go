package state

import (
	"bytes"
	"context"
	"time"
)

type memDownloadBatchID struct {
	bucket string
	hash   [32]byte
}

type memDownloadBatchReceipt struct {
	fingerprint [32]byte
	grants      []string
	sealed      [][]byte
	expires     time.Time
}

func (m *MemStore) RecoverObjectDownloadURLBatch(ctx context.Context, key ObjectDownloadBatchKey) ([][]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return nil, err
	}
	return m.recoverObjectDownloadURLBatchLocked(key, m.clock())
}

func (m *MemStore) recoverObjectDownloadURLBatchLocked(key ObjectDownloadBatchKey, now time.Time) ([][]byte, error) {
	b, ok := m.objectBuckets[key.BucketID]
	if !ok || b.AccountID != key.AccountID || b.State != "ready" {
		return nil, nil
	}
	id := memDownloadBatchID{key.BucketID, key.ID}
	if _, released := m.objectDownloadBatchReleases[id]; released {
		return nil, ErrObjectDownloadBatchGone
	}
	receipt, ok := m.objectDownloadBatchReceipts[id]
	if !ok {
		return nil, nil
	}
	if receipt.fingerprint != key.Fingerprint {
		return nil, ErrObjectDownloadBatchChanged
	}
	if !now.Before(receipt.expires) || len(receipt.sealed) != len(receipt.grants) {
		return nil, ErrObjectDownloadBatchGone
	}
	for _, id := range receipt.grants {
		c, ok := m.objectS3Credentials[id]
		if !ok || c.URL == nil || !c.URL.SingleUseDownload || !m.objectURLCredentialLiveLocked(c) || !m.objectCredentialLiveLocked(c, b) {
			return nil, ErrObjectDownloadBatchGone
		}
	}
	return cloneObjectDownloadBatchCiphertext(receipt.sealed), nil
}

func (m *MemStore) saveObjectDownloadBatchReceiptLocked(key ObjectDownloadBatchKey, batch []ObjectS3Credential, sealed [][]byte) {
	if m.objectDownloadBatchReceipts == nil {
		m.objectDownloadBatchReceipts = make(map[memDownloadBatchID]memDownloadBatchReceipt)
	}
	receipt := memDownloadBatchReceipt{
		fingerprint: key.Fingerprint, expires: objectDownloadBatchExpiry(batch),
		sealed: cloneObjectDownloadBatchCiphertext(sealed), grants: make([]string, len(batch)),
	}
	for i, c := range batch {
		receipt.grants[i] = c.ID
	}
	m.objectDownloadBatchReceipts[memDownloadBatchID{key.BucketID, key.ID}] = receipt
}

func cloneObjectDownloadBatchCiphertext(parts [][]byte) [][]byte {
	out := make([][]byte, len(parts))
	for i, part := range parts {
		out[i] = bytes.Clone(part)
	}
	return out
}

func (m *MemStore) PruneObjectDownloadBatchReceipts(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	now := m.clock()
	for id, receipt := range m.objectDownloadBatchReceipts {
		if _, ok := m.objectBuckets[id.bucket]; !ok || !now.Before(receipt.expires.Add(15*time.Minute)) {
			delete(m.objectDownloadBatchReceipts, id)
		} else if !now.Before(receipt.expires) && receipt.sealed != nil {
			receipt.sealed = nil
			m.objectDownloadBatchReceipts[id] = receipt
		}
	}
	for id, expires := range m.objectDownloadBatchReleases {
		if _, ok := m.objectBuckets[id.bucket]; !ok || !now.Before(expires) {
			delete(m.objectDownloadBatchReleases, id)
		}
	}
	return nil
}
