package objectstorage

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsmiddleware "github.com/aws/aws-sdk-go-v2/aws/middleware"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// SupportsVersionedMultipartPartRead reports whether a provider can select a
// native version for a completed part read. Placements enroll verified reads separately.
func SupportsVersionedMultipartPartRead(provider Provider) bool {
	p, ok := provider.(*S3)
	return ok && !p.unversioned && !p.ownedNodeReceipts
}

// ReadObjectDownloadPart obtains one part's boundaries via a pinned HEAD.
func ReadObjectDownloadPart(ctx context.Context, provider Provider, bucket string, request SignRequest, nativeVersion string) (state.ObjectURLDownloadPart, error) {
	if !api.ObjectSignRequest(request).ValidSignedPartRead() || !ValidRequestKey(request.Key) ||
		(request.VersionID == "") != (nativeVersion == "") ||
		nativeVersion != "" && (!validNativeVersionID(nativeVersion) || nativeVersion == "null") {
		return state.ObjectURLDownloadPart{}, ErrInvalid
	}
	if nativeVersion == "" && !SupportsOwnedMultipartPartProof(provider) ||
		nativeVersion != "" && !SupportsVersionedMultipartPartRead(provider) {
		return state.ObjectURLDownloadPart{}, ErrUnsupported
	}
	p := provider.(*S3)
	out, err := p.client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(bucket), Key: aws.String(request.Key), PartNumber: request.PartNumber,
		IfMatch: stringPtrOrNil(request.IfMatch), VersionId: stringPtrOrNil(nativeVersion),
	}, func(o *s3.Options) { o.RetryMaxAttempts = 1 })
	if err != nil {
		var response *smithyhttp.ResponseError
		if errors.As(err, &response) {
			switch response.HTTPStatusCode() {
			case http.StatusPreconditionFailed:
				return state.ObjectURLDownloadPart{}, ErrPreconditionFailed
			case http.StatusNotFound, http.StatusRequestedRangeNotSatisfiable:
				return state.ObjectURLDownloadPart{}, ErrNotFound
			case http.StatusMethodNotAllowed:
				if nativeVersion != "" {
					return state.ObjectURLDownloadPart{}, ErrNotFound
				}
			case http.StatusNotImplemented:
				return state.ObjectURLDownloadPart{}, ErrUnsupported
			}
		}
		return state.ObjectURLDownloadPart{}, normalize(err)
	}
	if out == nil {
		return state.ObjectURLDownloadPart{}, ErrUnavailable
	}
	raw, ok := awsmiddleware.GetRawResponse(out.ResultMetadata).(*smithyhttp.Response)
	if !ok || raw == nil || raw.Response == nil || out.ContentLength == nil ||
		len(raw.Header.Values("ETag")) != 1 || len(raw.Header.Values("X-Amz-Delete-Marker")) != 0 {
		return state.ObjectURLDownloadPart{}, ErrUnavailable
	}
	versions := raw.Header.Values("X-Amz-Version-Id")
	if nativeVersion != "" {
		if len(versions) != 1 || versions[0] != nativeVersion || !validUploadETag(raw.Header.Get("ETag")) {
			return state.ObjectURLDownloadPart{}, ErrUnavailable
		}
	} else if len(versions) != 0 {
		return state.ObjectURLDownloadPart{}, ErrUnavailable
	} else if raw.Header.Get("ETag") != request.IfMatch {
		return state.ObjectURLDownloadPart{}, ErrPreconditionFailed
	}
	if raw.StatusCode == http.StatusOK && len(raw.Header.Values(multipartPartsCountHeader)) == 0 {
		return state.ObjectURLDownloadPart{}, ErrUnsupported
	}
	status := raw.StatusCode
	if nativeVersion != "" && status == http.StatusOK && raw.Header.Get("Content-Range") != "" {
		// Some providers return 200 for HEAD with an explicit part interval.
		status = http.StatusPartialContent
	}
	part, ok := ObjectMultipartPartRange(raw.Header, status, *out.ContentLength)
	if !ok {
		return state.ObjectURLDownloadPart{}, ErrUnavailable
	}
	return part, nil
}

const multipartPartsCountHeader = "X-Amz-Mp-Parts-Count"

// ObjectMultipartPartRange validates the part headers returned by an owned node.
func ObjectMultipartPartRange(header http.Header, status int, size int64) (state.ObjectURLDownloadPart, bool) {
	part := state.ObjectURLDownloadPart{SizeBytes: size}
	counts, ranges := header.Values(multipartPartsCountHeader), header.Values("Content-Range")
	if len(counts) != 1 {
		return part, false
	}
	count, err := strconv.ParseUint(counts[0], 10, 32)
	if err != nil || count > api.MaxMultipartParts {
		return part, false
	}
	part.PartsCount = int32(count)
	if size == 0 {
		return part, status == http.StatusOK && len(ranges) == 0 && part.Valid()
	}
	if status != http.StatusPartialContent || len(ranges) != 1 {
		return part, false
	}
	var last int64
	_, err = fmt.Sscanf(ranges[0], "bytes %d-%d/%d", &part.Offset, &last, &part.ObjectSizeBytes)
	return part, err == nil && part.Valid() && ranges[0] == part.ContentRangeHeader()
}
