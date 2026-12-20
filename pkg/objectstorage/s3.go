package objectstorage

import (
	"context"
	"crypto/md5" // #nosec G501 -- Required S3 wire integrity checksum, not authentication.
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsmiddleware "github.com/aws/aws-sdk-go-v2/aws/middleware"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"go.opentelemetry.io/otel/attribute"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dependencytrace"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
	"github.com/onebox-faas/faas/pkg/objectrecovery"
)

type S3 struct {
	ownedNodeReceipts      bool
	ownedNodeSettlements   bool
	ownedNodeUsageCounters bool
	encryption             EncryptionConfig
	kms                    *kms.Client
	client                 *s3.Client
	signer                 *s3.PresignClient
	region                 string
	origins                []string
	// unversioned marks a BackendVersioningUnsupported backend: listed
	// version IDs read as "null" and versioning is never enabled.
	unversioned bool
	// alwaysVersioned marks a BackendVersioningAlways backend: its buckets
	// are versioned from creation and never suspended (ADR-20261220081023).
	alwaysVersioned bool
}

// VersioningPermanent reports a backend whose buckets' versioning is never
// suspended (ADR-20261220081023).
func (p *S3) VersioningPermanent() bool { return p.alwaysVersioned }

// listedVersionID is the version ID a listing reports for one stored object
// version. On an unversioned backend every stored object is the "null"
// version, whatever opaque ID the provider printed; delete markers keep
// their IDs, since an unversioned bucket never has one.
func (p *S3) listedVersionID(id string) string {
	if p.unversioned {
		return "null"
	}
	return id
}

// listVersionMarker is the version-ID marker a listing sends. The "null"
// version an unversioned backend reports is not an ID the provider knows, and
// each key there has one version, so the key marker alone resumes the page.
func (p *S3) listVersionMarker(marker string) *string {
	if p.unversioned && marker == "null" {
		return nil
	}
	return stringPtrOrNil(marker)
}

func NewS3(c BackendConfig, getenv func(string) string) (Provider, error) {
	key, secret := getenv(c.AccessKeyEnv), getenv(c.SecretKeyEnv)
	if key == "" || secret == "" {
		return nil, errors.New("S3 credential environment variables are missing")
	}
	httpClient := &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	httpClient.Transport = dependencytrace.NewDependencyTransport(httpClient.Transport,
		attribute.String("gregale.dependency.type", "managed_binding"),
		attribute.String("gregale.binding.type", "object_storage"),
		attribute.String("gregale.binding.provider", "s3"),
	)
	unversioned := c.Versioning == BackendVersioningUnsupported
	httpClient.Transport = s3ResponseTransport{base: httpClient.Transport, unversioned: unversioned}
	client := s3.New(s3.Options{
		Region:                     c.S3Region,
		BaseEndpoint:               aws.String(c.Endpoint),
		UsePathStyle:               c.PathStyle,
		Credentials:                credentials.NewStaticCredentialsProvider(key, secret, getenv(c.SessionTokenEnv)),
		HTTPClient:                 httpClient,
		RetryMaxAttempts:           2,
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
	})
	p := &S3{ownedNodeReceipts: c.OwnedNodeReceipts, client: client, signer: s3.NewPresignClient(client), region: c.S3Region, origins: append([]string(nil), c.AllowedOrigins...), encryption: cloneEncryptionConfig(c.Encryption)}
	p.ownedNodeSettlements = c.OwnedNodeSettlements
	p.ownedNodeUsageCounters = c.OwnedNodeUsageCounters
	p.unversioned = unversioned
	p.alwaysVersioned = c.Versioning == BackendVersioningAlways
	if len(c.Encryption.Keys) != 0 {
		p.kms = kms.New(kms.Options{Region: c.S3Region, BaseEndpoint: stringPtrOrNil(c.Encryption.KMSEndpoint), Credentials: client.Options().Credentials, HTTPClient: encryptionKeyReadClient{base: httpClient}, RetryMaxAttempts: 1})
	}
	return p, nil
}

func (p *S3) CreateBucket(ctx context.Context, bucket string) error {
	return p.createBucket(ctx, bucket, false)
}

// CreateObjectLockBucket sends ObjectLockEnabledForBucket in CreateBucket.
// Providers such as OVHcloud accept Object Lock only here
// (ADR-20261119065000). The provider enables versioning with it.
func (p *S3) CreateObjectLockBucket(ctx context.Context, bucket string) error {
	return p.createBucket(ctx, bucket, true)
}

