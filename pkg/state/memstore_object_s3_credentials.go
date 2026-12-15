package state

import (
	"context"
	"sort"
	"time"

	"github.com/google/uuid"
)

var _ ObjectS3CredentialStore = (*MemStore)(nil)
var _ ObjectS3CredentialRekeyStore = (*MemStore)(nil)
var _ ObjectS3CredentialBindingStore = (*MemStore)(nil)

func (m *MemStore) CreateObjectS3Credential(ctx context.Context, c ObjectS3Credential, maxPerBucket int) (ObjectS3Credential, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return ObjectS3Credential{}, err
	}
	var err error
	c, err = m.prepareObjectIssuerLocked(ctx, c)
	if err != nil {
		return ObjectS3Credential{}, err
	}
	return m.createObjectS3CredentialLocked(c, maxPerBucket, false)
}

func (m *MemStore) createObjectS3CredentialLocked(c ObjectS3Credential, maxPerBucket int, cloneAuthorized bool) (ObjectS3Credential, error) {
	if !validObjectS3Credential(c) || maxPerBucket < 1 {
		return ObjectS3Credential{}, ErrConflict
	}
	bucket, ok := m.objectBuckets[c.BucketID]
	if !ok || bucket.AccountID != c.AccountID || bucket.State != "ready" || !cloneAuthorized && !m.cloneBucketAccessibleLocked(bucket) {
		return ObjectS3Credential{}, ErrNotFound
	}
	if m.objectS3Credentials == nil {
		m.objectS3Credentials = map[string]ObjectS3Credential{}
	}
	active := 0
	for _, existing := range m.objectS3Credentials {
		if existing.AccessKeyID == c.AccessKeyID || existing.ID == c.ID {
			return ObjectS3Credential{}, ErrConflict
		}
		if existing.BucketID == c.BucketID && existing.Status == ObjectS3CredentialStatusActive && existing.RotationParentID == "" && existing.URL == nil {
			active++
		}
	}
	if active >= maxPerBucket {
		return ObjectS3Credential{}, ErrConflict
	}
	now := time.Now().UTC()
	c.CreatedAt, c.Status = now, ObjectS3CredentialStatusActive
	c.SecretSealed = append([]byte(nil), c.SecretSealed...)
	m.objectS3Credentials[c.ID] = c
	return cloneObjectS3Credential(c), nil
}

func (m *MemStore) CreateObjectS3ComputeBinding(ctx context.Context, req ObjectS3ComputeBindingCreateRequest) (ObjectS3Credential, error) {
	if !validObjectS3ComputeBindingCreateRequest(req) {
		return ObjectS3Credential{}, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		var zero0 ObjectS3Credential
		return zero0, err
	}

	return m.createObjectS3ComputeBindingLocked(req, false)
}

