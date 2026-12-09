package objectstorage

import (
	"context"
	"errors"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
	"github.com/onebox-faas/faas/pkg/objectrecovery"
)

var _ MultipartPartCopier = (*S3)(nil)
var _ DateConditionalMultipartPartCopier = (*S3)(nil)

func (p *S3) SnapshotMultipartCopySource(ctx context.Context, bucket, key string) (CopySourceSnapshot, error) {
	return p.snapshotCopySource(ctx, bucket, key, "", api.MaxObjectUploadBytes, p.ownedNodeReceipts, "")
}

func (p *S3) SnapshotCrossBucketMultipartCopySource(ctx context.Context, sourceBucket, key, destinationBucket string) (CopySourceSnapshot, error) {
	return p.snapshotCrossBucketCopySource(ctx, sourceBucket, key, destinationBucket, api.MaxObjectUploadBytes)
}

func (p *S3) CopyDateConditionalMultipartPart(ctx context.Context, bucket string, r MultipartPartCopyRequest, source CopySourceSnapshot) (CopyObjectResult, error) {
	return p.CopyMultipartPart(ctx, bucket, r, source)
}

func (p *S3) CopyMultipartPart(ctx context.Context, bucket string, r MultipartPartCopyRequest, source CopySourceSnapshot) (CopyObjectResult, error) {
	return p.copyMultipartPart(ctx, bucket, bucket, r, source)
}
func (p *S3) copyMultipartPart(ctx context.Context, sourceBucket, bucket string, r MultipartPartCopyRequest, source CopySourceSnapshot) (CopyObjectResult, error) {
	if !r.Checksum.Valid() || bucket == "" || !ValidKey(r.SourceKey) || !ValidKey(r.Key) || r.ProviderUploadID == "" || r.PartNumber < 1 || r.PartNumber > api.MaxMultipartParts || ctx.Err() != nil || !validCopySourceSize(source, api.MaxObjectUploadBytes) || r.SourceProviderVersionID != "" && r.SourceProviderVersionID != source.ProviderVersionID {
		return CopyObjectResult{}, errors.Join(ErrWriteRejected, ErrInvalid)
	}
	if _, err := MultipartCopySize(source, r.Range); err != nil {
		return CopyObjectResult{}, errors.Join(ErrWriteRejected, err)
	}
	if err := r.Conditions.Check(source); err != nil {
		return CopyObjectResult{}, errors.Join(ErrWriteRejected, err)
	}
	crossOwned := p.ownedNodeReceipts && sourceBucket != bucket
	if p.ownedNodeReceipts && (source.ProviderVersionID != "" || !objectrecovery.ValidPartAttempt(source.OwnedObjectID)) {
		return CopyObjectResult{}, errors.Join(ErrWriteRejected, ErrUnsupported)
	}
	if crossOwned && (!source.OwnedPlacement.matches(sourceBucket, bucket) || r.OwnedAttemptID == "") {
		return CopyObjectResult{}, errors.Join(ErrWriteRejected, ErrUnsupported)
	}
	if r.OwnedAttemptID != "" && (!p.ownedNodeReceipts || !objectrecovery.ValidPartAttempt(r.OwnedAttemptID)) {
		return CopyObjectResult{}, errors.Join(ErrWriteRejected, ErrInvalid)
	}
	in := &s3.UploadPartCopyInput{
		Bucket: aws.String(bucket), Key: aws.String(r.Key), UploadId: aws.String(r.ProviderUploadID),
		PartNumber: aws.Int32(r.PartNumber), CopySource: aws.String(trackedCopySource(sourceBucket, r.SourceKey, source)),
		CopySourceIfMatch: trackedCopySourceMatch(source, r.Conditions), CopySourceIfNoneMatch: stringPtrOrNil(r.Conditions.IfNoneMatch),
		CopySourceIfModifiedSince: r.Conditions.IfModifiedSince, CopySourceIfUnmodifiedSince: r.Conditions.IfUnmodifiedSince,
		CopySourceRange: stringPtrOrNil(r.Range.String()),
	}
	if !p.ownedNodeReceipts && p.copySourceConditionsUnsupported() {
		// See copySourceConditionsUnsupported; r.Conditions were checked above.
		in.CopySourceIfMatch, in.CopySourceIfNoneMatch, in.CopySourceIfModifiedSince, in.CopySourceIfUnmodifiedSince = nil, nil, nil, nil
	}
	if p.ownedNodeReceipts {
		in.CopySourceIfMatch = stringPtrOrNil(r.Conditions.IfMatch)
	}
	out, err := p.client.UploadPartCopy(ctx, in, func(o *s3.Options) {
		o.RetryMaxAttempts = 1
		if p.ownedNodeReceipts {
			o.APIOptions = append(o.APIOptions, smithyhttp.SetHeaderValue(objectrecovery.CopySourceIDHeader, source.OwnedObjectID))
		}
		if crossOwned {
			setOwnedCopyPlacement(o, source.OwnedPlacement)
		}
		if r.OwnedAttemptID != "" {
			o.APIOptions = append(o.APIOptions, smithyhttp.SetHeaderValue(objectrecovery.MultipartPartAttemptHeader, r.OwnedAttemptID))
		}
	})
	if err != nil {
		var response *smithyhttp.ResponseError
		if p.ownedNodeReceipts && errors.As(err, &response) && response.Response != nil && response.Response.Response != nil &&
			objectrecovery.MultipartPartWritesClosed(response.HTTPStatusCode(), response.Response.Header, r.OwnedAttemptID) {
			return CopyObjectResult{}, errors.Join(ErrWriteRejected, ErrPartWritesClosed)
		}
		return CopyObjectResult{}, trackedCopyError(err)
	}
	if out == nil || out.CopyPartResult == nil || !validUploadETag(aws.ToString(out.CopyPartResult.ETag)) {
		return CopyObjectResult{}, ErrUnavailable
	}
	if !validCopyResponseSource(out.ResultMetadata, aws.ToString(out.CopySourceVersionId), source.ProviderVersionID) {
		return CopyObjectResult{}, ErrUnavailable
	}
	if !p.ownedNodeReceipts && p.copySourceConditionsUnsupported() && r.Range == nil && !copyPreservedSnapshot(source, false, aws.ToString(out.CopyPartResult.ETag)) {
		// A whole-object part copy of a single-part source returns its MD5.
		return CopyObjectResult{}, ErrUnavailable
	}
	d := objectchecksum.Digest{Policy: r.Checksum}
	if !r.Checksum.Empty() {
		c := out.CopyPartResult
		d.Value = checksumValue(r.Checksum.Algorithm, c.ChecksumCRC32, c.ChecksumCRC32C, c.ChecksumCRC64NVME, c.ChecksumSHA1, c.ChecksumSHA256)
		if !r.Checksum.Valid() || !objectchecksum.ValidPart(r.Checksum.Algorithm, d.Value) {
			return CopyObjectResult{}, ErrUnavailable
		}
	}
	return CopyObjectResult{Checksum: d, ETag: aws.ToString(out.CopyPartResult.ETag), LastModified: aws.ToTime(out.CopyPartResult.LastModified)}, nil
}