func (p *S3) createBucket(ctx context.Context, bucket string, objectLock bool) error {
	in := &s3.CreateBucketInput{Bucket: aws.String(bucket)}
	if objectLock {
		in.ObjectLockEnabledForBucket = aws.Bool(true)
	}
	// AWS requires omission in us-east-1; R2 signs with auto but does not
	// use it as a placement constraint.
	if p.region != "us-east-1" && p.region != "auto" {
		in.CreateBucketConfiguration = &types.CreateBucketConfiguration{LocationConstraint: types.BucketLocationConstraint(p.region)}
	}
	_, err := p.client.CreateBucket(ctx, in)
	var apiErr smithy.APIError
	if err != nil && (!errors.As(err, &apiErr) || apiErr.ErrorCode() != "BucketAlreadyOwnedByYou") {
		return normalize(err)
	}
	// No ACL is sent: the S3 default is private, and R2 does not implement
	// canned ACLs. The dedicated operator identity must not expose buckets.
	if len(p.origins) > 0 {
		_, err = p.client.PutBucketCors(ctx, &s3.PutBucketCorsInput{Bucket: aws.String(bucket), CORSConfiguration: &types.CORSConfiguration{CORSRules: []types.CORSRule{{AllowedOrigins: p.origins, AllowedMethods: []string{"GET", "HEAD", "PUT"}, AllowedHeaders: []string{"*"}, ExposeHeaders: []string{"ETag", "x-amz-checksum-crc32", "x-amz-checksum-crc32c", "x-amz-checksum-crc64nvme", "x-amz-checksum-sha1", "x-amz-checksum-sha256"}, MaxAgeSeconds: aws.Int32(3600)}}}}, func(o *s3.Options) { o.APIOptions = append(o.APIOptions, corsMD5Checksum) })
	}
	return normalize(err)
}

// Modern AWS SDKs send a mandatory CRC32 for PutBucketCors even with
// WhenRequired. Use the standard Content-MD5 form accepted by both AWS and
// compatible services (R2 does not implement that CRC32 CORS extension).
// This is scoped to CORS: object PUT signatures/checksums are unaffected.
func corsMD5Checksum(stack *middleware.Stack) error {
	if _, err := stack.Finalize.Remove("AWSChecksum:ComputeInputPayloadChecksum"); err != nil {
		return err
	}
	return stack.Build.Add(middleware.BuildMiddlewareFunc("GregaleCORSContentMD5", func(ctx context.Context, in middleware.BuildInput, next middleware.BuildHandler) (middleware.BuildOutput, middleware.Metadata, error) {
		req, ok := in.Request.(*smithyhttp.Request)
		if !ok {
			return middleware.BuildOutput{}, middleware.Metadata{}, ErrUnavailable
		}
		h := md5.New() // #nosec G401 -- Standard S3 Content-MD5 protocol checksum.
		if _, err := io.Copy(h, req.GetStream()); err != nil {
			return middleware.BuildOutput{}, middleware.Metadata{}, err
		}
		if err := req.RewindStream(); err != nil {
			return middleware.BuildOutput{}, middleware.Metadata{}, err
		}
		req.Header.Set("Content-MD5", base64.StdEncoding.EncodeToString(h.Sum(nil)))
		return next.HandleBuild(ctx, in)
	}), middleware.After)
}

func (p *S3) DeleteBucket(ctx context.Context, bucket string) error {
	missing := false
	out, err := p.client.DeleteBucket(ctx, &s3.DeleteBucketInput{Bucket: aws.String(bucket)}, func(o *s3.Options) {
		o.RetryMaxAttempts = 1
		o.HTTPClient = bucketDeleteProofClient{base: o.HTTPClient, missing: &missing}
	})
	if err != nil {
		var service smithy.APIError
		var response *smithyhttp.ResponseError
		if missing && errors.As(err, &service) && service.ErrorCode() == "NoSuchBucket" && errors.As(err, &response) && response.HTTPStatusCode() == http.StatusNotFound {
			return nil
		}
		if errors.Is(normalize(err), ErrNotFound) {
			return ErrUnavailable
		}
		return normalize(err)
	}
	if out == nil {
		return ErrUnavailable
	}
	response, ok := awsmiddleware.GetRawResponse(out.ResultMetadata).(*smithyhttp.Response)
	if !ok || response == nil || response.Response == nil || response.StatusCode != http.StatusNoContent {
		return ErrUnavailable
	}
	return nil
}

func (p *S3) ListObjects(ctx context.Context, bucket, prefix, cursor string, limit int32) (ObjectPage, error) {
	return p.ListObjectsDelimited(ctx, bucket, prefix, "", cursor, limit)
}

func (p *S3) ListObjectsDelimited(ctx context.Context, bucket, prefix, delimiter, cursor string, limit int32) (ObjectPage, error) {
	return p.ListObjectsV2(ctx, bucket, ObjectListRequest{Prefix: prefix, Delimiter: delimiter, Cursor: cursor, Limit: limit})
}

func (p *S3) ListObjectsV2(ctx context.Context, bucket string, request ObjectListRequest) (ObjectPage, error) {
	prefix, delimiter, cursor, limit := request.Prefix, request.Delimiter, request.Cursor, request.Limit
	if limit < 1 || limit > api.MaxObjectS3ListItems || !validVersionListText(prefix) || !validVersionListText(request.StartAfter) || !validVersionDelimiter(delimiter) || len(cursor) > api.MaxObjectS3ListCursorBytes {
		return ObjectPage{}, ErrInvalid
	}
	in := &s3.ListObjectsV2Input{Bucket: aws.String(bucket), Prefix: aws.String(prefix), Delimiter: aws.String(delimiter), MaxKeys: aws.Int32(limit), EncodingType: types.EncodingTypeUrl}
	if request.StartAfter != "" {
		in.StartAfter = aws.String(request.StartAfter)
	}
	if cursor != "" {
		in.ContinuationToken = aws.String(cursor)
	}
	// The caller meters each attempt before dispatch. SDK retries would spend
	// additional provider requests without another admission/reservation.
	out, err := p.client.ListObjectsV2(ctx, in, func(o *s3.Options) { o.RetryMaxAttempts = 1 })
	if err != nil {
		return ObjectPage{}, normalize(err)
	}
	return objectListingPage(out, request)
}

