package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// ObjectBucket is a customer-owned logical bucket. Physical upstream names,
// operator identities, credentials and operation leases are not public fields.
type ObjectBucket struct {
	ID                              string    `json:"id"`
	Name                            string    `json:"name"`
	Scope                           string    `json:"scope"`
	Region                          string    `json:"region"`
	State                           string    `json:"state"`
	Public                          bool      `json:"public"`
	ServeAt                         string    `json:"serve_at,omitempty"`
	CreatedAt                       time.Time `json:"created_at"`
	ConditionalMultipart            bool      `json:"conditional_multipart,omitempty"`
	MultipartChecksumSHA256         bool      `json:"multipart_checksum_sha256,omitempty"`
	SignedPutChecksumSHA256         bool      `json:"signed_put_checksum_sha256,omitempty"`
	VerifiedDownloadSHA256          bool      `json:"verified_download_sha256,omitempty"`
	VerifiedMultipartDownloadSHA256 bool      `json:"verified_multipart_download_sha256,omitempty"`
	ResumableVerifiedDownloads      bool      `json:"resumable_verified_downloads,omitempty"`
}

// ObjectBucketUploadCapacity is a quota snapshot for writes to one bucket.
type ObjectBucketUploadCapacity struct {
	Fresh                bool   `json:"fresh"`
	BillingScope         string `json:"billing_scope"`
	BucketAvailableBytes *int64 `json:"bucket_available_bytes,omitempty"`
	SharedAvailableBytes *int64 `json:"shared_available_bytes,omitempty"`
	UnfinishedUploads    int64  `json:"unfinished_uploads"`
}

type ObjectBucketList struct {
	Items         []ObjectBucket `json:"items"`
	Enabled       bool           `json:"enabled"`
	Regions       []string       `json:"regions"`
	DefaultRegion string         `json:"default_region"`
	// DefaultScope is where a bucket created or declared without an
	// environment belongs: production for an app in a production release
	// (ADR-20261223170000), else default. Empty from an older server.
	DefaultScope           string `json:"default_scope,omitempty"`
	MaxUploadBytes         int64  `json:"max_upload_bytes"`
	MaxBucketsPerApp       int    `json:"max_buckets_per_app"`
	MaxSinglePutBytes      int64  `json:"max_single_put_bytes,omitempty"`
	MaxPartBytes           int64  `json:"max_part_bytes,omitempty"`
	TransferTimeoutSeconds int64  `json:"transfer_timeout_seconds,omitempty"`
	UploadProfile          string `json:"upload_profile,omitempty"`
}

type ObjectEncryption struct {
	Algorithm        string `json:"algorithm,omitempty"`
	KeyID            string `json:"key_id,omitempty"`
	BucketKeyEnabled *bool  `json:"bucket_key_enabled,omitempty"`
	Context          string `json:"context,omitempty"`
}

// ObjectDownloadResumeRange identifies the remaining bytes of a multipart download.
type ObjectDownloadResumeRange struct {
	Offset    int64 `json:"offset"`
	SizeBytes int64 `json:"size_bytes"`
}

// ObjectDownloadPartResumeRange selects the unread byte interval of one verified part.
type ObjectDownloadPartResumeRange struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
}

type ObjectSignRequest struct {
	VersionID          string                         `json:"version_id,omitempty"`
	PartNumber         *int32                         `json:"part_number,omitempty"`
	IfMatch            string                         `json:"if_match,omitempty"`
	IfNoneMatch        string                         `json:"if_none_match,omitempty"`
	Method             string                         `json:"method"`
	Key                string                         `json:"key"`
	ExpiresIn          int64                          `json:"expires_in,omitempty"`
	SizeBytes          *int64                         `json:"size_bytes,omitempty"`
	ChecksumSHA256     string                         `json:"checksum_sha256,omitempty"`
	ChecksumMode       string                         `json:"checksum_mode,omitempty"`
	VerifyMultipart    bool                           `json:"verify_multipart,omitempty"`
	ResumeRange        *ObjectDownloadResumeRange     `json:"resume_range,omitempty"`
	PartResumeRange    *ObjectDownloadPartResumeRange `json:"part_resume_range,omitempty"`
	ContentType        string                         `json:"content_type,omitempty"`
	CacheControl       string                         `json:"cache_control,omitempty"`
	ContentDisposition string                         `json:"content_disposition,omitempty"`
	ContentEncoding    string                         `json:"content_encoding,omitempty"`
	ContentLanguage    string                         `json:"content_language,omitempty"`
	Metadata           map[string]string              `json:"metadata,omitempty"`
	Tags               map[string]string              `json:"tags,omitempty"`
	Encryption         *ObjectEncryption              `json:"encryption,omitempty"`
	Protection         *ObjectWriteProtection         `json:"protection,omitempty"`
}

// ObjectMultipartDownloadChecksum describes a checksummed object's ordered parts.
type ObjectMultipartDownloadChecksum struct {
	ChecksumSHA256 string                        `json:"checksum_sha256"`
	Parts          []ObjectMultipartDownloadPart `json:"parts"`
}

type ObjectMultipartDownloadPart struct {
	PartNumber     int32  `json:"part_number"`
	SizeBytes      int64  `json:"size_bytes"`
	ChecksumSHA256 string `json:"checksum_sha256"`
}

type ObjectSignedRequest struct {
	URL               string                           `json:"url"`
	Method            string                           `json:"method"`
	Headers           map[string]string                `json:"headers"`
	ExpiresAt         time.Time                        `json:"expires_at"`
	UploadID          string                           `json:"upload_id,omitempty"`
	MultipartChecksum *ObjectMultipartDownloadChecksum `json:"multipart_checksum,omitempty"`
}

// SignBucketObject contacts the control API. Execute its returned URL using
// ordinary HTTP with only the returned headers, without the API bearer token.
func (c *PreviewClient) SignBucketObject(ctx context.Context, slug, bucket string, req ObjectSignRequest) (ObjectSignedRequest, error) {
	var out ObjectSignedRequest
	err := c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/buckets/"+url.PathEscape(bucket)+"/signed-url", req, &out)
	return out, err
}

func (c *Client) GetObjectBucketUploadCapacity(ctx context.Context, slug, bucket string) (ObjectBucketUploadCapacity, error) {
	var out ObjectBucketUploadCapacity
	path := "/v1/apps/" + url.PathEscape(slug) + "/buckets/" + url.PathEscape(bucket) + "/upload-capacity"
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

func (c *PreviewClient) ListObjectBuckets(ctx context.Context, slug string) (ObjectBucketList, error) {
	var out ObjectBucketList
	err := c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/buckets", nil, &out)
	return out, err
}
