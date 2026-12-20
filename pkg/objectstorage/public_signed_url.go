package objectstorage

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsv4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
	"github.com/onebox-faas/faas/pkg/state"
	"golang.org/x/net/http/httpguts"
)

// MultipartPartRetryHeader signals that the gateway refused a signed part
// before beginning a provider write.
const (
	MultipartPartRetryHeader      = "X-Gregale-Part-Retry"
	MultipartPartRetryBeforeWrite = "before-write"
)

// NormalizePublicSignRequest freezes defaults and canonical metadata before
// its authority is persisted. Public URLs never contain native placement.
func NormalizePublicSignRequest(r SignRequest, maxBytes int64) (SignRequest, error) {
	if r.ExpiresIn > api.MaxObjectSignedURLExpiresSeconds {
		return r, &state.ObjectStorageLimitError{Kind: "signed_url_expires_in_seconds", Limit: api.MaxObjectSignedURLExpiresSeconds, Observed: r.ExpiresIn, Cause: ErrInvalid}
	}
	if err := r.Validate(maxBytes); err != nil {
		return r, err
	}
	if r.Protection != nil {
		p := r.Protection.ForWrite()
		r.Protection = &p
	}
	if r.ExpiresIn == 0 {
		r.ExpiresIn = int64(api.DefaultObjectSignedURLTTL / time.Second)
	}
	if r.Method == http.MethodPut && r.ContentType == "" {
		r.ContentType = "application/octet-stream"
	}
	metadata, err := NormalizeObjectUserMetadata(r.Metadata)
	if err != nil {
		return r, err
	}
	r.Metadata = metadata
	data, err := json.Marshal(r)
	if err != nil || len(data)+2*bytes.Count(data, []byte("\":")) > api.MaxObjectURLRequestBytes {
		return r, ErrInvalid
	}
	return r, nil
}

// NormalizeObjectUserMetadata validates and canonicalizes the customer-supplied
// map the same way for signed PUTs, multipart sessions, and stored metadata reads.
func NormalizeObjectUserMetadata(input map[string]string) (map[string]string, error) {
	if input == nil {
		return nil, nil
	}
	if err := ValidateObjectMetadata(ObjectMetadata{Metadata: input}); err != nil {
		return nil, err
	}
	metadata := make(map[string]string, len(input))
	for key, value := range input {
		lower := strings.ToLower(key)
		if _, exists := metadata[lower]; exists || !httpguts.ValidHeaderFieldName("X-Amz-Meta-"+lower) || !httpguts.ValidHeaderFieldValue(value) {
			return nil, ErrInvalid
		}
		metadata[lower] = value
	}
	return metadata, nil
}

// PublicSignedObjectHeaders is also used by the gateway to reject unsigned
// metadata, copy directives and other additions to a URL's fixed request.
func PublicSignedObjectHeaders(r SignRequest) (http.Header, error) {
	if err := r.Validate(api.MaxObjectSinglePutBytes); err != nil {
		return nil, err
	}
	h := http.Header{}
	if r.ChecksumMode != "" {
		h.Set("X-Amz-Checksum-Mode", r.ChecksumMode)
		if r.ResumeRange != nil {
			h.Set("Range", r.ResumeRange.RangeHeader())
		}
	}
	if r.PartResumeRange != nil {
		h.Set("Range", r.PartResumeRange.RangeHeader())
	}
	if r.Method == http.MethodGet && r.IfMatch != "" {
		h.Set("If-Match", r.IfMatch)
	}
	if r.Method != http.MethodPut {
		return h, nil
	}
	if r.ChecksumSHA256 != "" {
		h.Set("X-Amz-Checksum-Sha256", r.ChecksumSHA256)
	}
	if r.IfMatch != "" {
		h.Set("If-Match", r.IfMatch)
	}
	if r.IfNoneMatch != "" {
		h.Set("If-None-Match", r.IfNoneMatch)
	}
	for name, value := range map[string]string{"Content-Type": r.ContentType, "Cache-Control": r.CacheControl, "Content-Disposition": r.ContentDisposition, "Content-Encoding": r.ContentEncoding, "Content-Language": r.ContentLanguage} {
		if value != "" {
			h.Set(name, value)
		}
	}
	for name, value := range r.Metadata {
		if !httpguts.ValidHeaderFieldName("X-Amz-Meta-"+name) || !httpguts.ValidHeaderFieldValue(value) {
			return nil, ErrInvalid
		}
		h.Set("X-Amz-Meta-"+name, value)
	}
	tags, err := EncodeObjectTags(r.Tags)
	if err != nil {
		return nil, err
	}
	if tags != "" {
		h.Set("X-Amz-Tagging", tags)
	}
	if r.Encryption != nil {
		e := r.Encryption
		h.Set("X-Amz-Server-Side-Encryption", e.Algorithm)
		if e.KeyID != "" {
			h.Set("X-Amz-Server-Side-Encryption-Aws-Kms-Key-Id", e.KeyID)
		}
		if e.Context != "" {
			h.Set("X-Amz-Server-Side-Encryption-Context", e.Context)
		}
		if e.BucketKeyEnabled != nil {
			h.Set("X-Amz-Server-Side-Encryption-Bucket-Key-Enabled", strconv.FormatBool(*e.BucketKeyEnabled))
		}
	}
	if p := r.Protection; p != nil {
		if r := p.Retention; r != nil {
			h.Set("X-Amz-Object-Lock-Mode", r.Mode)
			if r.RetainUntilDate != nil {
				h.Set("X-Amz-Object-Lock-Retain-Until-Date", r.RetainUntilDate.UTC().Format(time.RFC3339Nano))
			}
			if r.EventHold != "" {
				h.Set("X-Amz-Object-Lock-Event-Hold", r.EventHold)
			}
			if r.EventHoldDuration != nil {
				if r.EventHoldDuration.Days != nil {
					h.Set("X-Amz-Object-Lock-Event-Hold-Duration-Days", strconv.FormatInt(int64(*r.EventHoldDuration.Days), 10))
				}
				if r.EventHoldDuration.Years != nil {
					h.Set("X-Amz-Object-Lock-Event-Hold-Duration-Years", strconv.FormatInt(int64(*r.EventHoldDuration.Years), 10))
				}
			}
		}
		if hold := p.LegalHold; hold != nil {
			h.Set("X-Amz-Object-Lock-Legal-Hold", hold.Status)
		}
	}
	return h, nil
}