func (m *MemStore) createObjectS3ComputeBindingLocked(req ObjectS3ComputeBindingCreateRequest, cloneAuthorized bool) (ObjectS3Credential, error) {
	c := req.Credential
	bucket, ok := m.objectBuckets[c.BucketID]
	if !ok || bucket.AccountID != c.AccountID || (bucket.AppID == c.ManagedAppID) == req.Borrowed || bucket.State != "ready" || !cloneAuthorized && !m.cloneBucketAccessibleLocked(bucket) {
		return ObjectS3Credential{}, ErrNotFound
	}
	app, ok := m.apps[c.ManagedAppID]
	if !ok || app.AccountID != c.AccountID {
		return ObjectS3Credential{}, ErrNotFound
	}
	active := 0
	for _, existing := range m.objectS3Credentials {
		if existing.AccessKeyID == c.AccessKeyID || existing.ID == c.ID ||
			(existing.BucketID == c.BucketID && existing.Status == ObjectS3CredentialStatusActive &&
				existing.ManagedAppID == c.ManagedAppID && existing.ManagedScope == c.ManagedScope && existing.ManagedPrefix == c.ManagedPrefix) {
			return ObjectS3Credential{}, ErrConflict
		}
		if existing.BucketID == c.BucketID && existing.Status == ObjectS3CredentialStatusActive && existing.RotationParentID == "" && existing.URL == nil {
			active++
		}
	}
	if active >= req.MaxCredentialsPerBucket {
		return ObjectS3Credential{}, ErrConflict
	}
	// Managed binding values are bounded by the binding limits, not the plan's
	// secret count (ADR-20261109180000): only customer-authored secrets count.
	secretCount := 0
	for _, existing := range m.secrets {
		if existing.AccountID == c.AccountID && existing.AppID == c.ManagedAppID && existing.ManagedPostgresBindingID == "" && existing.ManagedObjectStorageCredentialID == "" {
			secretCount++
		}
	}
	if secretCount > req.MaxSecretsPerApp {
		return ObjectS3Credential{}, ErrConflict
	}
	for _, secret := range req.Secrets {
		if !m.secretEncryptionKeyAllowedLocked(secret.Kid) {
			return ObjectS3Credential{}, ErrConflict
		}
		if _, exists := m.secrets[secretKey{AppID: secret.AppID, Scope: secret.Scope, Key: secret.Key}]; exists {
			return ObjectS3Credential{}, ErrConflict
		}
	}
	if m.objectS3Credentials == nil {
		m.objectS3Credentials = map[string]ObjectS3Credential{}
	}
	now := time.Now().UTC()
	c.CreatedAt = now
	c.SecretSealed = append([]byte(nil), c.SecretSealed...)
	m.objectS3Credentials[c.ID] = c
	for _, secret := range req.Secrets {
		secret.Ciphertext = append([]byte(nil), secret.Ciphertext...)
		secret.CreatedAt, secret.UpdatedAt = now, now
		secret.DeliveryVersion, secret.DeliveryStatus = 1, SecretDeliveryPending
		m.secrets[secretKey{AppID: secret.AppID, Scope: secret.Scope, Key: secret.Key}] = secret
	}
	// A private clone has no running target yet. Publishing its release is the
	// visibility boundary; preparation must not invalidate production snapshots.
	if cloneAuthorized {
		return cloneObjectS3Credential(c), nil
	}
	if m.runtimeConfigChangedAt == nil {
		m.runtimeConfigChangedAt = map[string]time.Time{}
	}
	m.runtimeConfigChangedAt[c.ManagedAppID] = now
	for i := range m.snapshots {
		deployment, ok := m.deployments[m.snapshots[i].DeploymentID]
		if !ok || deployment.AppID != c.ManagedAppID || m.snapshots[i].Stale {
			continue
		}
		m.markSnapshotStaleLocked(i)
		m.deleteSnapshotReplicasLocked(m.snapshots[i].ID)
	}
	return cloneObjectS3Credential(c), nil
}

func (m *MemStore) ListObjectS3Credentials(ctx context.Context, accountID, bucketID string) ([]ObjectS3Credential, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		var zero0 []ObjectS3Credential
		return zero0, err
	}

	bucket, ok := m.objectBuckets[bucketID]
	if !ok || bucket.AccountID != accountID || bucket.State == "deleted" {
		return nil, ErrNotFound
	}
	out := make([]ObjectS3Credential, 0)
	for _, c := range m.objectS3Credentials {
		if c.AccountID == accountID && c.BucketID == bucketID && c.Status == ObjectS3CredentialStatusActive && c.RotationParentID == "" && c.URL == nil {
			out = append(out, cloneObjectS3Credential(c))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.Before(out[j].CreatedAt) || out[i].CreatedAt.Equal(out[j].CreatedAt) && out[i].ID < out[j].ID
	})
	return out, nil
}

func (m *MemStore) RevokeObjectS3Credential(ctx context.Context, accountID, bucketID, credentialID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}

	c, ok := m.objectS3Credentials[credentialID]
	if !ok || c.AccountID != accountID || c.BucketID != bucketID || c.Status != ObjectS3CredentialStatusActive {
		return ErrNotFound
	}
	now := time.Now().UTC()
	c.Status, c.RevokedAt = ObjectS3CredentialStatusRevoked, &now
	m.objectS3Credentials[credentialID] = c
	for id, stage := range m.objectS3Credentials {
		if stage.RotationParentID == credentialID && stage.Status == ObjectS3CredentialStatusActive {
			stage.Status, stage.RevokedAt = ObjectS3CredentialStatusRevoked, &now
			m.objectS3Credentials[id] = stage
		}
	}
	return nil
}

