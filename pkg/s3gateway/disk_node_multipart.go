package s3gateway

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
	"github.com/onebox-faas/faas/pkg/objectmultipart"
	"github.com/onebox-faas/faas/pkg/objectnode"
	"github.com/onebox-faas/faas/pkg/objectrecovery"
	"github.com/onebox-faas/faas/pkg/objectstorage"
)

func diskMultipartQuery(q url.Values, allowed ...string) bool {
	if !queryKeysOnly(q, allowed...) {
		return false
	}
	for _, values := range q {
		if len(values) != 1 {
			return false
		}
	}
	return true
}

func (h *DiskHandler) multipart(w *replicaResponse, r *http.Request, bucket, key, payload, requestID string) {
	q := operationQuery(r.URL.Query())
	if q.Has("uploads") && r.Method == http.MethodPost && diskMultipartQuery(q, "uploads") {
		h.createMultipart(w, r, bucket, key, payload, requestID)
		return
	}
	if !q.Has("uploadId") || q.Get("uploadId") == "" {
		h.unsupported(w, r, requestID)
		return
	}
	uploadID := q.Get("uploadId")
	switch {
	case r.Method == http.MethodPut && diskMultipartQuery(q, "uploadId", "partNumber") && q.Has("partNumber"):
		h.uploadPart(w, r, bucket, key, uploadID, payload, requestID)
	case r.Method == http.MethodGet && diskMultipartQuery(q, "uploadId", "part-number-marker", "max-parts"):
		h.listParts(w, r, bucket, key, uploadID, requestID)
	case r.Method == http.MethodPost && diskMultipartQuery(q, "uploadId"):
		h.completeMultipart(w, r, bucket, key, uploadID, payload, requestID)
	case r.Method == http.MethodDelete && diskMultipartQuery(q, "uploadId"):
		if r.Header.Get("If-Match") != "" || r.Header.Get("If-None-Match") != "" {
			h.unsupported(w, r, requestID)
			return
		}
		if _, err := readVerifiedRequestBody(w, r, payload, 0); err != nil {
			h.failure(w, r, requestID, objectnode.ErrInvalid)
			return
		}
		commit, err := h.config.Store.AbortMultipartWithReplicaCommit(bucket, key, uploadID)
		if err != nil {
			h.failure(w, r, requestID, err)
			return
		}
		w.writeHeader(r.Context(), http.StatusNoContent, func(ctx context.Context) error {
			return h.config.Store.WaitForReplicaCommit(ctx, commit)
		})
	default:
		h.unsupported(w, r, requestID)
	}
}

func (h *DiskHandler) createMultipart(w *replicaResponse, r *http.Request, bucket, key, payload, id string) {
	if _, err := readVerifiedRequestBody(w, r, payload, 0); err != nil {
		h.failure(w, r, id, objectnode.ErrInvalid)
		return
	}
	policy, err := objectchecksum.NewPolicy(headerOrQueryValue(r, "X-Amz-Checksum-Algorithm"), headerOrQueryValue(r, "X-Amz-Checksum-Type"))
	if err != nil {
		h.failure(w, r, id, objectnode.ErrInvalid)
		return
	}
	options, err := diskPutOptions(r, "UNSIGNED-PAYLOAD")
	if err != nil || options.IfMatch != "" || options.IfNoneMatch != "" || options.ChecksumAlgorithm != "" {
		h.failure(w, r, id, objectnode.ErrInvalid)
		return
	}
	u, commit, err := h.config.Store.CreateMultipartWithReplicaCommit(bucket, key, objectnode.MultipartOptions{Headers: options.Headers, Checksum: policy, MaxBytes: h.config.MaxMultipartBytes})
	if err != nil {
		h.failure(w, r, id, err)
		return
	}
	if !policy.Empty() {
		w.Header().Set("X-Amz-Checksum-Algorithm", policy.Algorithm)
		w.Header().Set("X-Amz-Checksum-Type", policy.Type)
	}
	w.Header().Set("Content-Type", "application/xml")
	w.Header().Set("x-amz-request-id", id)
	w.writeHeader(r.Context(), http.StatusOK, func(ctx context.Context) error {
		return h.config.Store.WaitForReplicaCommit(ctx, commit)
	})
	if !w.failed {
		writeS3XMLBody(w, initiateMultipartResult{XMLNS: s3XMLNamespace, Bucket: bucket, Key: key, UploadID: u.ID})
	}
}