func (p *S3) DeleteObject(ctx context.Context, bucket, key string) error {
	// Ordinary deletion can create a fresh marker on every dispatch. An SDK
	// retry after a lost acknowledgment must never create another marker.
	_, err := p.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)}, func(o *s3.Options) { o.RetryMaxAttempts = 1 })
	return normalize(err)
}

func (p *S3) CopyObject(ctx context.Context, bucket string, r CopyObjectRequest) (CopyObjectResult, error) {
	return p.CopyObjectBetweenBuckets(ctx, bucket, bucket, r)
}

func (p *S3) CopyObjectBetweenBuckets(ctx context.Context, sourceBucket, destinationBucket string, r CopyObjectRequest) (CopyObjectResult, error) {
	in, err := copyObjectInput(sourceBucket, destinationBucket, r)
	if err != nil {
		return CopyObjectResult{}, err
	}
	out, err := p.client.CopyObject(ctx, in, func(o *s3.Options) { o.RetryMaxAttempts = 1 })
	if err != nil {
		return CopyObjectResult{}, normalize(err)
	}
	return copyObjectResult(out)
}

func copyObjectInput(sourceBucket, destinationBucket string, r CopyObjectRequest) (*s3.CopyObjectInput, error) {
	if r.SourceMetadataVersion != "" || len(r.SourceVersion) > 1024 || r.SourceVersion != "" && r.SourceProviderVersionID != "" {
		return nil, ErrInvalid
	}
	if r.SourceVersion != "" {
		r.SourceProviderVersionID = r.SourceVersion
	}
	if sourceBucket == "" || destinationBucket == "" {
		return nil, ErrInvalid
	}
	if !ValidKey(r.SourceKey) || !ValidKey(r.DestinationKey) || r.SourceProviderVersionID != "" && !validNativeVersionID(r.SourceProviderVersionID) {
		return nil, ErrInvalid
	}
	if r.MetadataDirective == "" {
		r.MetadataDirective = "COPY"
	}
	if r.MetadataDirective != "COPY" && r.MetadataDirective != "REPLACE" {
		return nil, ErrInvalid
	}
	if r.TaggingDirective == "" {
		r.TaggingDirective = "COPY"
	}
	if r.TaggingDirective != "COPY" && r.TaggingDirective != "REPLACE" {
		return nil, ErrInvalid
	}
	if r.TaggingDirective == "COPY" && len(r.Metadata.Tags) != 0 {
		return nil, ErrInvalid
	}
	if err := ValidateObjectMetadata(r.Metadata); err != nil {
		return nil, err
	}
	tagging, err := EncodeObjectTags(r.Metadata.Tags)
	if err != nil {
		return nil, err
	}
	return buildCopyObjectInput(sourceBucket, destinationBucket, r, tagging), nil
}

func buildCopyObjectInput(sourceBucket, destinationBucket string, r CopyObjectRequest, tagging string) *s3.CopyObjectInput {
	in := &s3.CopyObjectInput{
		Bucket:             aws.String(destinationBucket),
		CopySource:         aws.String(trackedCopySource(sourceBucket, r.SourceKey, CopySourceSnapshot{ProviderVersionID: r.SourceProviderVersionID})),
		Key:                aws.String(r.DestinationKey),
		Metadata:           r.Metadata.Metadata,
		ContentType:        stringPtrOrNil(r.Metadata.ContentType),
		CacheControl:       stringPtrOrNil(r.Metadata.CacheControl),
		ContentDisposition: stringPtrOrNil(r.Metadata.ContentDisposition),
		ContentEncoding:    stringPtrOrNil(r.Metadata.ContentEncoding),
		ContentLanguage:    stringPtrOrNil(r.Metadata.ContentLanguage),
		MetadataDirective:  types.MetadataDirective(r.MetadataDirective),
		TaggingDirective:   types.TaggingDirective(r.TaggingDirective),
	}
	if r.TaggingDirective == "REPLACE" {
		in.Tagging = aws.String(tagging)
	}
	return in
}

func copyObjectResult(out *s3.CopyObjectOutput) (CopyObjectResult, error) {
	if out == nil || out.CopyObjectResult == nil || !validUploadETag(aws.ToString(out.CopyObjectResult.ETag)) {
		return CopyObjectResult{}, ErrUnavailable
	}
	return CopyObjectResult{ETag: aws.ToString(out.CopyObjectResult.ETag), LastModified: aws.ToTime(out.CopyObjectResult.LastModified), ProviderVersionID: aws.ToString(out.VersionId)}, nil
}

func stringPtrOrNil(value string) *string {
	if value == "" {
		return nil
	}
	return aws.String(value)
}

