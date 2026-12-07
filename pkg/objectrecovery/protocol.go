// Package objectrecovery defines the private, operator-authenticated contracts
// for observing and acknowledging durable storage-node recovery records.
package objectrecovery

import (
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/objectmultipart"
)

const Query = "gregale-recovery"

const MultipartPartAttemptHeader = "X-Gregale-Part-Attempt"
const RejectedMultipartPartAttemptHeader = "X-Gregale-Rejected-Part-Attempt"
const MultipartPartWritesClosedCode = "MultipartPartWritesClosed"
const MultipartPartWritesClosedMessage = "This multipart upload reached its cancellation limit. Complete it with its existing parts or abort it and start a new upload."
const CopySourceIDHeader = "X-Gregale-Copy-Source-ID"
const CopySourceIDSnapshot = "snapshot"
const CopyDestinationBucketHeader = "X-Gregale-Copy-Destination-Bucket"
const CopySourceBucketGenerationHeader = "X-Gregale-Copy-Source-Bucket-Generation"
const CopyDestinationBucketGenerationHeader = "X-Gregale-Copy-Destination-Bucket-Generation"

// MultipartPartWritesClosed identifies a confirmed rejection of this exact
// attempt in a response from the owned node.
func MultipartPartWritesClosed(status int, headers http.Header, attempt string) bool {
	values := headers.Values(RejectedMultipartPartAttemptHeader)
	return status == http.StatusConflict && attempt != "" && len(values) == 1 && values[0] == attempt
}

const (
	Settle                       = "settle"
	ProveMultipartInitiation     = "initiation"
	CancelMultipartInitiation    = "cancel-initiation"
	MultipartInitiationActive    = "active"
	MultipartInitiationExpired   = "expired"
	MultipartInitiationCancelled = "cancelled"
	ProveMultipartPart           = "part"
	CancelMultipartPart          = "cancel-part"
)

type MultipartInitiation struct {
	ReceiptID string `json:"receipt_id"`
	Bucket    string `json:"bucket"`
	Key       string `json:"key"`
}

type MultipartPart struct {
	ReceiptID  string `json:"receipt_id"`
	Bucket     string `json:"bucket"`
	Key        string `json:"key"`
	UploadID   string `json:"upload_id"`
	PartNumber int32  `json:"part_number"`
	AttemptID  string `json:"attempt_id"`
}

type MultipartPartProof struct {
	Version int `json:"version"`
	MultipartPart
	Generation string                   `json:"generation"`
	Size       int64                    `json:"size"`
	SHA256     string                   `json:"sha256"`
	ETag       string                   `json:"etag"`
	Cancelled  bool                     `json:"cancelled,omitempty"`
	CopySource *MultipartPartCopySource `json:"copy_source,omitempty"`
}

// MultipartPartCopySource identifies the immutable source and the bytes read
// from it. Omitted bucket fields identify a source in the destination bucket.
type MultipartPartCopySource struct {
	ObjectID         string `json:"object_id"`
	Key              string `json:"key"`
	First            int64  `json:"first"`
	Size             int64  `json:"size"`
	Bucket           string `json:"bucket,omitempty"`
	BucketGeneration string `json:"bucket_generation,omitempty"`
}

type MultipartPartCancellation struct {
	MultipartPart
	ExpiresAt time.Time `json:"expires_at"`
}

func ValidPartAttempt(id string) bool {
	u, err := uuid.Parse(id)
	return err == nil && u.String() == id && u.Variant() == uuid.RFC4122 && u.Version() == 4
}

type MultipartInitiationCancellation struct {
	MultipartInitiation
	ExpiresAt time.Time `json:"expires_at"`
}

type MultipartInitiationProof struct {
	Version int `json:"version"`
	MultipartInitiation
	UploadID   string `json:"upload_id"`
	Generation string `json:"generation"`
	Status     string `json:"status"`
}

func (p MultipartInitiationProof) Matches(request MultipartInitiation) bool {
	generation, err := uuid.Parse(p.Generation)
	return err == nil && generation != uuid.Nil && generation.String() == p.Generation &&
		p.Version == 1 && p.MultipartInitiation == request && p.UploadID == objectmultipart.NativeUploadID(request.ReceiptID) &&
		(p.Status == MultipartInitiationActive || p.Status == MultipartInitiationExpired || p.Status == MultipartInitiationCancelled)
}

type Settlement struct {
	ID           string `json:"id"`
	Bucket       string `json:"bucket"`
	Key          string `json:"key"`
	Kind         string `json:"kind"`   // put or multipart
	Status       string `json:"status"` // committed, rejected or aborted
	Size         int64  `json:"size"`
	ETag         string `json:"etag"`
	ManifestHash string `json:"manifest_hash"`
}

type Acknowledgement struct {
	Version   int       `json:"version"`
	ID        string    `json:"id"`
	Status    string    `json:"status"`
	SettledAt time.Time `json:"settled_at"`
}

// NewID preserves canonical UUID wire compatibility while making first use
// expire without keeping a permanent per-request tombstone.
func NewID() string { return uuid.Must(uuid.NewV7()).String() }

func IssuedAt(id string) (time.Time, bool) {
	u, err := uuid.Parse(id)
	if err != nil || u.String() != id || u.Version() != 7 || u.Variant() != uuid.RFC4122 {
		return time.Time{}, false
	}
	seconds, nanos := u.Time().UnixTime()
	return time.Unix(seconds, nanos).UTC(), true
}