func (h *DiskHandler) uploadPart(w *replicaResponse, r *http.Request, bucket, key, uploadID, payload, id string) {
	number, err := strconv.ParseInt(r.URL.Query().Get("partNumber"), 10, 32)
	if err != nil || number < 1 || number > api.MaxMultipartParts {
		h.failure(w, r, id, objectnode.ErrInvalid)
		return
	}
	if diskMultipartCopyRequest(r) {
		h.copyPart(w, r, bucket, key, uploadID, int32(number), payload, id)
		return
	}
	if r.ContentLength < 0 {
		h.failure(w, r, id, objectnode.ErrInvalid)
		return
	}
	if r.ContentLength > h.config.MaxPartBytes {
		writeS3Error(w, 413, "EntityTooLarge", "The part exceeds this node's part limit.", r.URL.Path, id)
		return
	}
	options, err := diskPutOptions(r, payload)
	if err != nil {
		h.failure(w, r, id, err)
		return
	}
	for name := range options.Headers {
		if strings.HasPrefix(strings.ToLower(name), "x-amz-meta-") {
			h.failure(w, r, id, objectnode.ErrInvalid)
			return
		}
	}
	options.Headers = nil
	options.MultipartPartAttempt = r.Header.Get(objectrecovery.MultipartPartAttemptHeader)
	if !h.reserve(r.ContentLength) {
		h.writeMultipartPartCapacityFailure(w, r, bucket, key, uploadID, int32(number), options.MultipartPartAttempt, id)
		return
	}
	defer h.release(r.ContentLength)
	part, commit, err := h.config.Store.UploadPartWithReplicaCommit(r.Context(), bucket, key, uploadID, int32(number), r.Body, r.ContentLength, options)
	if err != nil {
		h.writeMultipartPartFailure(w, r, id, err, commit)
		return
	}
	w.Header().Set("ETag", part.Object.ETag)
	if part.Object.ChecksumAlgorithm != "" {
		w.Header().Set("X-Amz-Checksum-"+part.Object.ChecksumAlgorithm, part.Object.Checksum)
	}
	w.writeHeader(r.Context(), http.StatusOK, func(ctx context.Context) error {
		return h.config.Store.WaitForReplicaCommit(ctx, commit)
	})
}

