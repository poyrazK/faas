package objectstorage

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsmiddleware "github.com/aws/aws-sdk-go-v2/aws/middleware"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
	"github.com/onebox-faas/faas/pkg/objectrecovery"
)

var _ TrackedObjectCopier = (*S3)(nil)
var _ ConditionalTrackedObjectCopier = (*S3)(nil)
var _ DateConditionalTrackedObjectCopier = (*S3)(nil)

func (p *S3) SnapshotCopySource(ctx context.Context, bucket, key string) (CopySourceSnapshot, error) {
	return p.snapshotCopySource(ctx, bucket, key, "", api.MaxObjectSinglePutBytes, p.ownedNodeReceipts, "")
}

func (p *S3) SnapshotCrossBucketCopySource(ctx context.Context, sourceBucket, key, destinationBucket string) (CopySourceSnapshot, error) {
	return p.snapshotCrossBucketCopySource(ctx, sourceBucket, key, destinationBucket, api.MaxObjectSinglePutBytes)
}

func (p *S3) snapshotCrossBucketCopySource(ctx context.Context, sourceBucket, key, destinationBucket string, maxBytes int64) (CopySourceSnapshot, error) {
	if !p.ownedNodeReceipts {
		return p.snapshotCopySource(ctx, sourceBucket, key, "", maxBytes, false, "")
	}
	if sourceBucket == "" || destinationBucket == "" || sourceBucket == destinationBucket {
		return CopySourceSnapshot{}, ErrInvalid
	}
	return p.snapshotCopySource(ctx, sourceBucket, key, "", maxBytes, true, destinationBucket)
}

func (p *S3) snapshotCopySource(ctx context.Context, bucket, key, version string, maxBytes int64, pinOwnedSource bool, destination string) (CopySourceSnapshot, error) {
	if !ValidKey(key) || version != "" && !validNativeVersionID(version) {
		return CopySourceSnapshot{}, ErrInvalid
	}
	out, err := p.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String(key), VersionId: stringPtrOrNil(version)}, func(o *s3.Options) {
		o.RetryMaxAttempts = 1
		if pinOwnedSource {
			o.APIOptions = append(o.APIOptions, smithyhttp.SetHeaderValue(objectrecovery.CopySourceIDHeader, objectrecovery.CopySourceIDSnapshot))
		}
		if destination != "" {
			o.APIOptions = append(o.APIOptions, smithyhttp.SetHeaderValue(objectrecovery.CopyDestinationBucketHeader, destination))
		}
	})
	if err != nil {
		return CopySourceSnapshot{}, copySourceHeadError(err, version)
	}
	if out == nil || out.ContentLength == nil {
		return CopySourceSnapshot{}, ErrUnavailable
	}
	if !validCopySnapshotVersion(out.ResultMetadata, aws.ToString(out.VersionId), version) {
		return CopySourceSnapshot{}, ErrUnavailable
	}
	if aws.ToBool(out.DeleteMarker) {
		if version != "" {
			return CopySourceSnapshot{}, ErrInvalid
		}
		return CopySourceSnapshot{}, ErrNotFound
	}
	snapshot := CopySourceSnapshot{SizeBytes: *out.ContentLength, ETag: aws.ToString(out.ETag), Metadata: ObjectMetadata{ContentType: aws.ToString(out.ContentType), CacheControl: aws.ToString(out.CacheControl), ContentDisposition: aws.ToString(out.ContentDisposition), ContentEncoding: aws.ToString(out.ContentEncoding), ContentLanguage: aws.ToString(out.ContentLanguage), Metadata: copyCustomerMetadata(out.Metadata)}}
	if pinOwnedSource {
		response, ok := awsmiddleware.GetRawResponse(out.ResultMetadata).(*smithyhttp.Response)
		if !ok || response == nil || response.Response == nil || len(response.Header.Values("X-Amz-Version-Id")) != 0 {
			return CopySourceSnapshot{}, ErrUnavailable
		}
		ids := response.Header.Values(objectrecovery.CopySourceIDHeader)
		if len(ids) != 1 || !objectrecovery.ValidPartAttempt(ids[0]) || out.LastModified == nil {
			return CopySourceSnapshot{}, ErrUnavailable
		}
		snapshot.OwnedObjectID = ids[0]
		snapshot.LastModified = *out.LastModified
		if destination != "" {
			sourceGenerations := response.Header.Values(objectrecovery.CopySourceBucketGenerationHeader)
			destinationGenerations := response.Header.Values(objectrecovery.CopyDestinationBucketGenerationHeader)
			if len(sourceGenerations) != 1 || len(destinationGenerations) != 1 ||
				!objectrecovery.ValidPartAttempt(sourceGenerations[0]) || !objectrecovery.ValidPartAttempt(destinationGenerations[0]) {
				return CopySourceSnapshot{}, ErrUnavailable
			}
			snapshot.OwnedPlacement = OwnedCopyPlacement{
				SourceBucket: bucket, SourceGeneration: sourceGenerations[0],
				DestinationBucket: destination, DestinationGeneration: destinationGenerations[0],
			}
		}
	}
	snapshot.ProviderVersionID = aws.ToString(out.VersionId)
	if version == "null" && snapshot.ProviderVersionID == "" {
		snapshot.ProviderVersionID = "null"
	}
	if !validCopySourceSize(snapshot, maxBytes) {
		return CopySourceSnapshot{}, ErrInvalid
	}
	if raw := aws.ToString(out.ExpiresString); raw != "" {
		expires, err := http.ParseTime(raw)
		if err != nil {
			return CopySourceSnapshot{}, ErrUnsupported
		}
		snapshot.Expires = &expires
	}
	return snapshot, nil
}