// ReadObject is intentionally not part of the customer-facing Provider
// interface. It is used only by the operator-owned OVH access-log collector.
func (p *S3) ReadObject(ctx context.Context, bucket, key string) (io.ReadCloser, error) {
	out, err := p.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)}, func(o *s3.Options) {
		p.boundStreamClient(ctx, o)
	})
	if err != nil {
		return nil, normalize(err)
	}
	return out.Body, nil
}

// WriteObject is the server-side streaming path used by authenticated upload
// routes. The SDK receives the caller's reader directly; no request-sized
// buffer is created here.
func (p *S3) WriteObject(ctx context.Context, bucket, key string, body io.Reader, size int64, metadata ObjectMetadata) (UploadResult, error) {
	return p.writeObject(ctx, bucket, key, body, size, metadata, "")
}

func (p *S3) writeObject(ctx context.Context, bucket, key string, body io.Reader, size int64, metadata ObjectMetadata, receipt string) (UploadResult, error) {
	return p.writeObjectEncrypted(ctx, bucket, key, body, size, metadata, receipt, nil)
}

func (p *S3) writeObjectEncrypted(ctx context.Context, bucket, key string, body io.Reader, size int64, metadata ObjectMetadata, receipt string, encryption *ResolvedObjectEncryption) (UploadResult, error) {
	if !capturedWriteProtection(ctx).Empty() && strings.HasPrefix(aws.ToString(p.client.Options().BaseEndpoint), "http://") {
		if checksum, _ := ctx.Value(writeChecksumKey{}).(string); checksum == "" {
			return UploadResult{}, errors.Join(ErrWriteRejected, ErrUnsupported)
		}
	}

	if !ValidKey(key) || size < 0 || size > api.MaxObjectSinglePutBytes {
		return UploadResult{}, invalidS3Write(receipt)
	}
	if err := ValidateObjectMetadata(metadata); err != nil {
		if receipt != "" {
			return UploadResult{}, ErrWriteRejected
		}
		return UploadResult{}, err
	}
	tagging, err := EncodeObjectTags(metadata.Tags)
	if err != nil {
		if receipt != "" {
			return UploadResult{}, ErrWriteRejected
		}
		return UploadResult{}, err
	}
	objectMetadata := metadata.Metadata
	if receipt != "" {
		objectMetadata = cloneMetadata(metadata.Metadata)
		if objectMetadata == nil {
			objectMetadata = map[string]string{}
		}
		objectMetadata[ReservedUploadReceiptMetadataKey] = receipt
	}
	in := &s3.PutObjectInput{
		Bucket: aws.String(bucket), Key: aws.String(key), Body: io.LimitReader(body, size), ContentLength: aws.Int64(size),
		ContentType: stringPtrOrNil(metadata.ContentType), ContentEncoding: stringPtrOrNil(metadata.ContentEncoding),
		ContentLanguage: stringPtrOrNil(metadata.ContentLanguage), CacheControl: stringPtrOrNil(metadata.CacheControl),
		ContentDisposition: stringPtrOrNil(metadata.ContentDisposition), Metadata: objectMetadata,
	}
	if tagging != "" {
		in.Tagging = aws.String(tagging)
	}
	applyPutEncryption(in, encryption)
	applyPutProtection(ctx, in)
	if encryption != nil {
		if err := beforeEncryptionWrite(ctx); err != nil {
			return UploadResult{}, errors.Join(ErrWriteRejected, err)
		}
	}
	out, err := p.client.PutObject(ctx, in, func(o *s3.Options) {
		o.APIOptions = append(o.APIOptions, v4.SwapComputePayloadSHA256ForUnsignedPayloadMiddleware)
		p.boundStreamClient(ctx, o)
		if receipt != "" {
			o.RetryMaxAttempts = 1
		}
	})
	if err != nil {
		if receipt != "" && definiteS3WriteRejection(err) && !p.ownedReceiptConflict(err) {
			if encryption != nil {
				return UploadResult{}, errors.Join(ErrWriteRejected, normalize(err))
			}
			return UploadResult{}, ErrWriteRejected
		}
		return UploadResult{}, normalize(err)
	}
	if out == nil || !validUploadETag(aws.ToString(out.ETag)) || !validTrackedProofHeaders(out.ResultMetadata, ReservedUploadReceiptMetadataKey) || !validCopySnapshotVersion(out.ResultMetadata, aws.ToString(out.VersionId), "") || multipartResultIsMarker(out.ResultMetadata) || !validEncryptionResponse(out.ResultMetadata, encryption) {
		return UploadResult{}, ErrUnavailable
	}
	result := UploadResult{Encryption: publicObjectEncryption(encryption), ETag: aws.ToString(out.ETag), ProviderVersionID: aws.ToString(out.VersionId)}
	if !capturedWriteProtection(ctx).Empty() {
		result.VerifiedProtection, err = p.ConfirmObjectWriteProtection(ctx, bucket, key, result.ProviderVersionID, receipt, size, false, result.ETag)
		if err != nil {
			return UploadResult{}, err
		}
	}
	return result, nil
}

