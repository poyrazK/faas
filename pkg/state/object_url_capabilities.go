package state

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
)

// ObjectURLCapability freezes the authority behind a branded SigV4 URL.
// The credential secret remains sealed. Ordinary PUT authority names one
// durable receipt; multipart PUT authority names one fixed session and part.
type ObjectURLCapability struct {
	Request      api.ObjectSignRequest
	APIKeyID     string
	ReceiptID    string
	ExpiresAt    time.Time
	Multipart    *ObjectURLMultipartPart
	DownloadPart *ObjectURLDownloadPart
	JobArtifact  *ObjectURLJobArtifact
	// SingleUseDownload is part of the signed authority. The claim deadline
	// belongs to the consuming gateway and is tracked separately.
	SingleUseDownload  bool
	downloadClaimUntil time.Time
}

func (u *ObjectURLCapability) slotUntil() time.Time {
	if !u.downloadClaimUntil.IsZero() {
		return u.downloadClaimUntil
	}
	return u.ExpiresAt
}

// ObjectURLMultipartPart identifies an owned fixed-size session, never a
// native provider upload ID. Its layout and encryption live on that session.
type ObjectURLMultipartPart struct {
	UploadID       string `json:"upload_id"`
	PartNumber     int32  `json:"part_number"`
	ChecksumSHA256 string `json:"checksum_sha256,omitempty"`
}

// ObjectURLDownloadPart records the part boundaries observed at URL issuance.
type ObjectURLDownloadPart struct {
	Offset          int64 `json:"offset"`
	SizeBytes       int64 `json:"size_bytes"`
	ObjectSizeBytes int64 `json:"object_size_bytes"`
	PartsCount      int32 `json:"parts_count"`
}

func (p ObjectURLDownloadPart) Valid() bool {
	if p.PartsCount < 1 || p.PartsCount > api.MaxMultipartParts || p.SizeBytes < 0 || p.SizeBytes > api.MaxObjectSinglePutBytes {
		return false
	}
	if p.SizeBytes == 0 {
		// An empty part has no satisfiable byte range.
		return p.Offset == 0 && p.ObjectSizeBytes == 0
	}
	return p.Offset >= 0 && p.ObjectSizeBytes <= api.MaxObjectUploadBytes && p.ObjectSizeBytes >= p.SizeBytes &&
		p.Offset <= p.ObjectSizeBytes-p.SizeBytes
}

func (p ObjectURLDownloadPart) ContentRangeHeader() string {
	if p.SizeBytes == 0 {
		return ""
	}
	return fmt.Sprintf("bytes %d-%d/%d", p.Offset, p.Offset+p.SizeBytes-1, p.ObjectSizeBytes)
}

func (p ObjectURLDownloadPart) AllowsResumeRange(r api.ObjectDownloadPartResumeRange) bool {
	return p.Valid() && r.Valid() && r.Start > p.Offset && r.End == p.Offset+p.SizeBytes-1
}

// ObjectURLJobArtifact pins a managed output by its exact bytes. Only apid's
// authorized Job route sets it; it is not an ObjectSignRequest input.
type ObjectURLJobArtifact struct {
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256"`
}

func (a ObjectURLJobArtifact) valid() bool {
	digest, err := hex.DecodeString(a.SHA256)
	return err == nil && len(digest) == 32 && a.SHA256 == strings.ToLower(a.SHA256) && a.SizeBytes >= 0 && a.SizeBytes <= api.JobArtifactVerificationMaxBytes
}

type objectURLRequestEnvelope struct {
	api.ObjectSignRequest
	Multipart         *ObjectURLMultipartPart `json:"multipart,omitempty"`
	DownloadPart      *ObjectURLDownloadPart  `json:"download_part,omitempty"`
	SingleUseDownload bool                    `json:"single_use_download,omitempty"`
	JobArtifact       *ObjectURLJobArtifact   `json:"job_artifact,omitempty"`
}

type ObjectMultipartURLCapabilityStore interface {
	IssueObjectMultipartURLCredential(context.Context, ObjectS3Credential, ObjectMultipartUpload, api.ObjectStoragePolicy) (ObjectS3Credential, error)
	BeginObjectURLMultipartPart(context.Context, string, string, api.ObjectStoragePolicy) error
}

type ReplicaRecoveryURLStore interface {
	IssueReplicaRecoveryURL(context.Context, ObjectS3Credential, string, string, api.ObjectRecoveryReadProof, api.ObjectStoragePolicy) error
}