func (h *DiskHandler) copyPart(w *replicaResponse, r *http.Request, bucket, key, uploadID string, number int32, payload, id string) {
	source, err := parseCopySource(r.Header.Get("X-Amz-Copy-Source"))
	if err != nil {
		h.failure(w, r, id, objectnode.ErrInvalid)
		return
	}
	cross := source.Bucket != bucket
	placement := diskCopyPlacementFrom(r)
	attempt := r.Header.Get(objectrecovery.MultipartPartAttemptHeader)
	if source.VersionID != "" || cross && (attempt == "" || !placement.complete()) {
		h.unsupported(w, r, id)
		return
	}
	rangeHeader := r.Header.Get("X-Amz-Copy-Source-Range")
	interval, err := objectstorage.ParseCopySourceRange(rangeHeader)
	conditions, valid := copySourceConditions(r)
	if err != nil || !valid || interval == nil && r.Header.Values("X-Amz-Copy-Source-Range") != nil {
		h.failure(w, r, id, objectnode.ErrInvalid)
		return
	}
	if _, err := readVerifiedRequestBody(w, r, payload, 0); err != nil {
		h.failure(w, r, id, objectnode.ErrInvalid)
		return
	}
	u, err := h.config.Store.MultipartInfo(bucket, key, uploadID)
	if err != nil {
		h.failure(w, r, id, err)
		return
	}
	o, file, boundSource, err := h.openDiskCopySource(source, bucket, placement)
	if err != nil {
		h.failure(w, r, id, err)
		return
	}
	defer func() { _ = file.Close() }()
	if err := checkDiskCopySource(o, r.Header.Get(objectrecovery.CopySourceIDHeader), conditions); err != nil {
		h.failure(w, r, id, err)
		return
	}
	size, err := objectstorage.MultipartCopySize(objectstorage.CopySourceSnapshot{SizeBytes: o.Size}, interval)
	if err != nil {
		h.failure(w, r, id, objectnode.ErrInvalid)
		return
	}
	if size > h.config.MaxPartBytes {
		writeS3Error(w, 413, "EntityTooLarge", "The part exceeds this node's part limit.", r.URL.Path, id)
		return
	}
	if !h.reserve(size) {
		h.writeMultipartPartCapacityFailure(w, r, bucket, key, uploadID, number, attempt, id)
		return
	}
	defer h.release(size)
	var first int64
	if interval != nil {
		first = interval.First
	}
	options := objectnode.PutOptions{
		MultipartPartAttempt: attempt,
		MultipartCopySource:  &objectrecovery.MultipartPartCopySource{ObjectID: o.ID, Key: source.Key, First: first, Size: size},
		ChecksumAlgorithm:    u.Checksum.Algorithm,
	}
	if cross {
		options.ObjectCopySource = &boundSource
		options.MultipartCopySource.Bucket = boundSource.Bucket
		options.MultipartCopySource.BucketGeneration = boundSource.BucketGeneration
	}
	part, commit, err := h.config.Store.UploadPartWithReplicaCommit(r.Context(), bucket, key, uploadID, number, io.NewSectionReader(file, first, size), size, options)
	if err != nil {
		h.writeMultipartPartFailure(w, r, id, err, commit)
		return
	}
	digest := objectchecksum.Digest{Policy: u.Checksum, Value: part.Object.Checksum}
	w.writeSnapshotXML(r.Context(), commit, copyMultipartPartResult{
		checksumXML: checksumXMLFor(digest), XMLNS: s3XMLNamespace, ETag: part.Object.ETag,
		LastModified: part.Object.Modified.Format(time.RFC3339Nano),
	})
}

func (h *DiskHandler) writeMultipartPartCapacityFailure(w *replicaResponse, r *http.Request, bucket, key, uploadID string, number int32, attempt, id string) {
	commit, err := h.config.Store.CheckMultipartPartWriteClosure(bucket, key, uploadID, number, attempt)
	if errors.Is(err, objectnode.ErrPartWritesClosed) || errors.Is(err, objectnode.ErrReceiptReuse) {
		h.writeMultipartPartFailure(w, r, id, err, commit)
		return
	}
	h.failure(w, r, id, objectnode.ErrCapacity)
}

func (h *DiskHandler) writeMultipartPartFailure(w *replicaResponse, r *http.Request, id string, err error, commit objectnode.ReplicaCommit) {
	if errors.Is(err, objectnode.ErrPartWritesClosed) {
		if waitErr := h.awaitReplica(r.Context(), func(ctx context.Context) error {
			return h.config.Store.WaitForReplicaCommit(ctx, commit)
		}); waitErr != nil {
			h.failure(w, r, id, waitErr)
			return
		}
		if attempt := r.Header.Get(objectrecovery.MultipartPartAttemptHeader); attempt != "" {
			w.Header().Set(objectrecovery.RejectedMultipartPartAttemptHeader, attempt)
		}
	}
	h.failure(w, r, id, err)
}

