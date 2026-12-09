package s3gateway

import (
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/objectchecksum"
	"github.com/onebox-faas/faas/pkg/objectnode"
	"github.com/onebox-faas/faas/pkg/objectrecovery"
	"github.com/onebox-faas/faas/pkg/objectstorage"
)

func diskObjectCopyRequest(r *http.Request) bool {
	if r.Method != http.MethodPut || r.Header.Get("X-Amz-Copy-Source") == "" {
		return false
	}
	_, key, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	return ok && key != "" && len(operationQuery(r.URL.Query())) == 0
}

func diskSignedCopyPlacementHeaders(r *http.Request, signed string, presigned bool) error {
	names := strings.Split(signed, ";")
	placementHead := r.Header.Values(objectrecovery.CopyDestinationBucketHeader)
	sourceGeneration := r.Header.Values(objectrecovery.CopySourceBucketGenerationHeader)
	destinationGeneration := r.Header.Values(objectrecovery.CopyDestinationBucketGenerationHeader)
	if placementHead != nil {
		bucket, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		if presigned || !slices.Contains(names, strings.ToLower(objectrecovery.CopyDestinationBucketHeader)) ||
			len(placementHead) != 1 || r.Method != http.MethodHead || key == "" || len(operationQuery(r.URL.Query())) != 0 ||
			r.Header.Get(objectrecovery.CopySourceIDHeader) != objectrecovery.CopySourceIDSnapshot ||
			!objectnode.ValidBucket(placementHead[0]) || bucket == placementHead[0] {
			return errSignature
		}
	}
	if sourceGeneration != nil || destinationGeneration != nil {
		if presigned || (!diskObjectCopyRequest(r) && !diskMultipartCopyRequest(r)) || !objectrecovery.ValidPartAttempt(r.Header.Get(objectrecovery.CopySourceIDHeader)) ||
			len(sourceGeneration) != 1 || len(destinationGeneration) != 1 ||
			!slices.Contains(names, strings.ToLower(objectrecovery.CopySourceBucketGenerationHeader)) ||
			!slices.Contains(names, strings.ToLower(objectrecovery.CopyDestinationBucketGenerationHeader)) ||
			!objectrecovery.ValidPartAttempt(sourceGeneration[0]) || !objectrecovery.ValidPartAttempt(destinationGeneration[0]) {
			return errSignature
		}
	}
	return nil
}

func diskObjectMetadataHeader(name string) bool {
	switch name {
	case "cache-control", "content-disposition", "content-encoding", "content-language", "content-type", "expires":
		return true
	}
	return false
}

func checkDiskCopySource(o objectnode.Object, expected string, conditions objectstorage.CopySourceConditions) error {
	if expected != "" && o.ID != expected {
		return objectnode.ErrPrecondition
	}
	snapshot := objectstorage.CopySourceSnapshot{OwnedObjectID: o.ID, ETag: o.ETag, SizeBytes: o.Size, LastModified: o.Modified}
	err := conditions.Check(snapshot)
	if errors.Is(err, objectstorage.ErrPreconditionFailed) {
		return objectnode.ErrPrecondition
	}
	return err
}

type diskCopyPlacement struct {
	sourceGeneration, destinationGeneration string
}

func diskCopyPlacementFrom(r *http.Request) diskCopyPlacement {
	return diskCopyPlacement{
		sourceGeneration:      r.Header.Get(objectrecovery.CopySourceBucketGenerationHeader),
		destinationGeneration: r.Header.Get(objectrecovery.CopyDestinationBucketGenerationHeader),
	}
}

func (p diskCopyPlacement) complete() bool {
	return p.sourceGeneration != "" && p.destinationGeneration != ""
}

func (h *DiskHandler) openDiskCopySource(source gatewayCopySource, bucket string, placement diskCopyPlacement) (objectnode.Object, *os.File, objectnode.ObjectCopySource, error) {
	if source.Bucket == bucket {
		if placement != (diskCopyPlacement{}) {
			return objectnode.Object{}, nil, objectnode.ObjectCopySource{}, objectnode.ErrInvalid
		}
		return h.config.Store.OpenCopySource(bucket, source.Key)
	}
	// Both generations and the immutable source file come from one catalog
	// read. The store checks the generations again at publication.
	o, file, bound, _, err := h.config.Store.OpenCopySourceForDestination(source.Bucket, source.Key, bucket)
	if err != nil {
		return o, nil, bound, err
	}
	if placement.sourceGeneration != bound.BucketGeneration || placement.destinationGeneration != bound.DestinationGeneration {
		_ = file.Close()
		return objectnode.Object{}, nil, objectnode.ObjectCopySource{}, objectnode.ErrPrecondition
	}
	return o, file, bound, nil
}