func (m *MemStore) RevokeObjectS3ComputeBinding(ctx context.Context, accountID, bucketID, bindingID string) (bool, error) {
	if !validObjectS3ComputeBindingRevokeRequest(accountID, bucketID, bindingID) {
		return false, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		var zero0 bool
		return zero0, err
	}

	c, ok := m.objectS3Credentials[bindingID]
	if !ok || c.AccountID != accountID || c.BucketID != bucketID || c.ManagedAppID == "" || c.RotationParentID != "" {
		return false, ErrNotFound
	}
	now := time.Now().UTC()
	changed := false
	if c.Status == ObjectS3CredentialStatusActive {
		c.Status, c.RevokedAt = ObjectS3CredentialStatusRevoked, &now
		m.objectS3Credentials[bindingID] = c
		changed = true
	}
	for id, stage := range m.objectS3Credentials {
		if stage.RotationParentID == bindingID && stage.Status == ObjectS3CredentialStatusActive {
			stage.Status, stage.RevokedAt = ObjectS3CredentialStatusRevoked, &now
			m.objectS3Credentials[id] = stage
			changed = true
		}
	}
	for key, secret := range m.secrets {
		if secret.ManagedObjectStorageCredentialID == bindingID {
			m.deleteRuntimeAppSecretLocked(key)
			changed = true
		}
	}
	if !changed {
		return false, nil
	}
	if m.runtimeConfigChangedAt == nil {
		m.runtimeConfigChangedAt = map[string]time.Time{}
	}
	if now.After(m.runtimeConfigChangedAt[c.ManagedAppID]) {
		m.runtimeConfigChangedAt[c.ManagedAppID] = now
	}
	for i := range m.snapshots {
		deployment, ok := m.deployments[m.snapshots[i].DeploymentID]
		if !ok || deployment.AppID != c.ManagedAppID || m.snapshots[i].Stale {
			continue
		}
		m.markSnapshotStaleLocked(i)
		m.deleteSnapshotReplicasLocked(m.snapshots[i].ID)
	}
	return true, nil
}

func (m *MemStore) GetObjectS3Credential(ctx context.Context, accountID, bucketID, credentialID string) (ObjectS3Credential, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		var zero0 ObjectS3Credential
		return zero0, err
	}

	c, ok := m.objectS3Credentials[credentialID]
	if !ok || c.AccountID != accountID || c.BucketID != bucketID || c.RotationParentID != "" || c.URL != nil {
		return ObjectS3Credential{}, ErrNotFound
	}
	return cloneObjectS3Credential(c), nil
}

func (m *MemStore) PendingObjectS3CredentialRotation(ctx context.Context, accountID, bucketID, bindingID string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		var zero0 string
		return zero0, err
	}

	for _, c := range m.objectS3Credentials {
		if c.AccountID == accountID && c.BucketID == bucketID && c.RotationParentID == bindingID && c.Status == ObjectS3CredentialStatusActive {
			return c.RotationWakeID, nil
		}
	}
	return "", nil
}

func (m *MemStore) PendingObjectS3CredentialRotations(ctx context.Context, accountID, bucketID string) (map[string]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, c := range m.objectS3Credentials {
		if c.AccountID == accountID && c.BucketID == bucketID && c.RotationParentID != "" && c.Status == ObjectS3CredentialStatusActive {
			out[c.RotationParentID] = c.RotationWakeID
		}
	}
	return out, nil
}

