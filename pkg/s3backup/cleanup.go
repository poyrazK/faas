package s3backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

var (
	ErrPrecondition          = errors.New("backup destination conditional request did not match")
	ErrVersionDeleteRejected = errors.New("backup destination rejected exact-version deletion")
)

type ObjectIdentity struct {
	ETag      string `json:"etag"`
	SizeBytes int64  `json:"size_bytes"`
}

func (t *Target) RequireUnversioned(ctx context.Context) error {
	out, err := t.client.GetBucketVersioning(ctx, &s3.GetBucketVersioningInput{Bucket: &t.bucket})
	if err != nil {
		return err
	}
	if out.Status != "" || out.MFADelete != "" {
		return errors.New("backup destination must be a bucket without versioning or MFA Delete")
	}
	return nil
}

func (t *Target) Head(ctx context.Context, key string) (ObjectIdentity, error) {
	out, err := t.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &t.bucket, Key: &key})
	if err != nil {
		var apiErr smithy.APIError
		var response *smithyhttp.ResponseError
		if errors.As(err, &apiErr) && (apiErr.ErrorCode() == "NoSuchKey" || apiErr.ErrorCode() == "NotFound") ||
			errors.As(err, &response) && response.HTTPStatusCode() == 404 {
			return ObjectIdentity{}, ErrMissing
		}
		return ObjectIdentity{}, err
	}
	etag := aws.ToString(out.ETag)
	if !ValidExactETag(etag) || out.ContentLength == nil || *out.ContentLength < 0 ||
		aws.ToString(out.VersionId) != "" || aws.ToBool(out.DeleteMarker) {
		return ObjectIdentity{}, errors.New("destination did not provide an exact unversioned object identity")
	}
	return ObjectIdentity{ETag: etag, SizeBytes: *out.ContentLength}, nil
}

func ValidExactETag(etag string) bool {
	if len(etag) < 3 || len(etag) > 1024 || etag[0] != '"' || etag[len(etag)-1] != '"' {
		return false
	}
	for i := 1; i < len(etag)-1; i++ {
		if etag[i] < 0x21 || etag[i] == '"' || etag[i] == 0x7f {
			return false
		}
	}
	return true
}

func (t *Target) DeleteMatch(ctx context.Context, key, etag string) error {
	if !ValidExactETag(etag) {
		return errors.New("backup deletion requires an exact ETag")
	}
	_, err := t.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &t.bucket, Key: &key, IfMatch: &etag})
	return conditionalRequestError(err)
}

// NullVersionID identifies objects that predate bucket versioning. It is
// deliberately excluded from ValidVersionID and from new backup manifests.
const NullVersionID = "null"

func (t *Target) OpenNullVersion(ctx context.Context, key string) (io.ReadCloser, string, error) {
	out, err := t.get(ctx, key, NullVersionID)
	if err != nil {
		return nil, "", err
	}
	return exactNullVersionBody(out)
}

// OpenNullVersionRange opens the suffix of an exact null version and proves
// the provider honored the requested range and any ETag condition.
func (t *Target) OpenNullVersionRange(ctx context.Context, key, etag string, offset, size int64) (io.ReadCloser, string, error) {
	if key == "" || offset < 0 || offset >= size || etag != "" && !ValidExactETag(etag) {
		return nil, "", errors.New("invalid null backup version range")
	}
	input := &s3.GetObjectInput{
		Bucket: &t.bucket, Key: &key, VersionId: aws.String(NullVersionID),
		Range: aws.String(fmt.Sprintf("bytes=%d-", offset)),
	}
	if etag != "" {
		input.IfMatch = &etag
	}
	out, err := t.getObject(ctx, input)
	if err != nil {
		return nil, "", conditionalRequestError(err)
	}
	body, observedETag, err := exactNullVersionBody(out)
	if err != nil {
		return nil, "", err
	}
	contentRange := fmt.Sprintf("bytes %d-%d/%d", offset, size-1, size)
	if aws.ToString(out.ContentRange) != contentRange || aws.ToInt64(out.ContentLength) != size-offset ||
		etag != "" && etag != observedETag {
		_ = body.Close()
		return nil, "", errors.New("destination did not return the requested exact null version range")
	}
	return body, observedETag, nil
}

func exactNullVersionBody(out *s3.GetObjectOutput) (io.ReadCloser, string, error) {
	etag := aws.ToString(out.ETag)
	if aws.ToBool(out.DeleteMarker) || aws.ToString(out.VersionId) != NullVersionID || !ValidExactETag(etag) {
		_ = out.Body.Close()
		return nil, "", errors.New("destination did not return the requested null backup version and ETag")
	}
	return out.Body, etag, nil
}

func (t *Target) DeleteNullVersionMatch(ctx context.Context, key, etag string) error {
	if key == "" || !ValidExactETag(etag) {
		return errors.Join(ErrVersionDeleteRejected, errors.New("null version deletion requires a key and an exact ETag"))
	}
	if err := t.RequireVersioned(ctx); err != nil {
		return errors.Join(ErrVersionDeleteRejected, err)
	}
	return t.deleteVersion(ctx, key, NullVersionID, &etag)
}

// DeleteVersion permanently deletes one immutable backup object version.
func (t *Target) DeleteVersion(ctx context.Context, key, version string) error {
	if key == "" || !ValidVersionID(version) {
		return errors.New("backup deletion requires a key and an immutable version ID")
	}
	return t.deleteVersion(ctx, key, version, nil)
}

func (t *Target) deleteVersion(ctx context.Context, key, version string, match *string) error {
	out, err := t.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: &t.bucket, Key: &key, VersionId: &version, IfMatch: match,
	})
	if err != nil {
		var response *smithyhttp.ResponseError
		if errors.As(err, &response) && response.HTTPStatusCode() >= http.StatusBadRequest &&
			response.HTTPStatusCode() < http.StatusInternalServerError && response.HTTPStatusCode() != http.StatusNotFound {
			return errors.Join(ErrVersionDeleteRejected, err)
		}
		return err
	}
	if aws.ToBool(out.DeleteMarker) || out.VersionId != nil && *out.VersionId != version {
		return fmt.Errorf("%w: destination reported a different version or a delete marker", ErrVersionDeleteRejected)
	}
	return nil
}

func conditionalRequestError(err error) error {
	var apiErr smithy.APIError
	var response *smithyhttp.ResponseError
	if errors.As(err, &apiErr) && (apiErr.ErrorCode() == "PreconditionFailed" || apiErr.ErrorCode() == "412") ||
		errors.As(err, &response) && response.HTTPStatusCode() == 412 {
		return ErrPrecondition
	}
	return err
}