func (p *S3) ObjectSize(ctx context.Context, bucket, key string) (int64, error) {
	if !ValidKey(key) {
		return 0, ErrInvalid
	}
	out, err := p.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
	if err != nil {
		return 0, normalize(err)
	}
	if aws.ToInt64(out.ContentLength) < 0 {
		return 0, ErrUnavailable
	}
	return aws.ToInt64(out.ContentLength), nil
}

func (p *S3) Presign(ctx context.Context, bucket string, r SignRequest) (SignedRequest, error) {
	if r.VersionID != "" {
		return SignedRequest{}, ErrInvalid
	}
	return p.presign(ctx, bucket, r, ObjectWriteConditions{}, "")
}

func (p *S3) PresignConditionalPut(ctx context.Context, bucket string, r SignRequest, conditions ObjectWriteConditions) (SignedRequest, error) {
	if r.Method != http.MethodPut {
		return SignedRequest{}, ErrInvalid
	}
	return p.presign(ctx, bucket, r, conditions, "")
}

func (p *S3) presign(ctx context.Context, bucket string, r SignRequest, conditions ObjectWriteConditions, receipt string) (SignedRequest, error) {
	return p.presignEncrypted(ctx, bucket, r, conditions, receipt, nil)
}

func (p *S3) presignEncrypted(ctx context.Context, bucket string, r SignRequest, conditions ObjectWriteConditions, receipt string, encryption *ResolvedObjectEncryption) (SignedRequest, error) {
	var err error
	conditions, err = signWriteConditions(r, conditions)
	if err != nil {
		return SignedRequest{}, err
	}
	if r.Encryption != nil || r.Protection != nil || r.ChecksumMode != "" || r.Method == http.MethodGet && r.IfMatch != "" {
		return SignedRequest{}, ErrUnsupported // The branded broker consumes these managed request fields.
	}
	if err := r.Validate(api.MaxObjectSinglePutBytes); err != nil {
		return SignedRequest{}, err
	}
	ttl := time.Duration(r.ExpiresIn) * time.Second
	if ttl == 0 {
		ttl = 5 * time.Minute
	}
	options := func(o *s3.PresignOptions) {
		o.Expires = ttl
		if encryption != nil || !capturedWriteProtection(ctx).Empty() || r.ChecksumSHA256 != "" {
			// Keep every captured cipher field in signed headers. The SDK's
			// hoisting allowlist otherwise moves bucket-key-enabled to the URL.
			o.Presigner = v4.NewSigner(func(s *v4.SignerOptions) {
				s.DisableURIPathEscaping = true
				s.DisableHeaderHoisting = true
			})
		}
	}
	result := SignedRequest{Method: r.Method, Headers: map[string]string{}, ExpiresAt: time.Now().UTC().Add(ttl)}
	switch r.Method {
	case http.MethodPut:
		contentType := r.ContentType
		if contentType == "" {
			contentType = "application/octet-stream"
		}
		tagging, err := EncodeObjectTags(r.Tags)
		if err != nil {
			return SignedRequest{}, err
		}
		metadata := r.Metadata
		if receipt != "" {
			metadata = cloneMetadata(metadata)
			if metadata == nil {
				metadata = map[string]string{}
			}
			metadata[ReservedUploadReceiptMetadataKey] = receipt
		}
		in := &s3.PutObjectInput{
			Bucket: aws.String(bucket), Key: aws.String(r.Key), ContentLength: r.SizeBytes, ContentType: aws.String(contentType),
			CacheControl: stringPtrOrNil(r.CacheControl), ContentDisposition: stringPtrOrNil(r.ContentDisposition),
			ContentEncoding: stringPtrOrNil(r.ContentEncoding), ContentLanguage: stringPtrOrNil(r.ContentLanguage),
			Metadata: metadata,
			IfMatch:  stringPtrOrNil(conditions.IfMatch), IfNoneMatch: stringPtrOrNil(conditions.IfNoneMatch),
			ChecksumSHA256: stringPtrOrNil(r.ChecksumSHA256),
		}
		applyPutEncryption(in, encryption)
		applyPutProtection(ctx, in)
		if tagging != "" {
			in.Tagging = aws.String(tagging)
		}
		// The SDK does not sign Content-Length: 0. Binding the standard S3
		// empty-body digest prevents using that URL for a nonempty upload.
		if *r.SizeBytes == 0 {
			in.ContentMD5 = aws.String("1B2M2Y8AsgTpgAmY7PhCfg==")
		}
		out, err := p.signer.PresignPutObject(ctx, in, options)
		if err != nil {
			return SignedRequest{}, ErrUnavailable
		}
		// Refuse to issue a URL if the SDK drops the upload length binding.
		if (*r.SizeBytes > 0 && out.SignedHeader.Get("Content-Length") == "") || (*r.SizeBytes == 0 && out.SignedHeader.Get("Content-Md5") != "1B2M2Y8AsgTpgAmY7PhCfg==") {
			return SignedRequest{}, ErrUnavailable
		}
		signedURL, parseErr := url.Parse(out.URL)
		if parseErr != nil || signedURL == nil || !validProtectedSignedPut(ctx, out.SignedHeader, signedURL.Query().Get("X-Amz-SignedHeaders")) {
			return SignedRequest{}, ErrUnavailable
		}
		if r.ChecksumSHA256 != "" && (!oneEncryptionHeader(out.SignedHeader, "X-Amz-Checksum-Sha256", r.ChecksumSHA256) || !strings.Contains(";"+signedURL.Query().Get("X-Amz-SignedHeaders")+";", ";x-amz-checksum-sha256;")) {
			return SignedRequest{}, ErrUnavailable
		}
		result.URL = out.URL
		for name, values := range out.SignedHeader {
			if !strings.EqualFold(name, "Host") {
				result.Headers[name] = strings.Join(values, ",")
			}
		}
		result.Headers["Content-Type"] = contentType
		if encryption != nil && !validEncryptedSignedPut(out, encryption) {
			return SignedRequest{}, ErrUnavailable
		}
	case http.MethodGet:
		out, err := p.presignGetObject(ctx, bucket, r.Key, options, true)
		if err != nil {
			return SignedRequest{}, ErrUnavailable
		}
		result.URL = out
	default:
		out, err := p.signer.PresignHeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String(r.Key)}, options)
		if err != nil {
			return SignedRequest{}, ErrUnavailable
		}
		result.URL = out.URL
	}
	return result, nil
}

