package object

import (
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *Service) SignBucketDownloadParts(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	var in api.ObjectDownloadPartBatchRequest
	if !decodeBucketRequest(w, r, &in) {
		return
	}
	if len(in.Parts) == 0 || len(in.Parts) > api.MaxObjectDownloadPartBatch {
		BucketProblem(w, objectstorage.ErrInvalid)
		return
	}
	if !s.ObjectStorageEnabled() {
		BucketProblem(w, ErrObjectStorageDisabled)
		return
	}
	bucket, _, provider, ok := s.loadBucket(w, r, acct, true)
	if !ok || !s.AuthorizeBucketData(w, r, bucket, state.ObjectBucketPermissionRead) {
		return
	}
	if !s.supportsSignedDownloadParts(bucket, provider, in.VersionID != "") {
		BucketProblem(w, objectstorage.ErrUnsupported)
		return
	}
	req := objectstorage.SignRequest{
		Method: http.MethodGet, Key: in.Key, VersionID: in.VersionID, IfMatch: in.IfMatch,
		PartNumber: &in.Parts[0].PartNumber, ExpiresIn: in.ExpiresIn,
	}
	if req.VersionID == "" {
		req.ChecksumMode = "ENABLED"
	}
	req, err := objectstorage.NormalizePublicSignRequest(req, s.Host.ObjectStorage().MaxSinglePutBytes)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	ctx := r.Context()
	nativeVersion, err := s.resolveSignedDownloadVersion(ctx, bucket, provider, req.Key, req.VersionID)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	in.ExpiresIn = req.ExpiresIn
	recovery, err := s.downloadBatchRecovery(r, bucket, in)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	if recovery != nil {
		sealed, err := recovery.store.RecoverObjectDownloadURLBatch(ctx, recovery.key)
		if err != nil {
			BucketProblem(w, err)
			return
		}
		if sealed != nil {
			s.writeRecoveredDownloadBatch(w, recovery, sealed)
			return
		}
	}
	key, now := s.Host.HostHMACKey(), time.Now()
	ranges := make([]*state.ObjectURLDownloadPart, len(in.Parts))
	seen := make(map[int32]bool, len(in.Parts))
	// Validate every proof before granting access to any part.
	for i, part := range in.Parts {
		if part.PartNumber < 1 || part.PartNumber > api.MaxMultipartParts || seen[part.PartNumber] {
			BucketProblem(w, objectstorage.ErrInvalid)
			return
		}
		seen[part.PartNumber] = true
		req.PartNumber = &part.PartNumber
		ranges[i], err = verifyObjectDownloadPartProof(key, bucket, req, nativeVersion, part.Proof, now)
		if err != nil {
			BucketProblem(w, err)
			return
		}
	}
	store, ok := s.Host.Store().(state.ObjectDownloadURLBatchStore)
	if !ok {
		BucketProblem(w, objectstorage.ErrUnavailable)
		return
	}
	credentials := make([]state.ObjectS3Credential, 0, len(in.Parts))
	parts := make([]api.ObjectDownloadSignedPart, 0, len(in.Parts))
	// Prepare signatures locally. No URL is returned until its credential and
	// authorization charge have committed.
	for i, part := range in.Parts {
		req.PartNumber = &part.PartNumber
		c, _, secret, err := s.prepareObjectURLCredential(r, bucket, req, state.ObjectBucketPermissionRead)
		if err != nil {
			BucketProblem(w, err)
			return
		}
		c.URL.DownloadPart = ranges[i]
		c.URL.SingleUseDownload = true
		signed, err := s.presignBucketObjectCredential(r, bucket, c, secret)
		if err != nil {
			BucketProblem(w, err)
			return
		}
		credentials = append(credentials, c)
		parts = append(parts, api.ObjectDownloadSignedPart{
			PartNumber: part.PartNumber, Signed: api.ObjectSignedRequest(signed),
		})
	}
	if recovery != nil {
		sealed, err := recovery.seal(parts)
		if err != nil {
			BucketProblem(w, err)
			return
		}
		sealed, err = recovery.store.IssueRecoverableObjectDownloadURLBatch(ctx, recovery.key, credentials, sealed, s.Host.ObjectStorage().Accounting)
		if err != nil {
			BucketProblem(w, err)
			return
		}
		s.writeRecoveredDownloadBatch(w, recovery, sealed)
		return
	}
	issued, err := store.IssueObjectDownloadURLBatch(ctx, credentials, s.Host.ObjectStorage().Accounting)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.ObjectDownloadPartBatch{Parts: parts[:issued]})
}
