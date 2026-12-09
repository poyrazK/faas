package state

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
)

func (m *MemStore) IssueObjectDownloadURLBatch(ctx context.Context, batch []ObjectS3Credential, p api.ObjectStoragePolicy) (int, error) {
	result, err := m.issueObjectDownloadURLBatch(ctx, batch, p, nil)
	return result.count, err
}

func (m *MemStore) IssueRecoverableObjectDownloadURLBatch(ctx context.Context, key ObjectDownloadBatchKey, batch []ObjectS3Credential, sealed [][]byte, p api.ObjectStoragePolicy) ([][]byte, error) {
	result, err := m.issueObjectDownloadURLBatch(ctx, batch, p, &objectDownloadBatchRecovery{key: key, parts: sealed})
	return result.sealed, err
}

func (m *MemStore) issueObjectDownloadURLBatch(ctx context.Context, batch []ObjectS3Credential, p api.ObjectStoragePolicy, recovery *objectDownloadBatchRecovery) (objectDownloadBatchAdmission, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return objectDownloadBatchAdmission{}, err
	}
	now := m.clock()
	if err := validateObjectDownloadURLBatch(batch, now); err != nil {
		return objectDownloadBatchAdmission{}, err
	}
	if recovery != nil && !recovery.valid(batch) {
		return objectDownloadBatchAdmission{}, ErrInvalidArgument
	}
	first := batch[0]
	if !m.objectURLCredentialLiveLocked(first) {
		return objectDownloadBatchAdmission{}, ErrConflict
	}

	if recovery != nil {
		sealed, err := m.recoverObjectDownloadURLBatchLocked(recovery.key, now)
		if err != nil || sealed != nil {
			return objectDownloadBatchAdmission{sealed: sealed}, err
		}
	}

	candidateKeys := make(map[string]bool, len(batch))
	for _, c := range batch {
		candidateKeys[c.AccessKeyID] = false
	}
	var active int64
	var expired []string
	for id, c := range m.objectS3Credentials {
		if _, ok := candidateKeys[c.AccessKeyID]; ok {
			candidateKeys[c.AccessKeyID] = true
		}
		if c.BucketID != first.BucketID || c.URL == nil {
			continue
		}
		slotUntil := c.URL.slotUntil()
		if c.Status == ObjectS3CredentialStatusActive && slotUntil.After(now) {
			active++
		}
		if !c.URL.ExpiresAt.After(now) && !slotUntil.After(now) &&
			(c.URL.ReceiptID == "" || m.objectUploadCompletions[c.URL.ReceiptID].WritePhase == ObjectUploadSettled) {
			expired = append(expired, id)
		}
	}
	subject := m.objectBillingSubjectLocked(m.objectBuckets[first.BucketID])
	usage := m.objectUsageLocked(subject, now)
	n, err := objectDownloadURLBatchCount(usage, first.BucketID, active, len(batch), p, now)
	if err != nil {
		return objectDownloadBatchAdmission{}, err
	}
	prepared := make([]ObjectS3Credential, 0, n)
	for _, c := range batch[:n] {
		if _, exists := m.objectS3Credentials[c.ID]; exists || candidateKeys[c.AccessKeyID] {
			return objectDownloadBatchAdmission{}, ErrConflict
		}
		c, err = m.prepareObjectIssuerLocked(ctx, c)
		if err != nil {
			return objectDownloadBatchAdmission{}, err
		}
		c.CreatedAt = now.UTC()
		prepared = append(prepared, cloneObjectS3Credential(c))
	}
	if err := ctx.Err(); err != nil {
		return objectDownloadBatchAdmission{}, err
	}
	for _, id := range expired {
		delete(m.objectS3Credentials, id)
	}
	for _, c := range prepared {
		m.objectS3Credentials[c.ID] = c
	}
	if m.objectAuthorizations == nil {
		m.objectAuthorizations = make(map[string]int64)
	}
	m.objectAuthorizations[subject+ObjectStoragePeriod(now).String()] += int64(n)
	result := objectDownloadBatchAdmission{count: n}
	if recovery != nil {
		result.sealed = recovery.parts[:n]
		m.saveObjectDownloadBatchReceiptLocked(recovery.key, prepared, result.sealed)
	}
	return result, nil
}