func validCopySource(s CopySourceSnapshot) bool {
	return validCopySourceSize(s, api.MaxObjectSinglePutBytes)
}

func validCopySourceSize(s CopySourceSnapshot, maxBytes int64) bool {
	return s.SizeBytes >= 0 && s.SizeBytes <= maxBytes && s.ETag != "" && s.ETag != "*" && validCopyETagCondition(s.ETag) && (s.ProviderVersionID == "" || validNativeVersionID(s.ProviderVersionID)) && ValidateObjectMetadata(s.Metadata) == nil
}

func immutableCopySource(s CopySourceSnapshot) bool {
	return s.ProviderVersionID != "" && s.ProviderVersionID != "null"
}

func trackedCopySource(bucket, key string, s CopySourceSnapshot) string {
	value := url.PathEscape(bucket + "/" + key)
	if s.ProviderVersionID != "" {
		value += "?versionId=" + url.QueryEscape(s.ProviderVersionID)
	}
	return value
}

// copySourceConditionsUnsupported reports a backend that refuses copy-source
// conditional headers. OVH, the BackendVersioningUnsupported backend, answers
// 501 NotImplemented ("Copy object not implemented with
// X-Amz-Copy-Source-If-Match"); every gateway copy then stayed
// provider_write_uncertain and clients saw 409 OperationAborted (rc.367,
// 2026-11-22). Client conditions are still checked against the gateway's own
// HEAD snapshot before dispatch; copyPreservedSnapshot fences the copy.
func (p *S3) copySourceConditionsUnsupported() bool { return p.unversioned }

// copyPreservedSnapshot reports whether a server-side copy without provider
// conditions provably copied the snapshotted bytes. A single-part,
// unencrypted object's ETag is its content MD5 and a copy of the same bytes
// returns it; any other ETag means the source changed after the snapshot.
// Multipart sources get a whole-content ETag on copy and cannot be fenced
// this way; their copy reflects the source at copy time, as S3 does without
// conditions (ADR-20261121150000 amendment 3).
func copyPreservedSnapshot(source CopySourceSnapshot, encrypted bool, etag string) bool {
	if encrypted || source.ETag == "" || strings.Contains(source.ETag, "-") {
		return true
	}
	return etag == source.ETag
}

func clearCopySourceConditions(in *s3.CopyObjectInput) {
	in.CopySourceIfMatch, in.CopySourceIfNoneMatch, in.CopySourceIfModifiedSince, in.CopySourceIfUnmodifiedSince = nil, nil, nil, nil
}

func trackedCopySourceMatch(s CopySourceSnapshot, c CopySourceConditions) *string {
	if immutableCopySource(s) && c.HasDates() && c.IfMatch == "" {
		// The version is the identity fence. Adding If-Match here would make
		// S3 ignore an independently restrictive If-Unmodified-Since.
		return nil
	}
	return aws.String(s.ETag)
}

