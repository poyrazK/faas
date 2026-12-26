package api

import (
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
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
	ConditionalMultipart            bool      `json:"conditional_multipart,omitempty"`
	MultipartChecksumSHA256         bool      `json:"multipart_checksum_sha256,omitempty"`
	SignedPutChecksumSHA256         bool      `json:"signed_put_checksum_sha256,omitempty"`
	VerifiedDownloadSHA256          bool      `json:"verified_download_sha256,omitempty"`
	VerifiedMultipartDownloadSHA256 bool      `json:"verified_multipart_download_sha256,omitempty"`
	ResumableVerifiedDownloads      bool      `json:"resumable_verified_downloads,omitempty"`
	CreatedAt                       time.Time `json:"created_at"`
	// Retry is set while a create or delete has failed at least once and
	// Gregale is retrying it, so a bucket stuck in provisioning or deleting
	// says why and when the next attempt runs.
	Retry *ObjectBucketRetry `json:"retry,omitempty"`
}

// ObjectBucketRetry explains a bucket operation Gregale is retrying. Reason
// is one of the ObjectBucketRetry* codes; Detail is the matching sentence.
type ObjectBucketRetry struct {
	Reason   string    `json:"reason"`
	Detail   string    `json:"detail"`
	Attempts int32     `json:"attempts"`
	RetryAt  time.Time `json:"retry_at"`
}

// Bucket retry reasons, the bounded codes apid records for a failed create or
// delete. They never carry provider messages.
const (
	ObjectBucketRetryTemporary      = "temporary"
	ObjectBucketRetryConflict       = "conflict"
	ObjectBucketRetryConfiguration  = "configuration"
	ObjectBucketRetryInvalid        = "invalid"
	ObjectBucketRetryProtected      = "protected"
	ObjectBucketRetryCleanupPending = "cleanup_pending"
)

// ObjectBucketRetryDetail is the customer-facing sentence for a retry reason.
func ObjectBucketRetryDetail(reason string) string {
	switch reason {
	case ObjectBucketRetryTemporary:
		return "The storage provider did not complete the request; Gregale retries automatically."
	case ObjectBucketRetryConflict:
		return "The storage provider reported a conflicting operation on this bucket; Gregale retries automatically."
	case ObjectBucketRetryConfiguration:
		return "The storage provider is refusing Gregale's credentials. Operators have been alerted; Gregale retries every hour."
	case ObjectBucketRetryInvalid:
		return "The storage provider rejected the request; Gregale retries every hour. Contact support if the bucket stays stuck."
	case ObjectBucketRetryProtected:
		return "The bucket still holds objects under retention or a legal hold; deletion continues after they expire or the hold is removed."
	case ObjectBucketRetryCleanupPending:
		return "Gregale is still removing the bucket's objects before deleting it."
	default:
		return "Gregale is retrying this bucket operation."
	}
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

// ObjectDownloadResumeRange identifies the remaining bytes of a multipart download.
type ObjectDownloadResumeRange struct {
	Offset    int64 `json:"offset"`
	SizeBytes int64 `json:"size_bytes"`
}

// ObjectDownloadPartResumeRange is the inclusive object byte interval left in a part.
type ObjectDownloadPartResumeRange struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
}

func (r ObjectDownloadPartResumeRange) Valid() bool {
	return r.Start > 0 && r.Start <= r.End && r.End < MaxObjectUploadBytes
}

func (r ObjectDownloadPartResumeRange) Size() int64 {
	return r.End - r.Start + 1
}

func (r ObjectDownloadPartResumeRange) RangeHeader() string {
	return "bytes=" + r.byteInterval()
}

func (r ObjectDownloadPartResumeRange) ContentRangeHeader(objectSize int64) string {
	return "bytes " + r.byteInterval() + "/" + strconv.FormatInt(objectSize, 10)
}

func (r ObjectDownloadPartResumeRange) byteInterval() string {
	return strconv.FormatInt(r.Start, 10) + "-" + strconv.FormatInt(r.End, 10)
}