type ObjectURLCapabilityStore interface {
	IssueObjectURLCredential(context.Context, ObjectS3Credential, ObjectUploadCompletion, api.ObjectStoragePolicy) (ObjectS3Credential, ObjectUploadCompletion, error)
	// StartPostgresBackupURLUpload claims the prepared receipt for one
	// staging request and keeps it live while the gateway reads the body.
	StartPostgresBackupURLUpload(ctx context.Context, account, bucket, id, stagingToken string) (ObjectUploadCompletion, error)
	// DispatchObjectURLUpload meters the winning attempt at the single-dispatch
	// fence. A staged archive must supply its staging token.
	DispatchObjectURLUpload(ctx context.Context, account, bucket, id, stagingToken string) (ObjectUploadCompletion, error)
}

// ObjectURLDownloadClaimStore owns the single-dispatch fence and life of a
// one-use URL's quota slot. Only a successful claimant releases the URL.
type ObjectURLDownloadClaimStore interface {
	ClaimObjectURLDownload(context.Context, string, time.Duration) error
	FinishObjectURLDownload(context.Context, string) error
}

func objectURLCapabilityLimitError(n int64) error {
	return &ObjectStorageLimitError{Kind: "active_url_capabilities", Limit: api.MaxObjectURLCapabilitiesPerBucket, Observed: n + 1, Cause: ErrConflict}
}

func (u *ObjectURLCapability) Clone() *ObjectURLCapability {
	if u == nil {
		return nil
	}
	out := *u
	if u.JobArtifact != nil {
		proof := *u.JobArtifact
		out.JobArtifact = &proof
	}
	if u.Multipart != nil {
		part := *u.Multipart
		out.Multipart = &part
	}
	if u.DownloadPart != nil {
		part := *u.DownloadPart
		out.DownloadPart = &part
	}
	if u.Request.PartNumber != nil {
		number := *u.Request.PartNumber
		out.Request.PartNumber = &number
	}
	out.Request.Metadata = maps.Clone(u.Request.Metadata)
	out.Request.Tags = maps.Clone(u.Request.Tags)
	if u.Request.ResumeRange != nil {
		resume := *u.Request.ResumeRange
		out.Request.ResumeRange = &resume
	}
	if u.Request.PartResumeRange != nil {
		resume := *u.Request.PartResumeRange
		out.Request.PartResumeRange = &resume
	}
	if u.Request.SizeBytes != nil {
		size := *u.Request.SizeBytes
		out.Request.SizeBytes = &size
	}
	if u.Request.Protection != nil {
		p := u.Request.Protection.Clone()
		out.Request.Protection = &p
	}
	if u.Request.Encryption != nil {
		e := cloneEncryptionSelection(*u.Request.Encryption)
		out.Request.Encryption = &e
	}
	return &out
}

