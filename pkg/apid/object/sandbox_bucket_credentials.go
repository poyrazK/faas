package object

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/s3gateway"
	"github.com/onebox-faas/faas/pkg/sandboxbucket"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
)

// SandboxBucketCredentialRequest names the session instance and the bucket
// folder a credential is for (ADR-20261231182920 §3).
type SandboxBucketCredentialRequest struct {
	AccountID, SandboxID, InstanceID string
	BucketID, Bucket, KeyPrefix      string
}

// IssueSandboxBucketCredential makes a short-lived credential that reads one
// folder. The storage gateway honours it only while the session runs on that
// instance and still has the folder.
func (s *Service) IssueSandboxBucketCredential(ctx context.Context, req SandboxBucketCredentialRequest, now time.Time) (sandboxbucket.Credential, error) {
	store, ok := s.Host.Store().(state.ObjectWorkloadCredentialStore)
	if !ok || !s.ObjectStorageEnabled() || !s.ObjectStorageSecretSealReady() {
		return sandboxbucket.Credential{}, objectstorage.ErrUnavailable
	}
	// Counted per folder: the node's gateway holds one for each, only in
	// memory, and asks again when it restarts.
	live, err := store.CountLiveSandboxBucketCredentials(ctx, req.SandboxID, req.InstanceID, req.BucketID, req.KeyPrefix)
	if err != nil {
		return sandboxbucket.Credential{}, objectstorage.ErrUnavailable
	}
	if live >= MaxLiveWorkloadCredentials {
		return sandboxbucket.Credential{}, ErrWorkloadCredentialLimit
	}
	recipients, kid, err := s.Host.StorageCredentialRecipients()
	if err != nil {
		return sandboxbucket.Credential{}, objectstorage.ErrUnavailable
	}
	accessKeyID, secretAccessKey, err := api.GenerateObjectS3Credential()
	if err != nil {
		return sandboxbucket.Credential{}, objectstorage.ErrUnavailable
	}
	accessKeyID = state.ObjectWorkloadCredentialAccessKeyPrefix + strings.TrimPrefix(accessKeyID, api.ObjectS3AccessKeyPrefix)
	sealed, err := secretbox.SealBytesTo(recipients, s3gateway.CredentialSecretNamespace, []byte(secretAccessKey), 64)
	if err != nil {
		return sandboxbucket.Credential{}, objectstorage.ErrUnavailable
	}
	now = now.UTC().Truncate(time.Second)
	credential := state.ObjectWorkloadCredential{
		ID: uuid.NewString(), AccountID: req.AccountID, BucketID: req.BucketID, SandboxID: req.SandboxID, InstanceID: req.InstanceID,
		AccessKeyID: accessKeyID, SecretSealed: sealed, KID: kid, Permission: state.ObjectBucketPermissionRead, KeyPrefix: req.KeyPrefix,
		CreatedAt: now, ExpiresAt: now.Add(WorkloadCredentialTTL),
	}
	if err := store.CreateObjectWorkloadCredential(ctx, credential); err != nil {
		return sandboxbucket.Credential{}, err
	}
	s.Host.EmitAudit(ctx, "object_storage.sandbox_credential_issued", &req.AccountID, map[string]any{
		"sandbox_id": req.SandboxID, "instance_id": req.InstanceID, "bucket_id": req.BucketID, "credential_id": credential.ID,
		"access_key_id": accessKeyID, "key_prefix": req.KeyPrefix, "expires_at": credential.ExpiresAt,
	})
	return sandboxbucket.Credential{AccessKeyID: accessKeyID, SecretAccessKey: secretAccessKey, ExpiresAt: credential.ExpiresAt, Bucket: req.Bucket,
		KeyPrefix: req.KeyPrefix, Endpoint: s.Host.ObjectStorage().PublicEndpoint, Region: s.Host.ObjectStorage().PublicRegion}, nil
}
