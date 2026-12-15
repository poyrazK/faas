package object

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/objectstorageactivity"
	"github.com/onebox-faas/faas/pkg/state"
)

func MultipartLayout(size int64) (int64, int32, error) {
	return MultipartLayoutWithLimit(size, api.MaxObjectSinglePutBytes)
}

func MultipartLayoutWithLimit(size, maxPart int64) (int64, int32, error) {
	if size < 1 || size > api.MaxObjectUploadBytes || maxPart < 1 || maxPart > api.MaxObjectSinglePutBytes {
		return 0, 0, objectstorage.ErrInvalid
	}
	partSize := min(api.DefaultMultipartPartBytes, maxPart)
	if needed := (size + api.MaxMultipartParts - 1) / api.MaxMultipartParts; needed > partSize {
		const mib = int64(1 << 20)
		partSize = ((needed + mib - 1) / mib) * mib
	}
	if partSize < api.MinMultipartPartBytes && size > partSize || partSize > maxPart {
		return 0, 0, objectstorage.ErrInvalid
	}
	count := int32((size + partSize - 1) / partSize)
	if count < 1 || count > api.MaxMultipartParts {
		return 0, 0, objectstorage.ErrInvalid
	}
	return partSize, count, nil
}

func MultipartPartSize(upload state.ObjectMultipartUpload, part int32) (int64, error) {
	if part < 1 || part > upload.PartCount {
		return 0, objectstorage.ErrInvalid
	}
	offset := int64(part-1) * upload.PartSizeBytes
	return min(upload.PartSizeBytes, upload.SizeBytes-offset), nil
}

func ViewMultipartUpload(upload state.ObjectMultipartUpload) api.ObjectMultipartUpload {
	out := api.ObjectMultipartUpload{
		ID: upload.ID, Key: upload.Key, SizeBytes: upload.SizeBytes, PartSizeBytes: upload.PartSizeBytes,
		PartCount: upload.PartCount, ContentType: upload.ContentType, State: upload.State,
		CacheControl: upload.Metadata.CacheControl, ContentDisposition: upload.Metadata.ContentDisposition,
		ContentEncoding: upload.Metadata.ContentEncoding, ContentLanguage: upload.Metadata.ContentLanguage,
		Metadata: upload.Metadata.UserMetadata, Tags: upload.Metadata.Tags,
		ResumeFingerprint: upload.Metadata.ResumeFingerprint, ChecksumAlgorithm: upload.Checksum.Algorithm, IfMatch: upload.Metadata.IfMatch, IfNoneMatch: upload.Metadata.IfNoneMatch,
		ExpiresAt: upload.ExpiresAt, CreatedAt: upload.CreatedAt, CompletionErrorCode: upload.CompletionErrorCode,
		ETag: upload.CompletionETag, VersionID: upload.CompletionVersionID,
	}
	if upload.State == state.ObjectMultipartCompleted && upload.Checksum.Algorithm == "SHA256" {
		out.ChecksumSHA256 = upload.Checksum.Value
	}
	if !upload.Encryption.Empty() {
		selection := upload.Encryption.Clone().Selection
		out.Encryption = &selection
	}
	return out
}

func decodeMultipartCompletion(w http.ResponseWriter, r *http.Request, out any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20))
	d.DisallowUnknownFields()
	var extra any
	if d.Decode(out) != nil || d.Decode(&extra) != io.EOF {
		BucketProblem(w, objectstorage.ErrInvalid)
		return false
	}
	return true
}

func validateMultipartParts(parts []api.ObjectMultipartCompletedPart, count int32) error {
	if len(parts) != int(count) {
		return objectstorage.ErrInvalid
	}
	for i, part := range parts {
		if part.PartNumber != int32(i+1) || len(part.ETag) < 1 || len(part.ETag) > 256 || !utf8.ValidString(part.ETag) {
			return objectstorage.ErrInvalid
		}
		for _, c := range part.ETag {
			if c < 32 || c == 127 {
				return objectstorage.ErrInvalid
			}
		}
	}
	return nil
}

