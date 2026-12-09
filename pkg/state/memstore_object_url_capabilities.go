package state

import (
	"context"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

var _ ObjectURLCapabilityStore = (*MemStore)(nil)

func (m *MemStore) StartPostgresBackupURLUpload(ctx context.Context, account, bucket, id, stagingToken string) (ObjectUploadCompletion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return ObjectUploadCompletion{}, err
	}
	c, ok := m.objectUploadCompletions[id]
	credential := m.objectS3Credentials[c.SubjectID]
	now := m.clock()
	deadline := now.Add(api.ObjectPostgresBackupTransferTimeout)
	if !ok || c.AccountID != account || c.BucketID != bucket || c.Status != "pending" || c.WritePhase != ObjectUploadPrepared ||
		stagingToken == "" || c.RecoveryToken != "" || !c.RecoveryRetryAt.After(now) ||
		!credential.PostgresBackupURL() || !validObjectURLReceipt(credential, c) ||
		!credential.URL.ExpiresAt.After(deadline) || !m.objectURLCredentialLiveLocked(credential) {
		return ObjectUploadCompletion{}, ErrConflict
	}
	c.RecoveryRetryAt = credential.URL.ExpiresAt
	c.RecoveryToken = stagingToken
	m.objectUploadCompletions[id] = c
	return cloneObjectUploadCompletion(c), nil
}

func (m *MemStore) DispatchObjectURLUpload(ctx context.Context, account, bucket, id, stagingToken string) (ObjectUploadCompletion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		var zero0 ObjectUploadCompletion
		return zero0, err
	}

	c, ok := m.objectUploadCompletions[id]
	credential, exists := m.objectS3Credentials[c.SubjectID]
	if !ok || !exists || credential.URL == nil || c.AccountID != account || c.BucketID != bucket || c.WritePhase != ObjectUploadPrepared || c.RecoveryToken != stagingToken || !validObjectURLReceipt(credential, c) || !m.objectURLCredentialLiveLocked(credential) {
		return ObjectUploadCompletion{}, ErrConflict
	}
	key := objectProviderRequestKey(bucket, time.Now().UTC())
	if m.objectProviderRequests[key] >= api.MaxObjectStoragePolicyValue {
		return ObjectUploadCompletion{}, ErrConflict
	}
	if m.objectProviderRequests == nil {
		m.objectProviderRequests = map[string]int64{}
	}
	m.objectProviderRequests[key]++
	c.WritePhase = ObjectUploadDispatched
	c.RecoveryToken = ""
	c.RecoveryRetryAt = m.clock().Add(api.ObjectUploadRecoveryRetry)
	m.objectUploadCompletions[id] = c
	return cloneObjectUploadCompletion(c), nil
}

func (m *MemStore) objectURLCredentialLiveLocked(c ObjectS3Credential) bool {
	if c.URL == nil {
		return true
	}
	b, ok := m.objectBuckets[c.BucketID]
	if !ok || b.AccountID != c.AccountID || b.State != "ready" || !m.cloneBucketAccessibleLocked(b) {
		return false
	}
	if c.Status != ObjectS3CredentialStatusActive || !c.URL.ExpiresAt.After(m.clock()) || !c.URL.downloadClaimUntil.IsZero() {
		return false
	}
	if c.URL.APIKeyID == "" {
		return true
	}
	k, ok := m.keys[c.URL.APIKeyID]
	g, granted := m.objectAccessGrants[objectBucketAccessGrantKey(c.BucketID, c.URL.APIKeyID)]
	return ok && m.objectKeyBelongsLocked(k, b) && (k.Status == string(APIKeyStatusActive) || k.Status == string(APIKeyStatusGrace)) && (k.ExpiresAt == nil || k.ExpiresAt.After(m.clock())) && (apiKeyHasScope(k, "admin") || granted && g.AccountID == c.AccountID && apiKeyHasScope(k, "storage:"+c.Permission) && (g.Permission == c.Permission || g.Permission == ObjectBucketPermissionReadWrite))
}