func validObjectURLRequest(r api.ObjectSignRequest) bool {
	conditions := api.ObjectWriteConditions{IfMatch: r.IfMatch, IfNoneMatch: r.IfNoneMatch}
	if r.PartNumber != nil || r.PartResumeRange != nil {
		if !r.ValidSignedPartRead() {
			return false
		}
	} else if r.ChecksumMode != "" || r.VerifyMultipart || r.ResumeRange != nil {
		if !r.ValidSignedChecksumRead() {
			return false
		}
	} else if !conditions.Valid() || !conditions.Empty() && r.Method != http.MethodPut && !r.ValidSignedConditionalRead() {
		return false
	}
	if r.ChecksumSHA256 != "" && (r.Method != http.MethodPut || !objectchecksum.ValidPart("SHA256", r.ChecksumSHA256)) {
		return false
	}
	if r.VersionID != "" && (r.Method != http.MethodGet && r.Method != http.MethodHead || r.VersionID == "null" || !ValidObjectVersionID(r.VersionID)) {
		return false
	}
	if r.ExpiresIn < 1 || r.ExpiresIn > int64(api.MaxObjectSignedURLTTL/time.Second) || r.Key == "" || len(r.Key) > 1024 || !utf8.ValidString(r.Key) || strings.ContainsAny(r.Key, "\x00\r\n") {
		return false
	}
	for _, ch := range r.Key {
		if ch < 32 || ch == 127 {
			return false
		}
	}
	if r.Method != http.MethodPut {
		return (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.SizeBytes == nil && r.Protection == nil && r.Encryption == nil && r.ContentType == "" && r.CacheControl == "" && r.ContentDisposition == "" && r.ContentEncoding == "" && r.ContentLanguage == "" && len(r.Metadata) == 0 && len(r.Tags) == 0
	}
	if r.Protection != nil && (!r.Protection.Valid() || r.Protection.Empty()) || r.SizeBytes == nil || *r.SizeBytes < 0 || *r.SizeBytes > api.MaxObjectSinglePutBytes || r.Encryption != nil && (!r.Encryption.Valid() || r.Encryption.Empty()) {
		return false
	}
	for _, v := range []string{r.ContentType, r.CacheControl, r.ContentDisposition, r.ContentEncoding, r.ContentLanguage} {
		if !utf8.ValidString(v) || strings.ContainsAny(v, "\x00\r\n") {
			return false
		}
	}
	for _, entries := range []map[string]string{r.Metadata, r.Tags} {
		for k, v := range entries {
			if k == "" || !utf8.ValidString(k) || !utf8.ValidString(v) || strings.ContainsAny(k+v, "\x00\r\n") {
				return false
			}
		}
	}
	return true
}

func objectURLRequestJSON(u *ObjectURLCapability) ([]byte, error) {
	if u == nil || !validObjectURLRequest(u.Request) {
		return nil, ErrInvalidArgument
	}
	if u.Multipart != nil && !validObjectURLMultipartRequest(u) {
		return nil, ErrInvalidArgument
	}
	if (u.Request.PartNumber != nil) != (u.DownloadPart != nil) ||
		u.DownloadPart != nil && (u.Multipart != nil || !u.DownloadPart.Valid()) ||
		u.SingleUseDownload && (u.DownloadPart == nil || u.DownloadPart.SizeBytes == 0 || u.ReceiptID != "") ||
		u.Request.PartResumeRange != nil && (!u.SingleUseDownload || *u.Request.PartNumber > u.DownloadPart.PartsCount ||
			!u.DownloadPart.AllowsResumeRange(*u.Request.PartResumeRange)) {
		return nil, ErrInvalidArgument
	}
	if u.JobArtifact != nil && (!u.JobArtifact.valid() || u.Request.Method != http.MethodGet ||
		u.Multipart != nil || u.DownloadPart != nil || u.Request.ChecksumMode != "" || u.Request.IfMatch != "") {
		return nil, ErrInvalidArgument
	}
	b, err := json.Marshal(objectURLRequestEnvelope{
		ObjectSignRequest: u.Request, Multipart: u.Multipart, DownloadPart: u.DownloadPart,
		SingleUseDownload: u.SingleUseDownload, JobArtifact: u.JobArtifact,
	})
	// PostgreSQL's jsonb text includes field separators. Reserve their
	// worst-case whitespace too, so a memory-admitted descriptor also fits
	// the bounded SQL decoder after its canonical serialization.
	if err != nil || len(b)+2*bytes.Count(b, []byte("\":")) > api.MaxObjectURLRequestBytes {
		return nil, ErrInvalidArgument
	}
	return b, nil
}

func objectURLCapabilityFromJSON(b []byte, key, receipt string, expiry time.Time) (*ObjectURLCapability, error) {
	if len(b) == 0 {
		if key != "" || receipt != "" || !expiry.IsZero() {
			return nil, ErrConflict
		}
		return nil, nil
	}
	if len(b) > api.MaxObjectURLRequestBytes || !utf8.Valid(b) {
		return nil, ErrConflict
	}
	u := &ObjectURLCapability{APIKeyID: key, ReceiptID: receipt, ExpiresAt: expiry}
	envelope := objectURLRequestEnvelope{}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&envelope); err != nil || !validObjectURLRequest(envelope.ObjectSignRequest) || expiry.IsZero() {
		return nil, ErrConflict
	}
	u.Request, u.Multipart, u.DownloadPart = envelope.ObjectSignRequest, envelope.Multipart, envelope.DownloadPart
	u.SingleUseDownload = envelope.SingleUseDownload
	u.JobArtifact = envelope.JobArtifact
	if err := d.Decode(new(any)); err != io.EOF {
		return nil, ErrConflict
	}
	if (u.Request.Method == http.MethodPut && u.Multipart == nil) != (receipt != "") {
		return nil, ErrConflict
	}
	if _, err := objectURLRequestJSON(u); err != nil {
		return nil, ErrConflict
	}
	return u, nil
}

func validObjectURLCredential(c ObjectS3Credential, receipt ObjectUploadCompletion, now time.Time) bool {
	if !validObjectURLCredentialIdentity(c, now) || c.URL.Multipart != nil {
		return false
	}
	u := c.URL
	if u.Request.Method == http.MethodPut {
		return c.Permission == ObjectBucketPermissionWrite && validTrackedGatewayUpload(receipt) && validObjectURLReceipt(c, receipt)
	}
	return c.Permission == ObjectBucketPermissionRead && u.ReceiptID == "" && receipt.ID == ""
}

// ObjectPostgresBackupURLLabel is set only when the managed backup worker
// issues a capability. User-created S3 credentials have no URL capability.
const ObjectPostgresBackupURLLabel = "managed-postgres-backup"