func (s *Service) multipartUploadStore(w http.ResponseWriter, r *http.Request, acct state.Account) (state.ObjectBucket, state.ObjectMultipartUploadStore, objectstorage.Provider, bool) {
	bucket, _, provider, ok := s.loadBucket(w, r, acct, true)
	if !ok {
		return state.ObjectBucket{}, nil, nil, false
	}
	if !s.AuthorizeBucketData(w, r, bucket, state.ObjectBucketPermissionWrite) {
		return state.ObjectBucket{}, nil, nil, false
	}
	store, ok := s.Host.Store().(state.ObjectMultipartUploadStore)
	if !ok {
		BucketProblem(w, objectstorage.ErrUnavailable)
		return state.ObjectBucket{}, nil, nil, false
	}
	return bucket, store, provider, true
}

func (s *Service) loadMultipartUpload(w http.ResponseWriter, r *http.Request, acct state.Account) (state.ObjectBucket, state.ObjectMultipartUpload, state.ObjectMultipartUploadStore, objectstorage.Provider, bool) {
	bucket, store, provider, ok := s.multipartUploadStore(w, r, acct)
	if !ok {
		return state.ObjectBucket{}, state.ObjectMultipartUpload{}, nil, nil, false
	}
	id := r.PathValue("upload")
	if _, err := uuid.Parse(id); err != nil {
		BucketProblem(w, state.ErrNotFound)
		return state.ObjectBucket{}, state.ObjectMultipartUpload{}, nil, nil, false
	}
	upload, err := store.GetObjectMultipartUpload(r.Context(), acct.ID, bucket.AppID, bucket.ID, id)
	if err != nil {
		BucketProblem(w, err)
		return state.ObjectBucket{}, state.ObjectMultipartUpload{}, nil, nil, false
	}
	return bucket, upload, store, provider, true
}

func (s *Service) CreateObjectMultipartUpload(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.ObjectStorageEnabled() {
		BucketProblem(w, ErrObjectStorageDisabled)
		return
	}
	bucket, store, _, ok := s.multipartUploadStore(w, r, acct)
	if !ok {
		return
	}
	var req api.CreateObjectMultipartUploadRequest
	// The maximum portable metadata map can exceed the ordinary control-body limit.
	if !decodeBucketRequestLimit(w, r, &req, api.MaxObjectMultipartMetadataRequestBytes) {
		return
	}
	upload, status, err := s.createControlMultipart(r.Context(), bucket, store, req)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	httpkit.WriteJSON(w, status, ViewMultipartUpload(upload))
}