type ObjectSignRequest struct {
	Method             string                         `json:"method"`
	Key                string                         `json:"key"`
	VersionID          string                         `json:"version_id,omitempty"`
	PartNumber         *int32                         `json:"part_number,omitempty"`
	IfMatch            string                         `json:"if_match,omitempty"`
	IfNoneMatch        string                         `json:"if_none_match,omitempty"`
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

func (r ObjectDownloadResumeRange) Valid() bool {
	return r.Offset > 0 && r.Offset < r.SizeBytes && r.SizeBytes <= MaxObjectUploadBytes
}

// RangeHeader fixes both ends so a provider cannot serve bytes beyond the selected object.
func (r ObjectDownloadResumeRange) RangeHeader() string {
	return "bytes=" + r.byteInterval()
}

func (r ObjectDownloadResumeRange) ContentRangeHeader() string {
	return "bytes " + r.byteInterval() + "/" + strconv.FormatInt(r.SizeBytes, 10)
}

func (r ObjectDownloadResumeRange) byteInterval() string {
	return strconv.FormatInt(r.Offset, 10) + "-" + strconv.FormatInt(r.SizeBytes-1, 10)
}

// ValidSignedPartRead freezes a GET to one part of a selected revision.
func (r ObjectSignRequest) ValidSignedPartRead() bool {
	if r.Method != http.MethodGet || r.PartNumber == nil || *r.PartNumber < 1 ||
		*r.PartNumber > MaxMultipartParts || r.IfNoneMatch != "" ||
		(r.ChecksumMode != "" && r.ChecksumMode != "ENABLED") || r.VerifyMultipart || r.ResumeRange != nil ||
		r.PartResumeRange != nil && (!r.PartResumeRange.Valid() || r.ChecksumMode != "") {
		return false
	}
	if r.VersionID != "" {
		return r.VersionID != "null" && r.IfMatch == ""
	}
	return validStrongObjectETag(r.IfMatch)
}

// ValidSignedConditionalRead binds a stored-byte GET to one current ETag.
func (r ObjectSignRequest) ValidSignedConditionalRead() bool {
	return r.Method == http.MethodGet && r.VersionID == "" && r.IfNoneMatch == "" &&
		r.PartNumber == nil && r.ChecksumMode == "" && !r.VerifyMultipart &&
		r.ResumeRange == nil && r.PartResumeRange == nil && validStrongObjectETag(r.IfMatch)
}

// ValidSignedChecksumRead freezes a GET to one current ETag or owned version.
func (r ObjectSignRequest) ValidSignedChecksumRead() bool {
	if r.Method != http.MethodGet || r.PartNumber != nil || r.ChecksumMode != "ENABLED" || r.IfNoneMatch != "" ||
		r.PartResumeRange != nil || r.ResumeRange != nil && (!r.VerifyMultipart || !r.ResumeRange.Valid()) {
		return false
	}
	if r.VersionID != "" {
		return r.IfMatch == ""
	}
	return validStrongObjectETag(r.IfMatch)
}

func validStrongObjectETag(tag string) bool {
	if len(tag) < 3 || len(tag) > MaxObjectWriteETagBytes || tag[0] != '"' || tag[len(tag)-1] != '"' {
		return false
	}
	for _, b := range []byte(tag[1 : len(tag)-1]) {
		if b < '!' || b > '~' || b == '"' {
			return false
		}
	}
	return true
}

const (
	// ObjectDownloadPartProofHeader carries a part proof on the authenticated control API.
	ObjectDownloadPartProofHeader   = "X-Gregale-Download-Part-Proof"
	MaxObjectDownloadPartProofBytes = 512
	MaxObjectDownloadPartBatch      = 16
	ObjectDownloadPlanExpiredCode   = "object_download_plan_expired"
)

// ObjectDownloadPlanRequest selects the current key or an immutable public version.
type ObjectDownloadPlanRequest struct {
	Key       string `json:"key"`
	VersionID string `json:"version_id,omitempty"`
	IfMatch   string `json:"if_match,omitempty"`
}

// ObjectDownloadPlan carries verified layout metadata and control API part proofs.
type ObjectDownloadPlan struct {
	ETag             string                          `json:"etag"`
	VersionID        string                          `json:"version_id,omitempty"`
	SizeBytes        int64                           `json:"size_bytes"`
	Manifest         ObjectMultipartDownloadChecksum `json:"manifest"`
	PartProofs       []string                        `json:"part_proofs"`
	ExpiresAt        time.Time                       `json:"expires_at"`
	BatchRecovery    bool                            `json:"batch_recovery,omitempty"`
	PartRangeRetries bool                            `json:"part_range_retries,omitempty"`
}

// ObjectDownloadPartBatchRequest signs a bounded set of parts from one verified revision.
type ObjectDownloadPartBatchRequest struct {
	ObjectDownloadPlanRequest
	ExpiresIn     int64                     `json:"expires_in,omitempty"`
	Parts         []ObjectDownloadPartProof `json:"parts"`
	RecoveryToken string                    `json:"recovery_token,omitempty"`
}

type ObjectDownloadPartProof struct {
	PartNumber int32  `json:"part_number"`
	Proof      string `json:"proof"`
}

// ObjectDownloadPartBatch contains the issued prefix of the requested parts.
type ObjectDownloadPartBatch struct {
	Parts []ObjectDownloadSignedPart `json:"parts"`
}

type ObjectDownloadSignedPart struct {
	PartNumber int32               `json:"part_number"`
	Signed     ObjectSignedRequest `json:"signed"`
}

type ObjectDownloadPartBatchReleaseRequest struct {
	RecoveryToken string `json:"recovery_token"`
}

type ObjectDownloadPartBatchRelease struct {
	Released int64 `json:"released"`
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

// ObjectSyncChecksum describes checksums for an exact current ETag or immutable public version.
type ObjectSyncChecksum struct {
	ETag              string                           `json:"etag"`
	VersionID         string                           `json:"version_id,omitempty"`
	SizeBytes         int64                            `json:"size_bytes"`
	SHA256            string                           `json:"sha256,omitempty"`
	MultipartChecksum *ObjectMultipartDownloadChecksum `json:"multipart_checksum,omitempty"`
}

const (
	MaxObjectSyncHeadBatch   = 50
	ObjectSyncHeadObserved   = "observed"
	ObjectSyncHeadMissing    = "missing"
	ObjectSyncHeadUnverified = "unverified"
)

// ObjectSyncHeadTarget selects the current object or an immutable public version.
type ObjectSyncHeadTarget struct {
	Key       string `json:"key"`
	VersionID string `json:"version_id,omitempty"`
}

type ObjectSyncHeadBatchRequest struct {
	Entries []ObjectSyncHeadTarget `json:"entries"`
}

type ObjectSyncHeadTagScope string

const (
	ObjectSyncHeadVersionedTags ObjectSyncHeadTagScope = "versioned"
	ObjectSyncHeadCurrentTags   ObjectSyncHeadTagScope = "current"
)

type ObjectSyncHeadBatch struct {
	Entries                      []ObjectSyncHeadResult `json:"entries"`
	HTTPMetadataSupported        bool                   `json:"http_metadata_supported,omitempty"`
	UserMetadataSupported        bool                   `json:"user_metadata_supported,omitempty"`
	EncodingAndLanguageSupported bool                   `json:"encoding_and_language_supported,omitempty"`
	TagsSupported                bool                   `json:"tags_supported,omitempty"`
}

// ObjectHTTPMetadata is the selected revision's stored HTTP response metadata.
type ObjectHTTPMetadata struct {
	ContentType        string `json:"content_type,omitempty"`
	CacheControl       string `json:"cache_control,omitempty"`
	ContentDisposition string `json:"content_disposition,omitempty"`
	ContentEncoding    string `json:"content_encoding,omitempty"`
	ContentLanguage    string `json:"content_language,omitempty"`
}

// ObjectSyncHeadResult echoes the selector. Observed results carry a strong
// ETag and an explicit size, including zero for an empty object.
type ObjectSyncHeadResult struct {
	ObjectSyncHeadTarget
	Status       string              `json:"status"`
	ETag         string              `json:"etag,omitempty"`
	SizeBytes    *int64              `json:"size_bytes,omitempty"`
	HTTPMetadata *ObjectHTTPMetadata `json:"http_metadata,omitempty"`
	// An empty map confirms absence. A nil map means no verified observation.
	UserMetadata map[string]string `json:"user_metadata,omitzero"`
	Tags         map[string]string `json:"tags,omitzero"`
}

type ObjectSignedRequest struct {
	URL               string                           `json:"url"`
	Method            string                           `json:"method"`
	Headers           map[string]string                `json:"headers"`
	ExpiresAt         time.Time                        `json:"expires_at"`
	UploadID          string                           `json:"upload_id,omitempty"`
	MultipartChecksum *ObjectMultipartDownloadChecksum `json:"multipart_checksum,omitempty"`
}

// ObjectMultipartUpload is Gregale's durable upload session. The upstream S3
// upload ID is intentionally never exposed.
type ObjectMultipartUpload struct {
	ID                  string            `json:"id"`
	Key                 string            `json:"key"`
	SizeBytes           int64             `json:"size_bytes"`
	PartSizeBytes       int64             `json:"part_size_bytes"`
	PartCount           int32             `json:"part_count"`
	ContentType         string            `json:"content_type"`
	CacheControl        string            `json:"cache_control,omitempty"`
	ContentDisposition  string            `json:"content_disposition,omitempty"`
	ContentEncoding     string            `json:"content_encoding,omitempty"`
	ContentLanguage     string            `json:"content_language,omitempty"`
	Metadata            map[string]string `json:"metadata,omitempty"`
	Tags                map[string]string `json:"tags,omitempty"`
	ResumeFingerprint   string            `json:"resume_fingerprint,omitempty"`
	ChecksumAlgorithm   string            `json:"checksum_algorithm,omitempty"`
	ChecksumSHA256      string            `json:"checksum_sha256,omitempty"`
	IfMatch             string            `json:"if_match,omitempty"`
	IfNoneMatch         string            `json:"if_none_match,omitempty"`
	State               string            `json:"state"`
	CompletionErrorCode string            `json:"completion_error_code,omitempty"`
	ETag                string            `json:"etag,omitempty"`
	VersionID           string            `json:"version_id,omitempty"`
	Encryption          *ObjectEncryption `json:"encryption,omitempty"`
	ExpiresAt           time.Time         `json:"expires_at"`
	CreatedAt           time.Time         `json:"created_at"`
}

type ObjectMultipartUploadList struct {
	Items      []ObjectMultipartUpload `json:"items"`
	NextCursor string                  `json:"next_cursor,omitempty"`
}

type CreateObjectMultipartUploadRequest struct {
	Key                string                 `json:"key"`
	SizeBytes          int64                  `json:"size_bytes"`
	ContentType        string                 `json:"content_type,omitempty"`
	CacheControl       string                 `json:"cache_control,omitempty"`
	ContentDisposition string                 `json:"content_disposition,omitempty"`
	ContentEncoding    string                 `json:"content_encoding,omitempty"`
	ContentLanguage    string                 `json:"content_language,omitempty"`
	Metadata           map[string]string      `json:"metadata,omitempty"`
	Tags               map[string]string      `json:"tags,omitempty"`
	ResumeFingerprint  string                 `json:"resume_fingerprint,omitempty"`
	ChecksumAlgorithm  string                 `json:"checksum_algorithm,omitempty"`
	IfMatch            string                 `json:"if_match,omitempty"`
	IfNoneMatch        string                 `json:"if_none_match,omitempty"`
	Encryption         *ObjectEncryption      `json:"encryption,omitempty"`
	Protection         *ObjectWriteProtection `json:"protection,omitempty"`
}

// ValidObjectMultipartResumeFingerprint accepts a lowercase 256-bit
// hexadecimal file fingerprint. Legacy clients may leave it empty.
func ValidObjectMultipartResumeFingerprint(fingerprint string) bool {
	if fingerprint == "" {
		return true
	}
	if len(fingerprint) != 64 {
		return false
	}
	for _, c := range fingerprint {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

type ObjectMultipartPartSignRequest struct {
	ExpiresIn      int64  `json:"expires_in,omitempty"`
	ChecksumSHA256 string `json:"checksum_sha256,omitempty"`
}

type ObjectMultipartCompletedPart struct {
	PartNumber     int32  `json:"part_number"`
	ETag           string `json:"etag"`
	ChecksumSHA256 string `json:"checksum_sha256,omitempty"`
}

// ObjectMultipartPart is provider-confirmed state for an in-progress upload.
// The provider upload ID remains private; clients use the ETag when completing
// the Gregale session.
type ObjectMultipartPart struct {
	PartNumber     int32     `json:"part_number"`
	ETag           string    `json:"etag"`
	SizeBytes      int64     `json:"size_bytes"`
	LastModified   time.Time `json:"last_modified"`
	ChecksumSHA256 string    `json:"checksum_sha256,omitempty"`
}

type ObjectMultipartPartList struct {
	Items                []ObjectMultipartPart `json:"items"`
	NextPartNumberMarker int32                 `json:"next_part_number_marker,omitempty"`
}

type CompleteObjectMultipartUploadRequest struct {
	Parts []ObjectMultipartCompletedPart `json:"parts"`
}

const (
	ObjectBucketPermissionRead      = "read"
	ObjectBucketPermissionWrite     = "write"
	ObjectBucketPermissionReadWrite = "read_write"
)

// ObjectBucketAccessGrant binds one Gregale API key to one logical bucket.
// No provider credential or physical bucket identifier is exposed.
type ObjectBucketAccessGrant struct {
	KeyID      string    `json:"key_id"`
	KeyLabel   string    `json:"key_label"`
	KeyStatus  string    `json:"key_status"`
	Permission string    `json:"permission"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type ObjectBucketAccessGrantList struct {
	Items []ObjectBucketAccessGrant `json:"items"`
}

// ObjectUploadRoute is the customer-facing declaration for an authenticated
// upload endpoint. The route is served by Gregale's edge and never wakes the
// application deployment.
type ObjectUploadRoute struct {
	ID                  string            `json:"id"`
	Name                string            `json:"name"`
	BucketID            string            `json:"bucket_id"`
	KeyPrefix           string            `json:"key_prefix,omitempty"`
	MaxBytes            int64             `json:"max_bytes"`
	AllowedContentTypes []string          `json:"allowed_content_types,omitempty"`
	Enabled             bool              `json:"enabled"`
	Encryption          *ObjectEncryption `json:"encryption,omitempty"`
	CreatedAt           time.Time         `json:"created_at"`
	UpdatedAt           time.Time         `json:"updated_at"`
}

type ObjectUploadRouteList struct {
	Items []ObjectUploadRoute `json:"items"`
}

type CreateObjectUploadRouteRequest struct {
	Name                string            `json:"name"`
	BucketID            string            `json:"bucket_id"`
	KeyPrefix           string            `json:"key_prefix,omitempty"`
	MaxBytes            int64             `json:"max_bytes"`
	AllowedContentTypes []string          `json:"allowed_content_types,omitempty"`
	Enabled             *bool             `json:"enabled,omitempty"`
	Encryption          *ObjectEncryption `json:"encryption,omitempty"`
}

type SetObjectBucketAccessGrantRequest struct {
	Permission string `json:"permission"`
}

const MaxObjectS3CredentialsPerBucket = 10

// ObjectS3Credential is a Gregale-issued, bucket-scoped S3 credential. The
// secret is returned only by the create endpoint and is never persisted in
// plaintext or included in list responses.
type ObjectS3Credential struct {
	ID          string     `json:"id"`
	BucketID    string     `json:"bucket_id"`
	AccessKeyID string     `json:"access_key_id"`
	Label       string     `json:"label"`
	Permission  string     `json:"permission"`
	Status      string     `json:"status"`
	CreatedAt   time.Time  `json:"created_at"`
	LastUsedAt  *time.Time `json:"last_used_at,omitempty"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
}

type ObjectS3CredentialList struct {
	Items []ObjectS3Credential `json:"items"`
}

type CreateObjectS3CredentialRequest struct {
	Label      string `json:"label"`
	Permission string `json:"permission"`
}

// CreateObjectStorageComputeBindingRequest provisions a bucket-scoped S3
// credential and injects its provider-neutral connection settings into the
// app's sealed environment. Prefix is optional; when omitted the API derives
// a stable prefix from the logical bucket name.
type CreateObjectStorageComputeBindingRequest struct {
	Label      string `json:"label,omitempty"`
	Permission string `json:"permission"`
	Prefix     string `json:"prefix,omitempty"`
	// KeyPrefix limits the binding's key to object keys under it, for
	// example "segments/L0/" (ADR-20261106114500). It is a literal prefix,
	// not a pattern. Empty allows the whole bucket.
	KeyPrefix string `json:"key_prefix,omitempty"`
	// Keyless binds without a stored key: the app trades its workload
	// identity for short-lived credentials (ADR-20261208152756). Preview.
	Keyless bool `json:"keyless,omitempty"`
}

// ValidObjectKeyScope reports whether prefix can scope a binding
// (ADR-20261106114500): a literal key prefix of at most
// MaxObjectKeyScopeBytes that ends with "/", so "tenant1/" never reaches
// "tenant10/". It has no leading "/", no empty, "." or ".." segment, no
// control character and no pattern character (*, ?, [), so "v1/*/L0/" is
// refused instead of matching nothing. apid also requires a valid object key.
func ValidObjectKeyScope(prefix string) bool {
	if len(prefix) < 2 || len(prefix) > MaxObjectKeyScopeBytes || !utf8.ValidString(prefix) ||
		!strings.HasSuffix(prefix, "/") || strings.HasPrefix(prefix, "/") || strings.ContainsAny(prefix, "*?[") {
		return false
	}
	for _, r := range prefix {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	for _, segment := range strings.Split(strings.TrimSuffix(prefix, "/"), "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

// ObjectStorageKeyScopesCapability releases key-scoped bindings to an
// account once its S3 gateway enforces them (ADR-20261106114500).
const ObjectStorageKeyScopesCapability = "object-storage-key-scopes"

// ObjectStorageComputeBindingSecretKeys names the sealed app secrets written
// for a compute binding. Values are never returned by this API.
type ObjectStorageComputeBindingSecretKeys struct {
	Endpoint        string `json:"endpoint"`
	Region          string `json:"region"`
	Bucket          string `json:"bucket"`
	AccessKeyID     string `json:"access_key_id,omitempty"`
	SecretAccessKey string `json:"secret_access_key,omitempty"`
	AddressingStyle string `json:"addressing_style"`
	// CredentialsURI names a keyless binding's credentials URL variable,
	// which replaces the two key variables.
	CredentialsURI string `json:"credentials_uri,omitempty"`
}

// ObjectStorageComputeBinding is the control-plane view of an app-to-bucket
// binding. The binding ID is also the managed credential ID, but callers must
// treat it as opaque.
type ObjectStorageComputeBinding struct {
	ID              string                                `json:"id"`
	BucketID        string                                `json:"bucket_id"`
	Scope           string                                `json:"scope"`
	Prefix          string                                `json:"prefix"`
	KeyPrefix       string                                `json:"key_prefix,omitempty"`
	Credential      ObjectS3Credential                    `json:"credential"`
	SecretKeys      ObjectStorageComputeBindingSecretKeys `json:"secret_keys"`
	RotationPending bool                                  `json:"rotation_pending,omitempty"`
	// Keyless reports a binding without a stored key; AWSSDKDefaults that it
	// also set the AWS SDK's credential, endpoint and region variables.
	Keyless        bool `json:"keyless,omitempty"`
	AWSSDKDefaults bool `json:"aws_sdk_defaults,omitempty"`
}

type ObjectStorageComputeBindingList struct {
	Items []ObjectStorageComputeBinding `json:"items"`
}

// ObjectS3CredentialSecret is the one-time creation response. Endpoint and
// addressing metadata let callers configure an AWS SDK without learning
// which upstream provider stores the bucket.
type ObjectS3CredentialSecret struct {
	ObjectS3Credential
	SecretAccessKey string `json:"secret_access_key"`
	Endpoint        string `json:"endpoint"`
	Region          string `json:"region"`
	AddressingStyle string `json:"addressing_style"`
}

// ObjectWriteConditions are atomic destination-write preconditions.
type ObjectWriteConditions struct {
	IfMatch     string
	IfNoneMatch string
}

func (c ObjectWriteConditions) Empty() bool { return c.IfMatch == "" && c.IfNoneMatch == "" }

func (c ObjectWriteConditions) Valid() bool {
	if len(c.IfMatch) > MaxObjectWriteETagBytes || c.IfMatch != "" && c.IfNoneMatch != "" || c.IfNoneMatch != "" && c.IfNoneMatch != "*" {
		return false
	}
	for _, b := range []byte(c.IfMatch) {
		if b < 32 || b == 127 {
			return false
		}
	}
	return true
}

// ObjectWorkloadCredentialRequest asks for a short-lived credential for one
// bucket the calling app's gregale.yaml `uses:` grants (ADR-20261122191423).
// Bucket may be empty when the app holds exactly one bucket grant.
type ObjectWorkloadCredentialRequest struct {
	Bucket string `json:"bucket,omitempty"`
}

// ObjectWorkloadCredentialResponse is a workload S3 credential in the AWS
// container credential shape, so AWS SDKs read it unchanged through
// AWS_CONTAINER_CREDENTIALS_FULL_URI. Bucket, KeyPrefix, Endpoint and Region
// tell the workload where it may write.
type ObjectWorkloadCredentialResponse struct {
	AccessKeyID     string    `json:"AccessKeyId"`
	SecretAccessKey string    `json:"SecretAccessKey"`
	Token           string    `json:"Token"`
	Expiration      time.Time `json:"Expiration"`
	Bucket          string    `json:"Bucket"`
	KeyPrefix       string    `json:"KeyPrefix,omitempty"`
	Endpoint        string    `json:"Endpoint,omitempty"`
	Region          string    `json:"Region,omitempty"`
}

// WorkloadObjectCredentialsPath is the guest-init loopback route that serves
// workload S3 credentials (ADR-20261122191423 slice 2); a `bucket` query
// parameter selects one of several bucket grants.
const WorkloadObjectCredentialsPath = "/v1/credentials/object-storage"

// WorkloadObjectCredentialsEndpoint is the full loopback URL project apply
// stamps as AWS_CONTAINER_CREDENTIALS_FULL_URI for services with a bucket
// grant. AWS SDKs accept http container-credential URIs on loopback.
const WorkloadObjectCredentialsEndpoint = "http://127.0.0.1:2773" + WorkloadObjectCredentialsPath

// WorkloadCredentialsEnv is the AWS SDK variable project apply sets to
// WorkloadObjectCredentialsEndpoint for a service with a bucket grant.
const WorkloadCredentialsEnv = "AWS_CONTAINER_CREDENTIALS_FULL_URI"

// WorkloadS3EndpointEnv is the AWS SDKs' service-specific endpoint variable,
// which schedd sets beside WorkloadCredentialsEnv (with AWS_REGION) so an
// SDK reaches the platform's S3 API without code. The gateway serves
// path-style addressing only, so clients still set forcePathStyle.
const WorkloadS3EndpointEnv = "AWS_ENDPOINT_URL_S3"

// DefaultObjectStoragePublicEndpoint and DefaultObjectStoragePublicRegion
// are the public S3 API's address when the installation configures none.
const (
	DefaultObjectStoragePublicEndpoint = "https://s3.gregale.dev"
	DefaultObjectStoragePublicRegion   = "us-east-1"
)