func (p *S3) PresignObjectRead(ctx context.Context, bucket, method, key string, expiresIn int64) (SignedRequest, error) {
	r := SignRequest{Method: method, Key: key, ExpiresIn: expiresIn}
	if err := r.Validate(api.MaxObjectSinglePutBytes); err != nil || method != http.MethodGet && method != http.MethodHead {
		return SignedRequest{}, ErrInvalid
	}
	ttl := time.Duration(expiresIn) * time.Second
	if ttl == 0 {
		ttl = 5 * time.Minute
	}
	options := func(o *s3.PresignOptions) { o.Expires = ttl }
	result := SignedRequest{Method: method, Headers: map[string]string{}, ExpiresAt: time.Now().UTC().Add(ttl)}
	if method == http.MethodGet {
		out, err := p.presignGetObject(ctx, bucket, key, options, false)
		if err != nil {
			return SignedRequest{}, ErrUnavailable
		}
		result.URL = out
		return result, nil
	}
	out, err := p.signer.PresignHeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)}, options)
	if err != nil {
		return SignedRequest{}, ErrUnavailable
	}
	result.URL = out.URL
	return result, nil
}

// PresignChecksumRead signs the checksum request along with the read. A
// checksum header added after signing is not portable across S3 providers.
func (p *S3) PresignChecksumRead(ctx context.Context, bucket, method, key string, expiresIn int64) (SignedRequest, error) {
	if err := (SignRequest{Method: method, Key: key, ExpiresIn: expiresIn}).Validate(api.MaxObjectSinglePutBytes); err != nil {
		return SignedRequest{}, err
	}
	ttl := time.Duration(expiresIn) * time.Second
	if ttl == 0 {
		ttl = 5 * time.Minute
	}
	options := func(o *s3.PresignOptions) { o.Expires = ttl }
	var value string
	var headers http.Header
	switch method {
	case http.MethodGet:
		out, err := p.signer.PresignGetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key), ChecksumMode: types.ChecksumModeEnabled}, options)
		if err != nil {
			return SignedRequest{}, ErrUnavailable
		}
		value, headers = out.URL, out.SignedHeader
	case http.MethodHead:
		out, err := p.signer.PresignHeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String(key), ChecksumMode: types.ChecksumModeEnabled}, options)
		if err != nil {
			return SignedRequest{}, ErrUnavailable
		}
		value, headers = out.URL, out.SignedHeader
	default:
		return SignedRequest{}, ErrInvalid
	}
	result := SignedRequest{URL: value, Method: method, Headers: map[string]string{}, ExpiresAt: time.Now().UTC().Add(ttl)}
	for name, values := range headers {
		if !strings.EqualFold(name, "Host") {
			result.Headers[name] = strings.Join(values, ",")
		}
	}
	return result, nil
}

func (p *S3) presignGetObject(ctx context.Context, bucket, key string, options func(*s3.PresignOptions), forceDownload bool) (string, error) {
	in := &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)}
	if forceDownload {
		in.ResponseContentDisposition = aws.String("attachment")
		in.ResponseContentType = aws.String("application/octet-stream")
	}
	out, err := p.signer.PresignGetObject(ctx, in, options)
	if err != nil {
		return "", err
	}
	return out.URL, nil
}

func (p *S3) GetObjectTags(ctx context.Context, bucket, key string) (map[string]string, error) {
	out, err := p.GetObjectVersionTags(ctx, bucket, key, "")
	return out.Tags, err
}

func (p *S3) PutObjectTags(ctx context.Context, bucket, key string, tags map[string]string) error {
	_, err := p.PutObjectVersionTags(ctx, bucket, key, "", tags)
	return err
}

func (p *S3) DeleteObjectTags(ctx context.Context, bucket, key string) error {
	_, err := p.DeleteObjectVersionTags(ctx, bucket, key, "")
	return err
}

func (p *S3) EnsureMultipartUpload(ctx context.Context, bucket string, r MultipartCreateRequest) (string, error) {
	return p.ensureMultipartEncrypted(ctx, bucket, r, nil)
}