func (m *MemStore) StageObjectS3CredentialRotation(ctx context.Context, req ObjectS3CredentialRotationRequest) (ObjectS3Credential, error) {
	if !validObjectS3CredentialRotationRequest(req) {
		return ObjectS3Credential{}, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		var zero0 ObjectS3Credential
		return zero0, err
	}

	c, ok := m.objectS3Credentials[req.BindingID]
	if !ok || c.AccountID != req.AccountID || c.BucketID != req.BucketID || c.Status != ObjectS3CredentialStatusActive || c.RotationParentID != "" || c.ManagedAppID == "" {
		return ObjectS3Credential{}, ErrNotFound
	}
	if err := validateObjectS3CredentialRotationSecrets(req, c); err != nil {
		return ObjectS3Credential{}, err
	}
	for _, existing := range m.objectS3Credentials {
		if (existing.RotationParentID == req.BindingID && existing.Status == ObjectS3CredentialStatusActive) || existing.AccessKeyID == req.AccessKeyID {
			return ObjectS3Credential{}, ErrConflict
		}
	}
	for _, secret := range req.Secrets {
		if !m.secretEncryptionKeyAllowedLocked(secret.Kid) {
			return ObjectS3Credential{}, ErrConflict
		}
		row, ok := m.secrets[secretKey{AppID: secret.AppID, Scope: secret.Scope, Key: secret.Key}]
		if !ok || row.AccountID != secret.AccountID || row.ManagedObjectStorageCredentialID != req.BindingID {
			return ObjectS3Credential{}, ErrConflict
		}
	}
	stage := cloneObjectS3Credential(c)
	stage.ID = uuid.NewString()
	stage.ManagedAppID, stage.ManagedScope, stage.ManagedPrefix = "", "", ""
	stage.RotationParentID, stage.RotationWakeID = req.BindingID, req.WakeID
	stage.CreatedAt = time.Now().UTC()
	stage.LastUsedAt = nil
	m.objectS3Credentials[stage.ID] = stage
	c.AccessKeyID, c.SecretSealed, c.KID = req.AccessKeyID, append([]byte(nil), req.SecretSealed...), req.KID
	c.LastUsedAt = nil
	m.objectS3Credentials[req.BindingID] = c
	for _, secret := range req.Secrets {
		key := secretKey{AppID: secret.AppID, Scope: secret.Scope, Key: secret.Key}
		row := m.secrets[key]
		row.Ciphertext = append([]byte(nil), secret.Ciphertext...)
		row.Kid, row.ValueHash = secret.Kid, secret.ValueHash
		row.DeliveryVersion++
		row.DeliveryStatus = SecretDeliveryPending
		row.LastDeliveryAttemptAt, row.LastDeliveryErrorCode = nil, ""
		row.UpdatedAt = time.Now().UTC()
		m.secrets[key] = m.withValueChangedAt(key, row)
	}
	return cloneObjectS3Credential(c), nil
}