func (c ObjectS3Credential) PostgresBackupURL() bool {
	u := c.URL
	return c.Label == ObjectPostgresBackupURLLabel && u != nil && u.APIKeyID == "" && u.Multipart == nil && u.JobArtifact == nil &&
		strings.HasPrefix(u.Request.Key, "postgres-backups/") && strings.HasSuffix(u.Request.Key, ".dump") &&
		(u.Request.Method == http.MethodPut || u.Request.Method == http.MethodGet)
}

func validObjectURLCredentialIdentity(c ObjectS3Credential, now time.Time) bool {
	u := c.URL
	plain := c
	plain.URL = nil
	if u == nil || !validObjectS3Credential(plain) || c.ManagedAppID != "" || c.RotationParentID != "" || !u.ExpiresAt.After(now) {
		return false
	}
	maxValidity := time.Duration(u.Request.ExpiresIn) * time.Second
	if c.PostgresBackupURL() && u.Request.Method == http.MethodPut {
		maxValidity += api.ObjectPostgresBackupTransferTimeout
	}
	if u.ExpiresAt.After(now.Add(maxValidity)) {
		return false
	}
	for _, id := range []string{c.ID, c.AccountID, c.BucketID} {
		if _, err := uuid.Parse(id); err != nil {
			return false
		}
	}
	if u.APIKeyID != "" {
		if _, err := uuid.Parse(u.APIKeyID); err != nil {
			return false
		}
	}
	if _, err := objectURLRequestJSON(u); err != nil {
		return false
	}
	return true
}

func validObjectURLMultipartRequest(u *ObjectURLCapability) bool {
	if u.Multipart == nil || u.ReceiptID != "" || u.Multipart.PartNumber < 1 || u.Multipart.PartNumber > api.MaxMultipartParts {
		return false
	}
	if v := u.Multipart.ChecksumSHA256; v != "" && !objectchecksum.ValidPart("SHA256", v) {
		return false
	}
	id, err := uuid.Parse(u.Multipart.UploadID)
	r := u.Request
	return err == nil && id != uuid.Nil && r.Method == http.MethodPut && r.IfMatch == "" && r.IfNoneMatch == "" && r.ChecksumSHA256 == "" && r.SizeBytes != nil && *r.SizeBytes > 0 && r.ContentType == "application/octet-stream" && r.Protection == nil && r.Encryption == nil && len(r.Metadata) == 0 && len(r.Tags) == 0 && r.CacheControl == "" && r.ContentDisposition == "" && r.ContentEncoding == "" && r.ContentLanguage == ""
}

func validObjectURLMultipartUpload(c ObjectS3Credential, u ObjectMultipartUpload, now time.Time) bool {
	if !validObjectURLCredentialIdentity(c, now) || c.Permission != ObjectBucketPermissionWrite || !validObjectURLMultipartRequest(c.URL) || c.AccountID != u.AccountID || c.BucketID != u.BucketID || c.URL.Multipart.UploadID != u.ID || c.URL.Request.Key != u.Key || u.PartCount < 1 || u.PartSizeBytes < 1 || u.SizeBytes < 1 || u.State != ObjectMultipartActive || !u.ExpiresAt.After(now) || c.URL.ExpiresAt.After(u.ExpiresAt) || u.ProviderUploadID == "" {
		return false
	}
	part := c.URL.Multipart.PartNumber
	if u.Checksum.Empty() != (c.URL.Multipart.ChecksumSHA256 == "") || !u.Checksum.Empty() && u.Checksum.Algorithm != "SHA256" {
		return false
	}
	return part <= u.PartCount && *c.URL.Request.SizeBytes == min(u.PartSizeBytes, u.SizeBytes-int64(part-1)*u.PartSizeBytes)
}

func validObjectURLReceipt(c ObjectS3Credential, receipt ObjectUploadCompletion) bool {
	u := c.URL
	if u == nil || u.Request.Method != http.MethodPut || u.Request.SizeBytes == nil || u.ReceiptID != receipt.ID || c.ID != receipt.SubjectID || c.AccountID != receipt.AccountID || c.BucketID != receipt.BucketID || u.Request.Key != receipt.Key || *u.Request.SizeBytes != receipt.Bytes || u.Request.ContentType != receipt.ContentType || u.Request.ChecksumSHA256 != receipt.ChecksumSHA256 || receipt.Origin != "" && receipt.Origin != "gateway" || !validGatewayReceiptShape(receipt) {
		return false
	}
	e := api.ObjectEncryption{}
	if u.Request.Encryption != nil {
		e = cloneEncryptionSelection(*u.Request.Encryption)
	}
	requested := api.ObjectWriteProtection{}
	if u.Request.Protection != nil {
		requested = u.Request.Protection.ForWrite()
	}
	a, _ := json.Marshal(requested)
	b, _ := json.Marshal(receipt.Protection.Requested.ForWrite())
	return bytes.Equal(a, b) && equalEncryptionSelection(receipt.Encryption.Selection, e)
}