func (p *S3) ensureMultipartEncrypted(ctx context.Context, bucket string, r MultipartCreateRequest, encryption *ResolvedObjectEncryption) (string, error) {
	if !validMultipartCreateRequest(r) {
		return "", ErrInvalid
	}
	// A Gregale bucket does not expose native provider credentials. Combined
	// with the catalog's one-live-session-per-key rule, an exact-key upload is
	// the recovery identity when an initiate response is lost.
	found, err := p.discoverMultipartUpload(ctx, bucket, r)
	if err != nil {
		return "", err
	}
	if found != "" {
		if p.ownedNodeReceipts && found != ownedMultipartID(r.SessionID) {
			return "", ErrConflict
		}
		return found, nil
	}
	return p.createMultipartEncrypted(ctx, bucket, r, encryption, nil)
}

func (p *S3) createMultipartEncrypted(ctx context.Context, bucket string, r MultipartCreateRequest, encryption *ResolvedObjectEncryption, dispatch func(context.Context) error) (string, error) {
	// Recovery only adopts an existing private upload. An enabled-key probe is
	// required when creating a new upload, never when recovering its identity.
	if encryption != nil {
		if err := p.CheckEncryptionKey(ctx, *encryption); err != nil {
			return "", err
		}
	}
	contentType := r.Metadata.ContentType
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	metadata := make(map[string]string, len(r.Metadata.Metadata)+1)
	for key, value := range r.Metadata.Metadata {
		metadata[key] = value
	}
	metadata[ReservedMultipartSessionMetadataKey] = r.SessionID
	tagging, err := EncodeObjectTags(r.Metadata.Tags)
	if err != nil {
		return "", err
	}
	in := &s3.CreateMultipartUploadInput{
		Bucket: aws.String(bucket), Key: aws.String(r.Key), ContentType: aws.String(contentType),
		CacheControl: stringPtrOrNil(r.Metadata.CacheControl), ContentDisposition: stringPtrOrNil(r.Metadata.ContentDisposition),
		ContentEncoding: stringPtrOrNil(r.Metadata.ContentEncoding), ContentLanguage: stringPtrOrNil(r.Metadata.ContentLanguage),
		Metadata: metadata,
	}
	if !r.Checksum.Valid() {
		return "", ErrInvalid
	}
	in.ChecksumAlgorithm = types.ChecksumAlgorithm(r.Checksum.Algorithm)
	in.ChecksumType = types.ChecksumType(r.Checksum.Type)
	applyMultipartEncryption(in, encryption)
	applyMultipartProtection(ctx, in)
	if tagging != "" {
		in.Tagging = aws.String(tagging)
	}
	if r.BeforeRequest != nil {
		if err := r.BeforeRequest(ctx); err != nil {
			return "", err
		}
	}
	if dispatch != nil {
		if err := dispatch(ctx); err != nil {
			return "", err
		}
	}
	// Initiation is not idempotent. A retry can create a second native upload
	// after a lost acknowledgment; durable callers must retain dispatch evidence.
	out, err := p.client.CreateMultipartUpload(ctx, in, func(o *s3.Options) { o.RetryMaxAttempts = 1 })
	if err != nil {
		return "", p.normalizeMultipartError(err)
	}
	if out == nil || !validEncryptionResponse(out.ResultMetadata, encryption) {
		return "", ErrUnavailable
	}
	id := aws.ToString(out.UploadId)
	if !validMultipartUploadID(id) {
		return "", ErrUnavailable
	}
	return id, nil
}