// ConvertObjectS3ComputeBindingToKeyless mirrors the Postgres conversion.
func (m *MemStore) ConvertObjectS3ComputeBindingToKeyless(ctx context.Context, req ObjectS3KeylessConversionRequest) (ObjectS3Credential, error) {
	if !validObjectS3KeylessConversionRequest(req) {
		return ObjectS3Credential{}, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return ObjectS3Credential{}, err
	}
	c, ok := m.objectS3Credentials[req.BindingID]
	if !ok || c.AccountID != req.AccountID || c.BucketID != req.BucketID || c.Status != ObjectS3CredentialStatusActive || c.RotationParentID != "" || c.ManagedAppID == "" {
		return ObjectS3Credential{}, ErrNotFound
	}
	if err := validateObjectS3KeylessConversionSecrets(req, c); err != nil {
		return ObjectS3Credential{}, err
	}
	for _, existing := range m.objectS3Credentials {
		if (existing.RotationParentID == req.BindingID && existing.Status == ObjectS3CredentialStatusActive) || existing.AccessKeyID == req.AccessKeyID {
			return ObjectS3Credential{}, ErrConflict
		}
	}
	removed := objectS3KeyedSecretKeys(c.ManagedPrefix)
	for _, key := range removed {
		row, ok := m.secrets[secretKey{AppID: c.ManagedAppID, Scope: c.ManagedScope, Key: key}]
		if !ok || row.ManagedObjectStorageCredentialID != req.BindingID {
			return ObjectS3Credential{}, ErrConflict
		}
	}
	for _, secret := range req.Secrets {
		if !m.secretEncryptionKeyAllowedLocked(secret.Kid) {
			return ObjectS3Credential{}, ErrConflict
		}
		if _, exists := m.secrets[secretKey{AppID: secret.AppID, Scope: secret.Scope, Key: secret.Key}]; exists {
			return ObjectS3Credential{}, ErrConflict
		}
	}
	now := time.Now().UTC()
	stage := cloneObjectS3Credential(c)
	stage.ID = uuid.NewString()
	stage.ManagedAppID, stage.ManagedScope, stage.ManagedPrefix = "", "", ""
	stage.RotationParentID, stage.RotationWakeID = req.BindingID, req.WakeID
	stage.CreatedAt, stage.LastUsedAt = now, nil
	m.objectS3Credentials[stage.ID] = stage
	c.AccessKeyID, c.SecretSealed, c.KID = req.AccessKeyID, append([]byte(nil), req.SecretSealed...), req.KID
	c.LastUsedAt, c.Keyless = nil, true
	m.objectS3Credentials[req.BindingID] = c
	for _, key := range removed {
		delete(m.secrets, secretKey{AppID: c.ManagedAppID, Scope: c.ManagedScope, Key: key})
	}
	for _, secret := range req.Secrets {
		secret.Ciphertext = append([]byte(nil), secret.Ciphertext...)
		secret.CreatedAt, secret.UpdatedAt = now, now
		secret.DeliveryVersion, secret.DeliveryStatus = 1, SecretDeliveryPending
		m.secrets[secretKey{AppID: secret.AppID, Scope: secret.Scope, Key: secret.Key}] = secret
	}
	return cloneObjectS3Credential(c), nil
}

func (m *MemStore) StampObjectS3CredentialRotation(ctx context.Context, appID, wakeID string) error {
	if appID == "" || wakeID == "" {
		return ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}

	for id, stage := range m.objectS3Credentials {
		if stage.RotationWakeID != wakeID || stage.Status != ObjectS3CredentialStatusActive || stage.RotationStampedAt != nil {
			continue
		}
		parent, ok := m.objectS3Credentials[stage.RotationParentID]
		if !ok || parent.ManagedAppID != appID || parent.Status != ObjectS3CredentialStatusActive {
			continue
		}
		now := time.Now().UTC()
		stage.RotationStampedAt = &now
		m.objectS3Credentials[id] = stage
		if m.runtimeConfigChangedAt == nil {
			m.runtimeConfigChangedAt = map[string]time.Time{}
		}
		if now.After(m.runtimeConfigChangedAt[appID]) {
			m.runtimeConfigChangedAt[appID] = now
		}
	}
	return nil
}

func (m *MemStore) FinalizeObjectS3CredentialRotationsForApp(ctx context.Context, appID, wakeID string) error {
	if appID == "" || wakeID == "" {
		return ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}

	now := time.Now().UTC()
	for id, stage := range m.objectS3Credentials {
		if stage.RotationWakeID != wakeID || stage.Status != ObjectS3CredentialStatusActive {
			continue
		}
		parent, ok := m.objectS3Credentials[stage.RotationParentID]
		if !ok || parent.ManagedAppID != appID || parent.Status != ObjectS3CredentialStatusActive {
			continue
		}
		stage.Status, stage.RevokedAt = ObjectS3CredentialStatusRevoked, &now
		m.objectS3Credentials[id] = stage
	}
	return nil
}