func (s *Service) ListObjectMultipartUploads(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	bucket, store, _, ok := s.multipartUploadStore(w, r, acct)
	if !ok {
		return
	}
	limit := int64(100)
	var err error
	if raw := r.URL.Query().Get("limit"); raw != "" {
		limit, err = strconv.ParseInt(raw, 10, 32)
	}
	cursor := r.URL.Query().Get("cursor")
	if cursor != "" {
		if _, err = uuid.Parse(cursor); err != nil {
			BucketProblem(w, objectstorage.ErrInvalid)
			return
		}
	}
	if err != nil || limit < 1 || limit > 100 || len(cursor) > 64 {
		BucketProblem(w, objectstorage.ErrInvalid)
		return
	}
	rows, next, err := store.ListObjectMultipartUploads(r.Context(), acct.ID, bucket.AppID, bucket.ID, int32(limit), cursor)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	out := api.ObjectMultipartUploadList{Items: make([]api.ObjectMultipartUpload, 0, len(rows)), NextCursor: next}
	for _, row := range rows {
		out.Items = append(out.Items, ViewMultipartUpload(row))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func (s *Service) GetObjectMultipartUpload(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	_, upload, _, _, ok := s.loadMultipartUpload(w, r, acct)
	if ok {
		httpkit.WriteJSON(w, http.StatusOK, ViewMultipartUpload(upload))
	}
}

func (s *Service) ListObjectMultipartParts(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	bucket, upload, _, provider, ok := s.loadMultipartUpload(w, r, acct)
	if !ok {
		return
	}
	if upload.State != state.ObjectMultipartActive && !state.ObjectMultipartIsCompleting(upload.State) && upload.State != state.ObjectMultipartAborting {
		BucketProblem(w, state.ErrConflict)
		return
	}
	marker, limit, err := objectMultipartPartListQuery(w, r)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	page, err := s.controlMultipartPartPage(r.Context(), bucket, upload, provider, marker, limit)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	out := api.ObjectMultipartPartList{Items: make([]api.ObjectMultipartPart, 0, len(page.Items)), NextPartNumberMarker: page.NextPartNumberMarker}
	for _, part := range page.Items {
		out.Items = append(out.Items, api.ObjectMultipartPart{PartNumber: part.PartNumber, ETag: part.ETag, SizeBytes: part.SizeBytes, LastModified: part.LastModified, ChecksumSHA256: controlMultipartPartSHA256(upload, part)})
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func objectMultipartPartListQuery(w http.ResponseWriter, r *http.Request) (int32, int32, error) {
	if _, err := readObjectLockControlBody(w, r, 0); err != nil {
		return 0, 0, err
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return 0, 0, objectstorage.ErrInvalid
	}
	marker, limit := int32(0), int32(api.MaxObjectS3ListItems)
	for name, values := range q {
		if len(values) != 1 || values[0] == "" {
			return 0, 0, objectstorage.ErrInvalid
		}
		n, err := strconv.ParseInt(values[0], 10, 32)
		if err != nil {
			return 0, 0, objectstorage.ErrInvalid
		}
		switch name {
		case "part_number_marker":
			if n < 0 || n > api.MaxMultipartParts {
				return 0, 0, objectstorage.ErrInvalid
			}
			marker = int32(n)
		case "limit":
			if n < 1 || n > api.MaxObjectS3ListItems {
				return 0, 0, objectstorage.ErrInvalid
			}
			limit = int32(n)
		default:
			return 0, 0, objectstorage.ErrInvalid
		}
	}
	return marker, limit, nil
}

func (s *Service) SignObjectMultipartPart(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.ObjectStorageEnabled() {
		BucketProblem(w, ErrObjectStorageDisabled)
		return
	}
	bucket, upload, _, _, ok := s.loadMultipartUpload(w, r, acct)
	if !ok {
		return
	}
	part, ok := prepareObjectMultipartPartSign(w, r, upload)
	if !ok {
		return
	}
	out, err := s.issueObjectMultipartPartURL(r, bucket, upload, part)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func prepareObjectMultipartPartSign(w http.ResponseWriter, r *http.Request, upload state.ObjectMultipartUpload) (objectstorage.MultipartPartRequest, bool) {
	if upload.State != state.ObjectMultipartActive || !upload.ExpiresAt.After(time.Now()) {
		BucketProblem(w, state.ErrConflict)
		return objectstorage.MultipartPartRequest{}, false
	}
	part64, err := strconv.ParseInt(r.PathValue("part"), 10, 32)
	if err != nil {
		BucketProblem(w, objectstorage.ErrInvalid)
		return objectstorage.MultipartPartRequest{}, false
	}
	part := int32(part64)
	partBytes, err := MultipartPartSize(upload, part)
	if err != nil {
		BucketProblem(w, err)
		return objectstorage.MultipartPartRequest{}, false
	}
	var req api.ObjectMultipartPartSignRequest
	if !decodeBucketRequest(w, r, &req) {
		return objectstorage.MultipartPartRequest{}, false
	}
	if req.ExpiresIn < 0 || req.ExpiresIn > api.MaxObjectSignedURLExpiresSeconds || !validControlMultipartChecksum(upload, req.ChecksumSHA256) {
		BucketProblem(w, objectstorage.ErrInvalid)
		return objectstorage.MultipartPartRequest{}, false
	}
	return objectstorage.MultipartPartRequest{
		Key: upload.Key, ProviderUploadID: upload.ProviderUploadID, PartNumber: part, SizeBytes: partBytes, ExpiresIn: req.ExpiresIn,
		Checksum: objectchecksum.Digest{Policy: upload.Checksum.Policy, Value: req.ChecksumSHA256},
	}, true
}

func (s *Service) CompleteObjectMultipartUpload(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	bucket, upload, store, provider, ok := s.loadMultipartUpload(w, r, acct)
	if !ok {
		return
	}
	var req api.CompleteObjectMultipartUploadRequest
	if !decodeMultipartCompletion(w, r, &req) {
		return
	}
	if err := validateMultipartParts(req.Parts, upload.PartCount); err != nil {
		BucketProblem(w, err)
		return
	}
	for _, part := range req.Parts {
		if !validControlMultipartChecksum(upload, part.ChecksumSHA256) {
			BucketProblem(w, objectstorage.ErrInvalid)
			return
		}
	}
	failure := objectstorage.MultipartCompletionFailure(upload.CompletionErrorCode)
	if (state.ObjectMultipartIsCompleting(upload.State) || upload.State == state.ObjectMultipartCompleted || failure != nil) && !slices.Equal(upload.Parts, req.Parts) {
		BucketProblem(w, state.ErrConflict)
		return
	}
	if failure != nil {
		BucketProblem(w, failure)
		return
	}
	if upload.State == state.ObjectMultipartCompleted {
		httpkit.WriteJSON(w, http.StatusOK, ViewMultipartUpload(upload))
		return
	}
	if upload.State == state.ObjectMultipartAborted || upload.State == state.ObjectMultipartAborting {
		BucketProblem(w, state.ErrConflict)
		return
	}

	token := uuid.NewString()
	var claimed state.ObjectMultipartUpload
	var err error
	conditions := upload.Metadata.WriteConditions()
	if !upload.Checksum.Empty() || upload.State == state.ObjectMultipartActive && !conditions.Empty() {
		transfers, ok := store.(state.ObjectMultipartTransferStore)
		if !ok {
			BucketProblem(w, objectstorage.ErrUnsupported)
			return
		}
		upload.CompletionConditions = conditions
		if !upload.Checksum.Empty() && upload.State == state.ObjectMultipartActive {
			upload.Checksum, err = s.verifyControlMultipartParts(r.Context(), bucket, upload, provider, req.Parts)
			if err != nil {
				BucketProblem(w, err)
				return
			}
		}
		claimed, err = transfers.PrepareObjectMultipartCompletion(r.Context(), upload, token, upload.SizeBytes, req.Parts, s.Host.ObjectStorage().Accounting)
	} else {
		operation := state.ObjectMultipartCompleting
		if upload.State == state.ObjectMultipartCompletingConditional {
			operation = upload.State
		}
		claimed, err = store.ClaimObjectMultipartUpload(r.Context(), acct.ID, bucket.AppID, bucket.ID, upload.ID, token, operation, req.Parts, false)
	}
	if err != nil {
		BucketProblem(w, err)
		return
	}
	if err = s.ExecuteObjectMultipartOperation(r.Context(), store, bucket, claimed); err != nil {
		BucketProblem(w, err)
		return
	}
	completed, err := store.GetObjectMultipartUpload(r.Context(), acct.ID, bucket.AppID, bucket.ID, upload.ID)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, ViewMultipartUpload(completed))
}

func (s *Service) AbortObjectMultipartUpload(w http.ResponseWriter, r *http.Request, acct state.Account) {
	bucket, upload, store, _, ok := s.loadMultipartUpload(w, r, acct)
	if !ok {
		return
	}
	if upload.State == state.ObjectMultipartAborted {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if upload.State == state.ObjectMultipartCompleted || state.ObjectMultipartIsCompleting(upload.State) {
		BucketProblem(w, state.ErrConflict)
		return
	}
	if upload.State == state.ObjectMultipartInitiating {
		claimed, err := store.ClaimObjectMultipartUpload(r.Context(), acct.ID, bucket.AppID, bucket.ID, upload.ID, uuid.NewString(), state.ObjectMultipartInitiating, nil, false)
		if err != nil {
			BucketProblem(w, err)
			return
		}
		if err = s.ExecuteObjectMultipartOperation(r.Context(), store, bucket, claimed); err != nil {
			BucketProblem(w, err)
			return
		}
		upload, err = store.GetObjectMultipartUpload(r.Context(), acct.ID, bucket.AppID, bucket.ID, upload.ID)
		if err != nil {
			BucketProblem(w, err)
			return
		}
	}
	claimed, err := store.ClaimObjectMultipartUpload(r.Context(), acct.ID, bucket.AppID, bucket.ID, upload.ID, uuid.NewString(), state.ObjectMultipartAborting, nil, false)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	if err = s.ExecuteObjectMultipartOperation(r.Context(), store, bucket, claimed); err != nil {
		BucketProblem(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) ExecuteObjectMultipartOperation(ctx context.Context, store state.ObjectMultipartUploadStore, bucket state.ObjectBucket, upload state.ObjectMultipartUpload) error {
	callCtx, cancel := context.WithTimeout(ctx, api.ObjectMultipartOperationTimeout)
	defer cancel()
	backend, err := s.Host.ObjectStorage().Resolve(bucket.BackendID, bucket.BackendFingerprint)
	if err != nil {
		err = objectstorage.ErrConfiguration
	} else {
		switch upload.State {
		case state.ObjectMultipartInitiating:
			var providerID string
			providerID, err = s.EnsureAdmittedObjectMultipart(callCtx, store, backend.Provider, bucket, upload, objectstorage.MultipartCreateRequest{Checksum: upload.Checksum.Policy,
				SessionID: upload.ID, Key: upload.Key, SizeBytes: upload.SizeBytes,
				Metadata: objectstorage.ObjectMetadata{
					ContentType: upload.ContentType, CacheControl: upload.Metadata.CacheControl,
					ContentDisposition: upload.Metadata.ContentDisposition, ContentEncoding: upload.Metadata.ContentEncoding,
					ContentLanguage: upload.Metadata.ContentLanguage, Metadata: upload.Metadata.UserMetadata, Tags: upload.Metadata.Tags,
				},
			})
			if err == nil {
				err = finishObjectMultipartOperation(ctx, func(finishCtx context.Context) error {
					return store.ActivateObjectMultipartUpload(finishCtx, upload.ID, upload.LeaseToken, providerID)
				})
			}
		case state.ObjectMultipartCompleting, state.ObjectMultipartCompletingConditional:
			if _, capable := backend.Provider.(objectstorage.MultipartResultCompleter); capable || !upload.Encryption.Empty() {
				return s.executeObjectMultipartResult(callCtx, store, bucket, upload, backend.Provider)
			}
			if guards, ok := store.(state.ObjectMultipartRepairGuardStore); ok && !upload.CompletionConditions.Empty() {
				var guard *state.ObjectMultipartRepairGuard
				guard, err = guards.ObjectMultipartRepairGuard(callCtx, upload)
				if err != nil {
					break
				}
				if guard != nil {
					err = objectstorage.ErrUnsupported
					break
				}
			}
			parts := make([]objectstorage.CompletedPart, 0, len(upload.Parts))
			for _, part := range upload.Parts {
				parts = append(parts, objectstorage.CompletedPart{PartNumber: part.PartNumber, ETag: part.ETag})
			}
			err = objectstorageactivity.RunMultipart(callCtx, s.Host.Store(), store, bucket, upload, func(mutationCtx context.Context) error {
				return objectstorage.CompleteMultipart(mutationCtx, backend.Provider, bucket.PhysicalName, objectstorage.MultipartCompleteRequest{
					SessionID: upload.ID, Key: upload.Key, ProviderUploadID: upload.ProviderUploadID, SizeBytes: upload.SizeBytes, Parts: parts,
				}, upload.CompletionConditions)
			})
			if err == nil {
				err = finishObjectMultipartOperation(ctx, func(finishCtx context.Context) error {
					return store.FinishObjectMultipartUpload(finishCtx, upload.ID, upload.LeaseToken, state.ObjectMultipartCompleted)
				})
			}
		case state.ObjectMultipartAborting:
			err = s.executeObjectMultipartAbort(callCtx, store, bucket, upload, backend.Provider)
		default:
			err = state.ErrConflict
		}
	}
	if code := objectstorage.MultipartCompletionFailureCode(err); code != "" && upload.State == state.ObjectMultipartCompletingConditional {
		transfers, ok := store.(state.ObjectMultipartTransferStore)
		if !ok {
			return objectstorage.ErrConfiguration
		}
		if rejectErr := finishObjectMultipartOperation(ctx, func(finishCtx context.Context) error {
			return transfers.RejectObjectMultipartCompletion(finishCtx, upload.ID, upload.LeaseToken, code)
		}); rejectErr != nil {
			return rejectErr
		}
		s.Host.EmitAudit(ctx, "object_storage.multipart_completion_rejected", &upload.AccountID, map[string]any{"app_id": upload.AppID, "bucket_id": upload.BucketID, "upload_id": upload.ID, "error_code": code})
		return err
	}
	if err != nil && !errors.Is(err, state.ErrConflict) {
		return s.retryObjectMultipartOperation(ctx, store, upload, err)
	}
	if err == nil {
		var event string
		switch upload.State {
		case state.ObjectMultipartCompleting, state.ObjectMultipartCompletingConditional:
			event = "object_storage.multipart_upload_completed"
		case state.ObjectMultipartAborting:
			event = "object_storage.multipart_upload_aborted"
		default:
			event = "object_storage.multipart_upload_started"
		}
		s.Host.EmitAudit(ctx, event, &upload.AccountID, map[string]any{"app_id": upload.AppID, "bucket_id": upload.BucketID, "upload_id": upload.ID})
	}
	return err
}

func finishObjectMultipartOperation(ctx context.Context, finish func(context.Context) error) error {
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), api.ObjectUploadSettlementTimeout)
	defer cancel()
	return finish(finishCtx)
}

func (s *Service) retryObjectMultipartOperation(ctx context.Context, store state.ObjectMultipartUploadStore, upload state.ObjectMultipartUpload, cause error) error {
	code, delay := ObjectRetryPolicy(cause, upload.AttemptCount)
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), api.ObjectUploadSettlementTimeout)
	defer cancel()
	if err := store.RetryObjectMultipartUpload(finishCtx, upload.ID, upload.LeaseToken, code, delay); err != nil {
		return err
	}
	s.Host.Logger().Warn("object storage multipart operation deferred", "bucket_id", upload.BucketID, "upload_id", upload.ID, "operation", upload.State, "error_code", code, "attempt", upload.AttemptCount, "retry_in", delay, "needs_attention", upload.AttemptCount >= 5 || code == "configuration" || code == "invalid")
	return cause
}

func (s *Service) executeObjectMultipartAbort(ctx context.Context, store state.ObjectMultipartUploadStore, bucket state.ObjectBucket, u state.ObjectMultipartUpload, provider objectstorage.Provider) error {
	request := objectstorage.MultipartAbortRequest{Key: u.Key, ProviderUploadID: u.ProviderUploadID}
	if err := objectstorageactivity.RunMultipart(ctx, s.Host.Store(), store, bucket, u, func(mutationCtx context.Context) error {
		return provider.AbortMultipartUpload(mutationCtx, bucket.PhysicalName, request)
	}); err != nil {
		return err
	}
	transfers, ok := store.(state.ObjectMultipartTransferStore)
	if !ok {
		return objectstorage.ErrConfiguration
	}
	ready, err := transfers.ObjectMultipartAbortReady(ctx, u.ID, u.LeaseToken)
	if err != nil {
		return err
	}
	verified := false
	if settler, ok := store.(state.ObjectMultipartAbandonedPartSettler); !ready && ok {
		// A part the client abandoned mid-transfer stays uncertain and
		// would hold the abort forever. The verified native abort proves
		// it wrote nothing once its transfer window has passed.
		if err = objectstorage.VerifyMultipartAbort(ctx, provider, bucket.PhysicalName, request); err != nil {
			return err
		}
		verified = true
		if _, err = settler.SettleAbandonedObjectMultipartPartWriters(ctx, u.ID, u.LeaseToken); err != nil {
			return err
		}
		if ready, err = transfers.ObjectMultipartAbortReady(ctx, u.ID, u.LeaseToken); err != nil {
			return err
		}
	}
	if !ready {
		return objectstorage.ErrConflict
	}
	if !verified {
		if err = objectstorage.VerifyMultipartAbort(ctx, provider, bucket.PhysicalName, request); err != nil {
			return err
		}
	}
	err = finishObjectMultipartOperation(ctx, func(finishCtx context.Context) error {
		return transfers.FinishVerifiedObjectMultipartAbort(finishCtx, u.ID, u.LeaseToken)
	})
	return err
}