func (p *S3) PresignMultipartPart(ctx context.Context, bucket string, r MultipartPartRequest) (SignedRequest, error) {
	if !ValidKey(r.Key) || r.ProviderUploadID == "" || r.PartNumber < 1 || r.PartNumber > api.MaxMultipartParts || r.SizeBytes < 1 || r.SizeBytes > api.MaxObjectSinglePutBytes || r.ExpiresIn < 0 || r.ExpiresIn > api.ObjectMultipartPartURLMaxTTLSeconds {
		return SignedRequest{}, ErrInvalid
	}
	ttl := time.Duration(r.ExpiresIn) * time.Second
	if ttl == 0 {
		ttl = time.Duration(api.ObjectMultipartPartURLDefaultTTLSeconds) * time.Second
	}
	in := &s3.UploadPartInput{
		Bucket: aws.String(bucket), Key: aws.String(r.Key), UploadId: aws.String(r.ProviderUploadID),
		PartNumber: aws.Int32(r.PartNumber), ContentLength: aws.Int64(r.SizeBytes),
	}
	checksum, _ := ctx.Value(writeChecksumKey{}).(string)
	protected := !capturedWriteProtection(ctx).Empty()
	if protected {
		if checksum == "" {
			return SignedRequest{}, ErrConfiguration
		}
		in.ContentMD5 = aws.String(checksum)
	}
	if !r.Checksum.Empty() {
		if !r.Checksum.Policy.Valid() || !objectchecksum.ValidPart(r.Checksum.Algorithm, r.Checksum.Value) {
			return SignedRequest{}, ErrInvalid
		}
		setPartChecksum(in, r.Checksum)
	}
	if r.OwnedAttemptID != "" && (!p.ownedNodeReceipts || !objectrecovery.ValidPartAttempt(r.OwnedAttemptID)) {
		return SignedRequest{}, ErrInvalid
	}
	out, err := p.signer.PresignUploadPart(ctx, in, func(o *s3.PresignOptions) {
		o.Expires = ttl
		if r.OwnedAttemptID != "" {
			o.ClientOptions = append(o.ClientOptions, func(o *s3.Options) {
				o.APIOptions = append(o.APIOptions, smithyhttp.SetHeaderValue(objectrecovery.MultipartPartAttemptHeader, r.OwnedAttemptID))
			})
		}
	})
	if err != nil || out == nil || out.SignedHeader.Get("Content-Length") == "" {
		return SignedRequest{}, ErrUnavailable
	}
	if r.OwnedAttemptID != "" && out.SignedHeader.Get(objectrecovery.MultipartPartAttemptHeader) != r.OwnedAttemptID {
		return SignedRequest{}, ErrUnavailable
	}
	if protected {
		u, err := url.Parse(out.URL)
		if err != nil || u == nil || !oneEncryptionHeader(out.SignedHeader, "Content-Md5", checksum) || !strings.Contains(";"+u.Query().Get("X-Amz-SignedHeaders")+";", ";content-md5;") {
			return SignedRequest{}, ErrUnavailable
		}
	}
	result := SignedRequest{URL: out.URL, Method: http.MethodPut, Headers: map[string]string{}, ExpiresAt: time.Now().UTC().Add(ttl)}
	for name, values := range out.SignedHeader {
		if !strings.EqualFold(name, "Host") {
			result.Headers[name] = strings.Join(values, ",")
		}
	}
	return result, nil
}

func (p *S3) ListMultipartParts(ctx context.Context, bucket string, r MultipartListPartsRequest) (MultipartPartsPage, error) {
	if !ValidKey(r.Key) || !validMultipartUploadID(r.ProviderUploadID) || r.PartNumberMarker < 0 || r.PartNumberMarker > api.MaxMultipartParts || r.Limit < 1 || r.Limit > api.MaxObjectS3ListItems {
		return MultipartPartsPage{}, ErrInvalid
	}
	out, err := p.client.ListParts(ctx, &s3.ListPartsInput{
		Bucket: aws.String(bucket), Key: aws.String(r.Key), UploadId: aws.String(r.ProviderUploadID),
		PartNumberMarker: aws.String(strconv.FormatInt(int64(r.PartNumberMarker), 10)), MaxParts: aws.Int32(r.Limit),
	}, func(o *s3.Options) { o.RetryMaxAttempts = 1 })
	if err != nil {
		return MultipartPartsPage{}, p.normalizeMultipartError(err)
	}
	return multipartPartsPage(out, bucket, r)
}

func (p *S3) CompleteMultipartUpload(ctx context.Context, bucket string, r MultipartCompleteRequest) error {
	return p.completeMultipartUpload(ctx, bucket, r, ObjectWriteConditions{})
}

func (p *S3) CompleteConditionalMultipartUpload(ctx context.Context, bucket string, r MultipartCompleteRequest, c ObjectWriteConditions) error {
	if !c.Valid() || c.Empty() {
		return ErrInvalid
	}
	return p.completeMultipartUpload(ctx, bucket, r, c)
}

func (p *S3) completeMultipartUpload(ctx context.Context, bucket string, r MultipartCompleteRequest, c ObjectWriteConditions) error {
	_, err := p.CompleteMultipartWithResult(ctx, bucket, r, c)
	return err
}

func (p *S3) AbortMultipartUpload(ctx context.Context, bucket string, r MultipartAbortRequest) error {
	if !ValidKey(r.Key) || r.ProviderUploadID == "" {
		return ErrInvalid
	}
	_, err := p.client.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{
		Bucket: aws.String(bucket), Key: aws.String(r.Key), UploadId: aws.String(r.ProviderUploadID),
	})
	err = p.normalizeMultipartError(err)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

func normalize(err error) error {
	if err == nil {
		return nil
	}
	var e smithy.APIError
	if errors.As(err, &e) {
		switch e.ErrorCode() {
		case "AccessDenied", "InvalidAccessKeyId", "SignatureDoesNotMatch", "ExpiredToken", "InvalidToken", "AuthorizationHeaderMalformed", "KMS.AccessDeniedException", "KMS.NotFoundException", "KMS.DisabledException", "KMS.InvalidStateException", "KMS.InvalidKeyUsageException", "KMS.KMSInvalidStateException":
			return ErrConfiguration
		case "NoSuchBucket", "NoSuchKey", "NoSuchUpload", "NoSuchVersion", "NotFound":
			return ErrNotFound
		case "BucketNotEmpty":
			return ErrNotEmpty
		case "BucketAlreadyExists", "OperationAborted":
			return ErrConflict
		case "InvalidArgument", "InvalidRequest", "InvalidPart", "InvalidPartOrder", "EntityTooSmall", "EntityTooLarge":
			return ErrInvalid
		}
	}
	return ErrUnavailable
}