func (m *MemStore) ResolveObjectS3Credential(ctx context.Context, accessKeyID string) (ObjectS3Credential, ObjectBucket, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		var zero0 ObjectS3Credential
		var zero1 ObjectBucket
		return zero0, zero1, err
	}
	if isObjectWorkloadAccessKey(accessKeyID) {
		return m.resolveObjectWorkloadCredentialLocked(accessKeyID)
	}

	for _, c := range m.objectS3Credentials {
		if c.AccessKeyID != accessKeyID || c.Status != ObjectS3CredentialStatusActive || c.Keyless || !m.objectURLCredentialLiveLocked(c) {
			continue
		}
		bucket, ok := m.objectBuckets[c.BucketID]
		if !ok || bucket.AccountID != c.AccountID || bucket.State != "ready" || !m.cloneBucketAccessibleLocked(bucket) || !m.objectCredentialLiveLocked(c, bucket) {
			return ObjectS3Credential{}, ObjectBucket{}, ErrNotFound
		}
		return cloneObjectS3Credential(c), bucket, nil
	}
	return ObjectS3Credential{}, ObjectBucket{}, ErrNotFound
}

func (m *MemStore) TouchObjectS3Credential(ctx context.Context, credentialID string, usedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}

	if m.isObjectWorkloadCredentialLocked(credentialID) {
		// Workload credentials record no last use; they expire within the hour.
		return nil
	}
	c, ok := m.objectS3Credentials[credentialID]
	if !ok || c.Status != ObjectS3CredentialStatusActive {
		return ErrNotFound
	}
	usedAt = usedAt.UTC()
	if c.LastUsedAt == nil || usedAt.Sub(*c.LastUsedAt) >= time.Minute {
		c.LastUsedAt = &usedAt
		m.objectS3Credentials[credentialID] = c
	}
	return nil
}

func (m *MemStore) ListObjectS3CredentialsForRekey(ctx context.Context, limit int, afterID string) ([]ObjectS3Credential, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		var zero0 []ObjectS3Credential
		return zero0, err
	}

	if limit < 1 || limit > 200 {
		limit = 50
	}
	out := make([]ObjectS3Credential, 0, limit)
	for _, c := range m.objectS3Credentials {
		if c.Status == ObjectS3CredentialStatusActive && c.ID > afterID && (c.URL == nil || c.URL.ExpiresAt.After(m.clock())) {
			out = append(out, cloneObjectS3Credential(c))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemStore) ResealObjectS3Credential(ctx context.Context, credentialID, previousKID, currentKID string, sealed []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}

	if currentKID == "" || len(sealed) == 0 {
		return ErrInvalidArgument
	}
	c, ok := m.objectS3Credentials[credentialID]
	if !ok || c.Status != ObjectS3CredentialStatusActive || c.KID != previousKID {
		return ErrNotFound
	}
	c.KID = currentKID
	c.SecretSealed = append([]byte(nil), sealed...)
	m.objectS3Credentials[credentialID] = c
	return nil
}

func cloneObjectS3Credential(c ObjectS3Credential) ObjectS3Credential {
	c.URL = c.URL.Clone()
	c.SecretSealed = append([]byte(nil), c.SecretSealed...)
	if c.LastUsedAt != nil {
		v := *c.LastUsedAt
		c.LastUsedAt = &v
	}
	if c.RevokedAt != nil {
		v := *c.RevokedAt
		c.RevokedAt = &v
	}
	if c.RotationStampedAt != nil {
		v := *c.RotationStampedAt
		c.RotationStampedAt = &v
	}
	return c
}

func (m *MemStore) ObjectS3ComputeBindingsHeldBy(ctx context.Context, accountID, appID string) ([]HeldObjectS3ComputeBinding, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return nil, err
	}
	var out []HeldObjectS3ComputeBinding
	for _, c := range m.objectS3Credentials {
		if c.AccountID != accountID || c.ManagedAppID != appID || c.Status != ObjectS3CredentialStatusActive || c.RotationParentID != "" || c.URL != nil {
			continue
		}
		bucket, ok := m.objectBuckets[c.BucketID]
		if !ok || bucket.AccountID != accountID {
			continue
		}
		out = append(out, HeldObjectS3ComputeBinding{Credential: c, BucketAppID: bucket.AppID})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i].Credential, out[j].Credential
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		return a.ID < b.ID
	})
	return out, nil
}
