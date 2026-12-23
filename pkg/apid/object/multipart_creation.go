package object

import (
	"context"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *Service) createControlMultipart(ctx context.Context, b state.ObjectBucket, store state.ObjectMultipartUploadStore, req api.CreateObjectMultipartUploadRequest) (state.ObjectMultipartUpload, int, error) {
	u, err := s.reserveControlMultipart(ctx, b, store, req)
	if err != nil {
		return u, 0, err
	}
	if u.State == state.ObjectMultipartActive {
		return u, http.StatusOK, nil
	}
	if u.State != state.ObjectMultipartInitiating {
		return u, 0, state.ErrConflict
	}
	u, err = store.ClaimObjectMultipartUpload(ctx, b.AccountID, b.AppID, b.ID, u.ID, uuid.NewString(), state.ObjectMultipartInitiating, nil, false)
	if err != nil {
		return u, 0, err
	}
	if err = s.ExecuteObjectMultipartOperation(ctx, store, b, u); err != nil {
		return u, 0, err
	}
	u, err = store.GetObjectMultipartUpload(ctx, b.AccountID, b.AppID, b.ID, u.ID)
	return u, http.StatusCreated, err
}

func (s *Service) controlBucketBackend(b state.ObjectBucket) objectstorage.Backend {
	if registry := s.Host.ObjectStorage(); registry != nil {
		backend, err := registry.Resolve(b.BackendID, b.BackendFingerprint)
		if err == nil {
			return backend
		}
	}
	return objectstorage.Backend{}
}

func (s *Service) reserveControlMultipart(ctx context.Context, b state.ObjectBucket, store state.ObjectMultipartUploadStore, req api.CreateObjectMultipartUploadRequest) (state.ObjectMultipartUpload, error) {
	if !objectstorage.ValidRequestKey(req.Key) || req.SizeBytes > s.Host.ObjectStorage().MaxUploadBytes || !api.ValidObjectMultipartResumeFingerprint(req.ResumeFingerprint) || req.Encryption != nil && (!req.Encryption.Valid() || req.Encryption.Empty()) {
		return state.ObjectMultipartUpload{}, objectstorage.ErrInvalid
	}
	for _, value := range []string{req.ContentType, req.CacheControl, req.ContentDisposition, req.ContentEncoding, req.ContentLanguage} {
		if !utf8.ValidString(value) || objectstorage.ValidateContentType(value) != nil {
			return state.ObjectMultipartUpload{}, objectstorage.ErrInvalid
		}
	}
	metadata, err := objectstorage.NormalizeObjectUserMetadata(req.Metadata)
	if err != nil || objectstorage.ValidateObjectMetadata(objectstorage.ObjectMetadata{Tags: req.Tags}) != nil {
		return state.ObjectMultipartUpload{}, objectstorage.ErrInvalid
	}
	conditions := api.ObjectWriteConditions{IfMatch: req.IfMatch, IfNoneMatch: req.IfNoneMatch}
	if !conditions.Valid() || conditions.IfMatch != "" && !objectstorage.ValidExactETag(conditions.IfMatch) {
		return state.ObjectMultipartUpload{}, objectstorage.ErrInvalid
	}
	backend := s.controlBucketBackend(b)
	if !conditions.Empty() && !backend.ConditionalMultipart {
		return state.ObjectMultipartUpload{}, objectstorage.ErrUnsupported
	}
	var checksum objectchecksum.Snapshot
	if req.ChecksumAlgorithm != "" {
		if req.ChecksumAlgorithm != "SHA256" {
			return state.ObjectMultipartUpload{}, objectstorage.ErrInvalid
		}
		if !backend.MultipartChecksumSHA256 {
			return state.ObjectMultipartUpload{}, objectstorage.ErrUnsupported
		}
		checksum.Policy = objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}
	}
	partSize, partCount, err := MultipartLayoutWithLimit(req.SizeBytes, s.Host.ObjectStorage().MaxPartBytes)
	if err != nil {
		return state.ObjectMultipartUpload{}, err
	}
	protection, err := s.resolveObjectWriteProtection(ctx, b, req.Protection)
	if err != nil {
		return state.ObjectMultipartUpload{}, err
	}
	encryption, err := s.resolveObjectURLEncryption(b, objectstorage.SignRequest{Encryption: req.Encryption})
	if err != nil {
		return state.ObjectMultipartUpload{}, err
	}
	admitted, ok := store.(state.ObjectFixedMultipartAdmissionStore)
	if !ok {
		return state.ObjectMultipartUpload{}, objectstorage.ErrUnsupported
	}
	// Session, captured enrollment and declared object capacity commit together
	// before a native initialization can be attempted.
	enroll, err := s.objectNodeSettlementEnrollment(b)
	if err != nil {
		return state.ObjectMultipartUpload{}, err
	}
	upload := state.ObjectMultipartUpload{
		ID: objectstorage.NewWriteReceiptID(), AccountID: b.AccountID, AppID: b.AppID, BucketID: b.ID,
		Key: req.Key, SizeBytes: req.SizeBytes, PartSizeBytes: partSize, PartCount: partCount, ContentType: req.ContentType,
		Metadata: state.ObjectMultipartMetadata{
			CacheControl: req.CacheControl, ContentDisposition: req.ContentDisposition, UserMetadata: metadata, Tags: req.Tags,
			ContentEncoding: req.ContentEncoding, ContentLanguage: req.ContentLanguage,
			ResumeFingerprint: req.ResumeFingerprint, IfMatch: req.IfMatch, IfNoneMatch: req.IfNoneMatch,
		},
		Checksum: checksum, QueueNodeSettlement: enroll, Protection: protection, Encryption: encryption,
		ExpiresAt: time.Now().UTC().Add(api.ObjectMultipartUploadTTL),
	}
	return admitted.ReserveAdmittedObjectMultipartUpload(ctx, upload, api.MaxActiveMultipartUploadsPerBucket, s.Host.ObjectStorage().Accounting)
}