func copyCustomerMetadata(source map[string]string) map[string]string {
	metadata := cloneMetadata(source)
	for key := range metadata {
		if IsReservedObjectMetadataKey(key) {
			delete(metadata, key)
		}
	}
	return metadata
}

func (p *S3) CopyTrackedObject(ctx context.Context, bucket, receipt string, r CopyObjectRequest, source CopySourceSnapshot) (CopyObjectResult, error) {
	return p.CopyConditionalTrackedObject(ctx, bucket, receipt, r, source, CopySourceConditions{})
}

func (p *S3) CopyDateConditionalTrackedObject(ctx context.Context, bucket, receipt string, r CopyObjectRequest, source CopySourceSnapshot, conditions CopySourceConditions) (CopyObjectResult, error) {
	return p.CopyConditionalTrackedObject(ctx, bucket, receipt, r, source, conditions)
}

func (p *S3) CopyConditionalTrackedObject(ctx context.Context, bucket, receipt string, r CopyObjectRequest, source CopySourceSnapshot, conditions CopySourceConditions) (CopyObjectResult, error) {
	return p.copyEncryptedObject(ctx, bucket, bucket, receipt, r, source, conditions, nil)
}

func (p *S3) copyEncryptedObject(ctx context.Context, sourceBucket, bucket, receipt string, r CopyObjectRequest, source CopySourceSnapshot, conditions CopySourceConditions, encryption *ResolvedObjectEncryption) (CopyObjectResult, error) {
	if _, err := uuid.Parse(receipt); err != nil || ctx.Err() != nil || !validCopySource(source) || ValidateObjectMetadata(r.Metadata) != nil || r.SourceProviderVersionID != "" && r.SourceProviderVersionID != source.ProviderVersionID {
		return CopyObjectResult{}, errors.Join(ErrWriteRejected, ErrInvalid)
	}
	if err := conditions.Check(source); err != nil {
		return CopyObjectResult{}, errors.Join(ErrWriteRejected, err)
	}
	owned := p.ownedNodeReceipts
	crossOwned := owned && sourceBucket != bucket
	if owned && (source.ProviderVersionID != "" || r.SourceVersion != "" ||
		!objectrecovery.ValidPartAttempt(source.OwnedObjectID) || encryption != nil ||
		!capturedWriteProtection(ctx).Empty() || len(r.Metadata.Tags) != 0) {
		return CopyObjectResult{}, errors.Join(ErrWriteRejected, ErrUnsupported)
	}
	placement := source.OwnedPlacement
	if crossOwned && !placement.matches(sourceBucket, bucket) {
		return CopyObjectResult{}, errors.Join(ErrWriteRejected, ErrUnsupported)
	}
	copyMetadata := !owned && (r.MetadataDirective == "" || r.MetadataDirective == "COPY")
	if copyMetadata {
		tags := r.Metadata.Tags
		r.Metadata = source.Metadata
		r.Metadata.Tags = tags
		r.MetadataDirective = "REPLACE"
	}
	in, err := copyObjectInput(sourceBucket, bucket, r)
	if err != nil {
		return CopyObjectResult{}, errors.Join(ErrWriteRejected, err)
	}
	in.Metadata = cloneMetadata(in.Metadata)
	if in.Metadata == nil {
		in.Metadata = map[string]string{}
	}
	in.Metadata[ReservedUploadReceiptMetadataKey] = receipt
	applyCopyEncryption(in, encryption)
	applyCopyProtection(ctx, in)
	in.CopySource = aws.String(trackedCopySource(sourceBucket, r.SourceKey, source))
	in.CopySourceIfMatch = trackedCopySourceMatch(source, conditions)
	in.CopySourceIfNoneMatch = stringPtrOrNil(conditions.IfNoneMatch)
	in.CopySourceIfModifiedSince = conditions.IfModifiedSince
	in.CopySourceIfUnmodifiedSince = conditions.IfUnmodifiedSince
	if owned {
		// The signed blob ID fences the exact source, so keep the client's
		// original If-Match and date precedence.
		in.CopySourceIfMatch = stringPtrOrNil(conditions.IfMatch)
		in.Tagging = nil
	} else if p.copySourceConditionsUnsupported() {
		clearCopySourceConditions(in)
	}
	if copyMetadata {
		in.Expires = source.Expires
	}
	if encryption != nil {
		if err := beforeEncryptionWrite(ctx); err != nil {
			return CopyObjectResult{}, errors.Join(ErrWriteRejected, err)
		}
	}
	out, err := p.client.CopyObject(ctx, in, func(o *s3.Options) {
		o.RetryMaxAttempts = 1
		if owned {
			o.APIOptions = append(o.APIOptions, smithyhttp.SetHeaderValue(objectrecovery.CopySourceIDHeader, source.OwnedObjectID))
		}
		if crossOwned {
			setOwnedCopyPlacement(o, placement)
		}
	})
	if err != nil {
		if p.ownedReceiptConflict(err) {
			return CopyObjectResult{}, ErrUnavailable
		}
		return CopyObjectResult{}, trackedCopyError(err)
	}
	if out != nil && !validCopyResponseSource(out.ResultMetadata, aws.ToString(out.CopySourceVersionId), source.ProviderVersionID) {
		return CopyObjectResult{}, ErrUnavailable
	}
	if out != nil && !validEncryptionResponse(out.ResultMetadata, encryption) {
		return CopyObjectResult{}, ErrUnavailable
	}
	result, err := copyObjectResult(out)
	if err == nil && owned {
		result.Checksum, err = ownedCopyChecksum(out)
	}
	if err == nil && !owned && p.copySourceConditionsUnsupported() && !copyPreservedSnapshot(source, encryption != nil, result.ETag) {
		// The copy wrote other bytes than the snapshot. Leave it uncertain:
		// recovery settles the destination from its receipt.
		return CopyObjectResult{}, ErrUnavailable
	}
	if err == nil {
		result.Encryption = publicObjectEncryption(encryption)
		if !capturedWriteProtection(ctx).Empty() {
			result.VerifiedProtection, err = p.ConfirmObjectWriteProtection(ctx, bucket, r.DestinationKey, result.ProviderVersionID, receipt, source.SizeBytes, false, result.ETag)
		}
	}
	return result, err
}