func (h *DiskHandler) copyObject(w *replicaResponse, r *http.Request, bucket, key, payload, id string) {
	source, err := parseCopySource(r.Header.Get("X-Amz-Copy-Source"))
	if err != nil {
		h.failure(w, r, id, objectnode.ErrInvalid)
		return
	}
	if source.VersionID != "" || r.Header.Get("X-Amz-Storage-Class") != "" && r.Header.Get("X-Amz-Storage-Class") != "STANDARD" {
		h.unsupported(w, r, id)
		return
	}
	req := requestContext{requestID: id}
	directive, ok := copyDirective(w, r, req, "X-Amz-Metadata-Directive")
	if !ok {
		return
	}
	if _, ok := copyDirective(w, r, req, "X-Amz-Tagging-Directive"); !ok {
		return
	}
	cross := source.Bucket != bucket
	if directive == "COPY" && !cross && source.Key == key {
		writeS3Error(w, http.StatusBadRequest, "InvalidRequest", "Copying an object onto itself requires replacement metadata.", r.URL.Path, id)
		return
	}
	conditions, ok := gatewayCopyConditions(w, r, req)
	if !ok {
		return
	}
	if _, err := readVerifiedRequestBody(w, r, payload, 0); err != nil {
		h.failure(w, r, id, objectnode.ErrInvalid)
		return
	}
	options, err := diskPutOptions(r, "UNSIGNED-PAYLOAD")
	if err != nil {
		h.failure(w, r, id, err)
		return
	}

	expected := r.Header.Get(objectrecovery.CopySourceIDHeader)
	if options.Receipt != "" && expected == "" {
		h.failure(w, r, id, objectnode.ErrInvalid)
		return
	}
	placement := diskCopyPlacementFrom(r)
	if cross && (options.Receipt == "" || !placement.complete()) {
		h.unsupported(w, r, id)
		return
	}
	o, file, boundSource, err := h.openDiskCopySource(source, bucket, placement)
	if err != nil {
		h.failure(w, r, id, err)
		return
	}
	defer func() { _ = file.Close() }()
	if err := checkDiskCopySource(o, expected, conditions); err != nil {
		h.failure(w, r, id, err)
		return
	}
	if o.Size > h.config.MaxObjectBytes {
		writeS3Error(w, http.StatusRequestEntityTooLarge, "EntityTooLarge", "The source exceeds this node's single-object copy limit.", r.URL.Path, id)
		return
	}

	if directive == "COPY" {
		options.Headers = diskInheritedCopyMetadata(o.Headers)
	}
	for name := range options.Headers {
		if field, ok := strings.CutPrefix(strings.ToLower(name), "x-amz-meta-"); ok && objectstorage.IsReservedObjectMetadataKey(field) {
			delete(options.Headers, name)
		}
	}
	// Validate the pinned file against its stored digest and compute the
	// selected object checksum in the same pass.
	options.ContentMD5, options.Checksum = "", ""
	options.PayloadSHA256 = o.SHA256
	options.ChecksumAlgorithm = r.Header.Get("X-Amz-Checksum-Algorithm")
	if options.ChecksumAlgorithm == "" {
		options.ChecksumAlgorithm = o.ChecksumAlgorithm
	}
	options.ObjectCopySource = &boundSource
	if !h.reserve(o.Size) {
		h.failure(w, r, id, objectnode.ErrCapacity)
		return
	}
	defer h.release(o.Size)
	copied, commit, err := h.config.Store.PutWithReplicaCommit(r.Context(), bucket, key, file, o.Size, options)
	if err != nil {
		if errors.Is(err, objectnode.ErrDigest) {
			err = objectnode.ErrCorrupt
		}
		w.writeMutationFailure(r.Context(), err, commit)
		return
	}
	digest := objectchecksum.Digest{Policy: objectchecksum.Policy{Algorithm: copied.ChecksumAlgorithm}, Value: copied.Checksum}
	w.writeSnapshotXML(r.Context(), commit, copyObjectResult{
		checksumXML: checksumXMLFor(digest), XMLNS: s3XMLNamespace, ETag: copied.ETag,
		LastModified: copied.Modified.Format(time.RFC3339Nano),
	})
}

func diskInheritedCopyMetadata(headers http.Header) http.Header {
	result := make(http.Header, len(headers))
	for name, values := range headers {
		lower := strings.ToLower(name)
		if diskObjectMetadataHeader(lower) || strings.HasPrefix(lower, "x-amz-meta-") {
			result[name] = append([]string(nil), values...)
		}
	}
	return result
}
