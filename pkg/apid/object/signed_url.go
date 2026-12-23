package object

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/s3gateway"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *Service) issueSignedBucketObject(w http.ResponseWriter, r *http.Request, acct state.Account,
	req objectstorage.SignRequest, recovery *api.ObjectRecoveryReadProof,
) {
	if !s.ObjectStorageEnabled() {
		BucketProblem(w, ErrObjectStorageDisabled)
		return
	}
	b, _, provider, ok := s.loadBucket(w, r, acct, true)
	if !ok {
		return
	}
	req, err := objectstorage.NormalizePublicSignRequest(req, s.Host.ObjectStorage().MaxSinglePutBytes)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	permission := state.ObjectBucketPermissionRead
	if req.Method == http.MethodPut {
		permission = state.ObjectBucketPermissionWrite
	}
	if !s.AuthorizeBucketData(w, r, b, permission) {
		return
	}
	if req.ChecksumSHA256 != "" && !s.controlBucketBackend(b).SignedPutChecksumSHA256 {
		BucketProblem(w, objectstorage.ErrUnsupported)
		return
	}
	if req.ChecksumMode != "" && req.PartNumber == nil {
		backend := s.controlBucketBackend(b)
		if !backend.VerifiedDownloadSHA256 || req.VerifyMultipart && !backend.VerifiedMultipartDownloadSHA256 ||
			req.ResumeRange != nil && !backend.ResumableVerifiedDownloads {
			BucketProblem(w, objectstorage.ErrUnsupported)
			return
		}
	}
	if req.Method == http.MethodPut {
		if err := objectstorage.ValidateConditionalPut(provider, api.ObjectWriteConditions{IfMatch: req.IfMatch, IfNoneMatch: req.IfNoneMatch}); err != nil {
			BucketProblem(w, err)
			return
		}
	}
	nativeVersion, err := s.resolveSignedDownloadVersion(r.Context(), b, provider, req.Key, req.VersionID)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	if len(r.Header.Values(api.ObjectDownloadPartProofHeader)) != 0 && req.PartNumber == nil {
		BucketProblem(w, objectstorage.ErrInvalid)
		return
	}
	if recovery != nil {
		s.issueReplicaRecoveryRead(w, r, b, req, *recovery)
		return
	}
	var manifest *api.ObjectMultipartDownloadChecksum
	if req.VerifyMultipart {
		layout, err := s.multipartDownloadLayout(r.Context(), b, provider, req, nativeVersion)
		if err != nil {
			BucketProblem(w, err)
			return
		}
		manifest = layout.manifest
		if req.ResumeRange != nil && !validMultipartDownloadResume(manifest, *req.ResumeRange) {
			BucketProblem(w, objectstorage.ErrPreconditionFailed)
			return
		}
		// Grant composite reads only after verifying the provider's part layout.
		req.VerifyMultipart = manifest != nil
	}
	downloadPart, err := s.signedDownloadPart(r, b, provider, req, nativeVersion)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	out, err := s.issueBucketObjectCapability(r, b, req, permission, downloadPart, downloadPart != nil && len(r.Header.Values(api.ObjectDownloadPartProofHeader)) != 0, nil)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	out.MultipartChecksum = manifest
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func (s *Service) issueReplicaRecoveryRead(w http.ResponseWriter, r *http.Request, b state.ObjectBucket,
	req objectstorage.SignRequest, proof api.ObjectRecoveryReadProof,
) {
	store, ok := s.Host.Store().(state.ReplicaRecoveryURLStore)
	principal, authenticated := httpkit.PrincipalFrom(r)
	if !ok || !authenticated {
		BucketProblem(w, objectstorage.ErrUnavailable)
		return
	}
	actor := "dashboard:" + principal.Acct.ID
	if principal.Key != nil {
		actor = "api:" + principal.Key.ID
	}
	credential, _, secret, err := s.prepareObjectURLCredential(r, b, req, state.ObjectBucketPermissionRead)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	out, err := s.presignBucketObjectCredential(r, b, credential, secret)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	if err := store.IssueReplicaRecoveryURL(r.Context(), credential, b.AppID, actor, proof, s.Host.ObjectStorage().Accounting); err != nil {
		BucketProblem(w, err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.ObjectRecoverySignedRequest{ObjectSignedRequest: api.ObjectSignedRequest(out), AuditID: credential.ID})
}

func (s *Service) signedDownloadPart(r *http.Request, bucket state.ObjectBucket, provider objectstorage.Provider, req objectstorage.SignRequest, nativeVersion string) (*state.ObjectURLDownloadPart, error) {
	if req.PartNumber == nil {
		return nil, nil
	}
	if !s.supportsSignedDownloadParts(bucket, provider, nativeVersion != "") {
		return nil, objectstorage.ErrUnsupported
	}
	proofs := r.Header.Values(api.ObjectDownloadPartProofHeader)
	resume := req.PartResumeRange
	if len(proofs) > 1 || resume != nil && len(proofs) == 0 {
		return nil, objectstorage.ErrInvalid
	}
	if resume != nil && !s.supportsDownloadPartRange(bucket) {
		return nil, objectstorage.ErrUnsupported
	}
	if len(proofs) != 0 {
		part, err := verifyObjectDownloadPartProof(s.Host.HostHMACKey(), bucket, req, nativeVersion, proofs[0], time.Now())
		if resume == nil || !errors.Is(err, errObjectDownloadPlanUnavailable) {
			if err == nil && resume != nil && !part.AllowsResumeRange(*resume) {
				return nil, objectstorage.ErrInvalid
			}
			return part, err
		}
		// On a different API replica, recheck the pinned part at the provider.
	}
	if err := s.CustomerObjectRequestRecorder(bucket)(r.Context()); err != nil {
		return nil, err
	}
	req.PartResumeRange = nil
	part, err := objectstorage.ReadObjectDownloadPart(r.Context(), provider, bucket.PhysicalName, req, nativeVersion)
	if err != nil {
		return nil, err
	}
	if resume != nil && (*req.PartNumber > part.PartsCount || !part.AllowsResumeRange(*resume)) {
		return nil, objectstorage.ErrInvalid
	}
	return &part, nil
}

// IssueJobArtifactReadCapability issues an exact-key GET through the metered gateway.
// The caller must have already authorized read access to this ready bucket.
func (s *Service) IssueJobArtifactReadCapability(r *http.Request, b state.ObjectBucket, req objectstorage.SignRequest, artifact state.ObjectURLJobArtifact) (objectstorage.SignedRequest, error) {
	if req.Method != http.MethodGet {
		return objectstorage.SignedRequest{}, objectstorage.ErrInvalid
	}
	return s.issueBucketObjectCapability(r, b, req, state.ObjectBucketPermissionRead, nil, false, &artifact)
}

// The caller has authenticated and authorized the exact bucket before issuing
// this short-lived gateway capability.
func (s *Service) issueBucketObjectCapability(r *http.Request, b state.ObjectBucket, req objectstorage.SignRequest, permission string, downloadPart *state.ObjectURLDownloadPart, singleUse bool, artifact *state.ObjectURLJobArtifact) (objectstorage.SignedRequest, error) {
	c, receipt, secret, err := s.prepareObjectURLCredential(r, b, req, permission)
	if err != nil {
		return objectstorage.SignedRequest{}, err
	}
	c.URL.DownloadPart = downloadPart
	c.URL.SingleUseDownload = singleUse
	c.URL.JobArtifact = artifact
	return s.issuePreparedObjectURL(r.Context(), b, c, receipt, secret)
}

func (s *Service) issuePreparedObjectURL(ctx context.Context, b state.ObjectBucket, c state.ObjectS3Credential, receipt state.ObjectUploadCompletion, secret string) (objectstorage.SignedRequest, error) {
	store, ok := s.Host.Store().(state.ObjectURLCapabilityStore)
	if !ok {
		return objectstorage.SignedRequest{}, objectstorage.ErrUnavailable
	}
	now := c.URL.ExpiresAt.Add(-time.Duration(c.URL.Request.ExpiresIn) * time.Second)
	if c.PostgresBackupURL() && c.URL.Request.Method == http.MethodPut {
		// The SigV4 URL must start within its ordinary TTL. Keep the
		// underlying credential alive while the authorized PUT is staged.
		c.URL.ExpiresAt = c.URL.ExpiresAt.Add(api.ObjectPostgresBackupTransferTimeout)
	}
	c, receipt, err := store.IssueObjectURLCredential(ctx, c, receipt, s.Host.ObjectStorage().Accounting)
	if err != nil {
		return objectstorage.SignedRequest{}, err
	}
	out, err := objectstorage.PresignPublicObject(ctx, s.Host.ObjectStorage().PublicEndpoint, s.Host.ObjectStorage().PublicRegion, b.Name, c.AccessKeyID, secret, objectstorage.SignRequest(c.URL.Request), now)
	if err != nil {
		return objectstorage.SignedRequest{}, err
	}
	out.UploadID = receipt.ID
	return out, nil
}

func (s *Service) presignBucketObjectCredential(r *http.Request, b state.ObjectBucket, c state.ObjectS3Credential, secret string) (objectstorage.SignedRequest, error) {
	now := c.URL.ExpiresAt.Add(-time.Duration(c.URL.Request.ExpiresIn) * time.Second)
	registry := s.Host.ObjectStorage()
	return objectstorage.PresignPublicObject(r.Context(), registry.PublicEndpoint, registry.PublicRegion, b.Name, c.AccessKeyID, secret, objectstorage.SignRequest(c.URL.Request), now)
}

func (s *Service) prepareObjectURLCredential(r *http.Request, b state.ObjectBucket, req objectstorage.SignRequest, permission string) (state.ObjectS3Credential, state.ObjectUploadCompletion, string, error) {
	return s.prepareObjectURLCredentialWithLimit(r, b, req, permission, s.Host.ObjectStorage().MaxSinglePutBytes)
}

func (s *Service) prepareObjectURLCredentialWithLimit(r *http.Request, b state.ObjectBucket, req objectstorage.SignRequest, permission string, maxBytes int64) (state.ObjectS3Credential, state.ObjectUploadCompletion, string, error) {
	c := state.ObjectS3Credential{ID: uuid.NewString(), AccountID: b.AccountID, BucketID: b.ID, Label: "signed-url", Permission: permission, Status: state.ObjectS3CredentialStatusActive}
	receipt := state.ObjectUploadCompletion{}
	recipients, kid, err := s.Host.StorageCredentialRecipients()
	if err != nil {
		return c, receipt, "", objectstorage.ErrUnavailable
	}
	access, secret, err := api.GenerateObjectS3Credential()
	if err != nil {
		return c, receipt, "", objectstorage.ErrUnavailable
	}
	c.AccessKeyID = access
	c.KID = kid
	c.SecretSealed, err = secretbox.SealBytesTo(recipients, s3gateway.CredentialSecretNamespace, []byte(secret), 64)
	if err != nil {
		return c, receipt, "", objectstorage.ErrUnavailable
	}
	protection := state.ObjectWriteProtectionSnapshot{}
	if req.Method == http.MethodPut {
		protection, err = s.resolveObjectWriteProtection(r.Context(), b, req.Protection)
	}
	if err != nil {
		return c, receipt, "", err
	}
	encryption, err := s.resolveObjectURLEncryption(b, req)
	if err != nil {
		return c, receipt, "", err
	}
	if !encryption.Empty() {
		selection := encryption.Clone().Selection
		req.Encryption = &selection
	}
	req, err = objectstorage.NormalizePublicSignRequest(req, maxBytes)
	if err != nil {
		return c, receipt, "", err
	}
	c.URL = &state.ObjectURLCapability{Request: api.ObjectSignRequest(req), ExpiresAt: time.Now().UTC().Truncate(time.Second).Add(time.Duration(req.ExpiresIn) * time.Second)}
	if p, ok := httpkit.PrincipalFrom(r); ok && p.Key != nil {
		c.URL.APIKeyID = p.Key.ID
	}
	if req.Method == http.MethodPut {
		enroll, err := s.objectNodeSettlementEnrollment(b)
		if err != nil {
			return c, receipt, "", err
		}
		c.URL.ReceiptID = objectstorage.NewWriteReceiptID()
		receipt = state.ObjectUploadCompletion{ID: c.URL.ReceiptID, AccountID: b.AccountID, AppID: b.AppID, BucketID: b.ID, SubjectID: c.ID, Key: req.Key, Bytes: *req.SizeBytes, ContentType: req.ContentType, Status: "pending", Origin: "gateway", QueueNodeSettlement: enroll, Protection: protection, Encryption: encryption, ChecksumSHA256: req.ChecksumSHA256}
	}
	return c, receipt, secret, nil
}

func (s *Service) resolveObjectURLEncryption(b state.ObjectBucket, req objectstorage.SignRequest) (state.ObjectEncryptionSnapshot, error) {
	if req.Encryption == nil {
		return state.ObjectEncryptionSnapshot{}, nil
	}
	backend, err := s.Host.ObjectStorage().Resolve(b.BackendID, b.BackendFingerprint)
	if err != nil {
		return state.ObjectEncryptionSnapshot{}, err
	}
	if _, ok := backend.Provider.(objectstorage.ObjectEncryptionProvider); !ok {
		return state.ObjectEncryptionSnapshot{}, objectstorage.ErrUnsupported
	}
	owner, err := uuid.Parse(b.AccountID)
	if err != nil {
		return state.ObjectEncryptionSnapshot{}, objectstorage.ErrConfiguration
	}
	return backend.Encryption.Resolve(owner.String(), *req.Encryption)
}