func (h *DiskHandler) completeMultipart(w *replicaResponse, r *http.Request, bucket, key, uploadID, payload, id string) {
	u, err := h.config.Store.MultipartInfo(bucket, key, uploadID)
	if err != nil {
		h.failure(w, r, id, err)
		return
	}
	request, err := diskCompletionRequest(w, r, payload, u.Checksum)
	var o objectnode.Object
	var commit objectnode.ReplicaCommit
	if err == nil {
		o, commit, err = h.config.Store.CompleteMultipartWithAssemblyReservation(r.Context(), bucket, key, uploadID, request, func(size int64) (func(), error) {
			if !h.reserveBytes(size, api.MaxObjectUploadBytes) {
				return nil, objectnode.ErrCapacity
			}
			return func() { h.release(size) }, nil
		})
	}
	// Preparation and assembly honor cancellation before publication. After publication,
	// the response gate handles a canceled replica wait as durability pending.
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		writeS3Error(w, http.StatusRequestTimeout, "RequestTimeout",
			"Multipart completion was interrupted before publication. Retry with the same upload ID and part manifest.", r.URL.Path, id)
		return
	}
	if err != nil {
		var rejected *objectnode.MultipartAssemblyNotStarted
		if attempt := r.Header.Get(objectstorage.OwnedNodeMultipartAttemptHeader); attempt != "" && errors.As(err, &rejected) {
			w.Header().Set(objectstorage.OwnedNodeMultipartAttemptHeader, attempt)
			w.Header().Set(objectstorage.OwnedNodeMultipartManifestHeader, rejected.ManifestHash)
		}
		w.writeMutationFailure(r.Context(), err, commit)
		return
	}
	digest := objectchecksum.Digest{Policy: objectchecksum.Policy{Algorithm: o.ChecksumAlgorithm, Type: o.ChecksumType}, Value: o.Checksum}
	writeChecksumHeaders(w.Header(), digest, true)
	w.Header().Set("ETag", o.ETag)
	w.Header().Set("Content-Type", "application/xml")
	w.Header().Set("x-amz-request-id", id)
	w.writeHeader(r.Context(), http.StatusOK, func(ctx context.Context) error {
		return h.config.Store.WaitForReplicaCommit(ctx, commit)
	})
	if !w.failed {
		writeS3XMLBody(w, completeMultipartResult{XMLNS: s3XMLNamespace, Bucket: bucket, Key: key, ETag: o.ETag, checksumXML: checksumXMLFor(digest), ChecksumType: digest.Type})
	}
}

func diskCompletionRequest(w http.ResponseWriter, r *http.Request, payload string, policy objectchecksum.Policy) (objectnode.MultipartCompletion, error) {
	request := objectnode.MultipartCompletion{IfMatch: r.Header.Get("If-Match"), IfNoneMatch: r.Header.Get("If-None-Match")}
	clone := r.Clone(r.Context())
	for _, name := range awsChecksumHeaderNames {
		clone.Header.Del(name)
	}
	body, err := readVerifiedRequestBody(w, clone, payload, api.MaxObjectMultipartCheckpointBytes)
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return request, err
	}
	if err != nil {
		return request, objectnode.ErrDigest
	}
	var input completeMultipartUploadRequest
	decoder := xml.NewDecoder(bytes.NewReader(body)) // #nosec G709 -- Bounded fixed S3 XML schema, no external entity resolution.
	if err = decoder.Decode(&input); err != nil || len(input.Parts) < 1 || len(input.Parts) > api.MaxMultipartParts {
		return request, objectnode.ErrInvalid
	}
	var extra any
	if err = decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return request, objectnode.ErrInvalid
	}
	for _, part := range input.Parts {
		value, err := part.selected(policy)
		if err != nil {
			return request, objectnode.ErrInvalidPart
		}
		request.Parts = append(request.Parts, objectmultipart.Part{PartNumber: part.PartNumber, ETag: part.ETag, Checksum: value})
	}
	if kind := r.Header.Get("X-Amz-Checksum-Type"); kind != "" && kind != policy.Type {
		return request, objectnode.ErrInvalid
	}
	for _, algorithm := range []string{"CRC32", "CRC32C", "CRC64NVME", "SHA1", "SHA256"} {
		if value := r.Header.Get("X-Amz-Checksum-" + algorithm); value != "" {
			if algorithm != policy.Algorithm || !request.Checksum.Empty() {
				return request, objectnode.ErrInvalid
			}
			request.Checksum = objectchecksum.Digest{Policy: policy, Value: value}
		}
	}
	if size := r.Header.Get("X-Amz-Mp-Object-Size"); size != "" {
		n, err := strconv.ParseInt(size, 10, 64)
		if err != nil || n < 0 || n > api.MaxObjectUploadBytes {
			return request, objectnode.ErrInvalid
		}
		request.ExpectedSize = &n
	}
	return request, nil
}