func (p OwnedCopyPlacement) matches(source, destination string) bool {
	return p.SourceBucket == source && p.DestinationBucket == destination &&
		objectrecovery.ValidPartAttempt(p.SourceGeneration) && objectrecovery.ValidPartAttempt(p.DestinationGeneration)
}

func setOwnedCopyPlacement(o *s3.Options, placement OwnedCopyPlacement) {
	o.APIOptions = append(o.APIOptions,
		smithyhttp.SetHeaderValue(objectrecovery.CopySourceBucketGenerationHeader, placement.SourceGeneration),
		smithyhttp.SetHeaderValue(objectrecovery.CopyDestinationBucketGenerationHeader, placement.DestinationGeneration),
	)
}

func ownedCopyChecksum(out *s3.CopyObjectOutput) (objectchecksum.Digest, error) {
	result := out.CopyObjectResult
	var digest objectchecksum.Digest
	for _, algorithm := range []string{"CRC32", "CRC32C", "CRC64NVME", "SHA1", "SHA256"} {
		value := checksumValue(algorithm, result.ChecksumCRC32, result.ChecksumCRC32C, result.ChecksumCRC64NVME, result.ChecksumSHA1, result.ChecksumSHA256)
		if value != "" {
			if !digest.Empty() || !objectchecksum.ValidPart(algorithm, value) {
				return objectchecksum.Digest{}, ErrUnavailable
			}
			digest = objectchecksum.Digest{Policy: objectchecksum.Policy{Algorithm: algorithm}, Value: value}
		}
	}
	return digest, nil
}

func trackedCopyError(err error) error {
	if !definiteS3WriteRejection(err) {
		// Includes embedded HTTP 200 errors and lost/truncated response bodies.
		return ErrUnavailable
	}
	cause := normalize(err)
	var response *smithyhttp.ResponseError
	if errors.As(err, &response) && response.HTTPStatusCode() == http.StatusPreconditionFailed {
		cause = ErrPreconditionFailed
	}
	return errors.Join(ErrWriteRejected, cause)
}