func (m *MemStore) IssueObjectURLCredential(ctx context.Context, c ObjectS3Credential, receipt ObjectUploadCompletion, p api.ObjectStoragePolicy) (ObjectS3Credential, ObjectUploadCompletion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		var zero0 ObjectS3Credential
		var zero1 ObjectUploadCompletion
		return zero0, zero1, err
	}

	if !receipt.Protection.ValidInput() || receipt.VerifiedProtection != "" || receipt.EncryptionDefaultRevision != 0 || !validObjectURLCredential(c, receipt, m.clock()) || !m.objectURLCredentialLiveLocked(c) {
		return ObjectS3Credential{}, ObjectUploadCompletion{}, ErrConflict
	}
	b, ok := m.objectBuckets[c.BucketID]
	if !ok || b.AccountID != c.AccountID || b.State != "ready" || c.URL.Request.Method == http.MethodPut && receipt.AppID != b.AppID {
		return ObjectS3Credential{}, ObjectUploadCompletion{}, ErrNotFound
	}
	if c.URL.JobArtifact != nil {
		if err := checkObjectStorageServingTimeline(m.acceptedObjectStorageTimeline, m.currentObjectStorageTimelineLocked()); err != nil {
			return ObjectS3Credential{}, ObjectUploadCompletion{}, err
		}
		at := time.Now().UTC()
		d := objectReadAdmission(m.objectUsageLocked(m.objectBillingSubjectLocked(b), at), b.ID, at, p)
		if err := d.CheckJobArtifactDownload(c.URL.JobArtifact.SizeBytes, false); err != nil {
			return ObjectS3Credential{}, ObjectUploadCompletion{}, err
		}
	}
	if c.URL.Request.Method == http.MethodPut {
		if _, fenced := m.objectWriteFences[b.ID]; fenced {
			return ObjectS3Credential{}, ObjectUploadCompletion{}, ErrObjectBucketWriteFenced
		}
		var captureErr error
		receipt.Encryption, receipt.EncryptionDefaultRevision, captureErr = m.captureObjectBucketDefaultLocked(receipt.BucketID, receipt.Encryption)
		if captureErr != nil {
			return ObjectS3Credential{}, ObjectUploadCompletion{}, captureErr
		}
		receipt.Protection, captureErr = m.captureObjectWriteProtectionLocked(receipt.BucketID, receipt.Protection)
		if captureErr != nil {
			return ObjectS3Credential{}, ObjectUploadCompletion{}, captureErr
		}
		c = bindObjectURLDefault(c, receipt)
		if !validObjectURLReceipt(c, receipt) {
			return ObjectS3Credential{}, ObjectUploadCompletion{}, ErrConflict
		}
	}
	c, err := m.insertObjectURLCredentialLocked(ctx, c)
	if err != nil {
		return ObjectS3Credential{}, ObjectUploadCompletion{}, err
	}
	if c.URL.Request.Method == http.MethodPut {
		receipt.Origin = "gateway"
		receipt, _, err = m.beginTrackedUploadLocked(receipt, p, false)
	} else {
		err = m.admitObjectURLLocked(c.AccountID, c.BucketID, c.URL.Request.Key, 0, false, p, "")
	}
	if err != nil {
		delete(m.objectS3Credentials, c.ID)
		return ObjectS3Credential{}, ObjectUploadCompletion{}, err
	}
	return cloneObjectS3Credential(c), cloneObjectUploadCompletion(receipt), nil
}

func (m *MemStore) insertObjectURLCredentialLocked(ctx context.Context, c ObjectS3Credential) (ObjectS3Credential, error) {
	var err error
	c, err = m.prepareObjectIssuerLocked(ctx, c)
	if err != nil {
		return ObjectS3Credential{}, err
	}
	active := 0
	now := m.clock()
	for id, old := range m.objectS3Credentials {
		if old.ID == c.ID || old.AccessKeyID == c.AccessKeyID {
			return ObjectS3Credential{}, ErrConflict
		}
		if old.BucketID != c.BucketID || old.URL == nil {
			continue
		}
		slotUntil := old.URL.slotUntil()
		if old.Status == ObjectS3CredentialStatusActive && slotUntil.After(now) {
			active++
		}
		if !old.URL.ExpiresAt.After(now) && !slotUntil.After(now) &&
			(old.URL.ReceiptID == "" || m.objectUploadCompletions[old.URL.ReceiptID].WritePhase == ObjectUploadSettled) {
			delete(m.objectS3Credentials, id)
		}
	}
	if active >= api.MaxObjectURLCapabilitiesPerBucket {
		return ObjectS3Credential{}, objectURLCapabilityLimitError(int64(active))
	}
	c.CreatedAt = m.clock().UTC()
	c = cloneObjectS3Credential(c)
	m.objectS3Credentials[c.ID] = c
	return cloneObjectS3Credential(c), nil
}