// PresignPublicObject performs only local signing with a sealed ephemeral
// credential. The caller must commit its capability before returning the URL.
func PresignPublicObject(ctx context.Context, endpoint, region, bucket, access, secret string, r SignRequest, now time.Time) (SignedRequest, error) {
	return presignPublicRequest(ctx, endpoint, region, bucket, access, secret, r, now, nil, "")
}

func PresignPublicMultipartPart(ctx context.Context, endpoint, region, bucket, access, secret string, r SignRequest, part state.ObjectURLMultipartPart, now time.Time) (SignedRequest, error) {
	if r.Method != http.MethodPut || r.SizeBytes == nil || *r.SizeBytes < 1 || r.IfMatch != "" || r.IfNoneMatch != "" || r.ChecksumSHA256 != "" || part.UploadID == "" || part.PartNumber < 1 || part.PartNumber > api.MaxMultipartParts {
		return SignedRequest{}, ErrInvalid
	}
	query := url.Values{"uploadId": {part.UploadID}, "partNumber": {strconv.FormatInt(int64(part.PartNumber), 10)}}
	return presignPublicRequest(ctx, endpoint, region, bucket, access, secret, r, now, query, part.ChecksumSHA256)
}

func PublicSignedRequestHeaders(r SignRequest, partSHA256 string) (http.Header, error) {
	h, err := PublicSignedObjectHeaders(r)
	if err != nil || partSHA256 == "" {
		return h, err
	}
	if r.Method != http.MethodPut || !objectchecksum.ValidPart("SHA256", partSHA256) {
		return nil, ErrInvalid
	}
	h.Set("X-Amz-Checksum-Sha256", partSHA256)
	return h, nil
}

func presignPublicRequest(ctx context.Context, endpoint, region, bucket, access, secret string, r SignRequest, now time.Time, query url.Values, partSHA256 string) (SignedRequest, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Path != "" && u.Path != "/" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || region == "" || bucket == "" || strings.ContainsAny(bucket, "/\\") || access == "" || secret == "" {
		return SignedRequest{}, ErrConfiguration
	}
	h, err := PublicSignedRequestHeaders(r, partSHA256)
	if err != nil || r.ExpiresIn < 1 {
		return SignedRequest{}, ErrInvalid
	}
	u.Path = "/" + bucket + "/" + r.Key
	if query == nil {
		query = url.Values{}
	}
	if r.VersionID != "" {
		query.Set("versionId", r.VersionID)
	}
	if r.PartNumber != nil && r.PartResumeRange == nil {
		query.Set("partNumber", strconv.FormatInt(int64(*r.PartNumber), 10))
	}
	query.Set("X-Amz-Expires", strconv.FormatInt(r.ExpiresIn, 10))
	u.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, r.Method, u.String(), nil)
	if err != nil {
		return SignedRequest{}, ErrInvalid
	}
	req.Header = h
	if r.SizeBytes != nil {
		req.ContentLength = *r.SizeBytes
	}
	signer := awsv4.NewSigner(func(o *awsv4.SignerOptions) { o.DisableURIPathEscaping = true; o.DisableHeaderHoisting = true })
	signed, _, err := signer.PresignHTTP(ctx, aws.Credentials{AccessKeyID: access, SecretAccessKey: secret}, req, "UNSIGNED-PAYLOAD", "s3", region, now)
	if err != nil {
		return SignedRequest{}, ErrUnavailable
	}
	out := SignedRequest{URL: signed, Method: r.Method, Headers: map[string]string{}, ExpiresAt: now.UTC().Truncate(time.Second).Add(time.Duration(r.ExpiresIn) * time.Second)}
	for name, values := range h {
		out.Headers[name] = strings.Join(values, ",")
	}
	if r.SizeBytes != nil {
		out.Headers["Content-Length"] = strconv.FormatInt(*r.SizeBytes, 10)
	}
	return out, nil
}
