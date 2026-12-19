// Package s3replication implements the operator pilot for versioned Gregale
// object replication. The database outbox owns work and attempt identities.
package s3replication

import (
	"context"
	"errors"
	"io"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const MaxPilotObjectBytes = 1 << 30
const singlePutLimit = 64 << 20
const leaseDuration = 2 * time.Minute
const transferDeadline = 75 * time.Second
const transferPreflightTimeout = 10 * time.Second
const multipartLeaseDuration = 12 * time.Minute
const multipartDeadline = 10 * time.Minute

func pacedTransferBudget(size int64, passes int) time.Duration {
	if size <= 0 || size > MaxPilotObjectBytes {
		return 0
	}
	rate := api.MinObjectGatewayTransferBytesPerSecond
	seconds := (size + rate - 1) / rate
	return time.Duration(passes)*time.Duration(seconds)*time.Second + time.Minute
}

func replicaReadTimeout(size int64) time.Duration {
	return max(multipartDeadline, pacedTransferBudget(size, 1))
}

var (
	ErrPolicyUnavailable = errors.New("replication policy or placement is unavailable")
	ErrLeaseLost         = errors.New("replication worker lease was lost")
	ErrReceiptMissing    = errors.New("saved replication write receipt is missing")
)

type Policy struct {
	ID, APIBase, App, SourceBucket, TargetBucket, Prefix string
}

func immutableID(value string) bool {
	id, err := uuid.Parse(value)
	return err == nil && id != uuid.Nil && id.String() == value
}

func validKey(key string) bool {
	return key != "" && len(key) <= 1024 && utf8.ValidString(key) && strings.IndexFunc(key, unicode.IsControl) < 0
}

func validBase(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" &&
		!u.ForceQuery && !strings.HasSuffix(raw, "/") && (u.Scheme == "https" ||
		u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "::1" || u.Hostname() == "localhost"))
}

func (p Policy) Validate() error {
	if !immutableID(p.ID) || !validBase(p.APIBase) || !api.ValidAppSlug(p.App) ||
		!immutableID(p.SourceBucket) || !immutableID(p.TargetBucket) || p.SourceBucket == p.TargetBucket ||
		!validKey(p.Prefix) {
		return errors.New("invalid replication policy, require one app, two bucket UUIDs, and a nonempty prefix")
	}
	return nil
}

type Proof struct {
	api.ObjectHTTPMetadata
	UserMetadata map[string]string `json:"user_metadata"`
	Tags         map[string]string `json:"tags"`
	SHA256       string            `json:"sha256"`
}

type Head struct {
	SourceVersion, TargetVersion, TargetETag string
	DeleteMarker                             bool
}

type Work struct {
	Policy
	Sequence                           int64
	Key, SourceVersion, ETag, UploadID string
	DeleteReceiptID                    string
	DeleteMarker                       bool
	Size                               int64
	Attempt                            int
	ConfirmedFailures                  int32
	RetryCode                          string
	RetryStreak                        int32
	Token                              string
	Prior                              Head
	Proof                              Proof
	Multipart                          *MultipartCheckpoint
	Repair                             *RepairIdentity
}

func (w Work) plannedMultipart() bool {
	return w.Multipart != nil || w.Size > singlePutLimit
}

type RepairIdentity struct {
	ID                   string
	MissingTargetVersion string
	Corruption           *CorruptionRepairIdentity
}

type CorruptionRepairIdentity struct {
	TargetETag string
	SHA256     string
}

type VerifiedPart struct {
	ETag   string `json:"etag"`
	SHA256 string `json:"sha256"`
}

type MultipartCheckpoint struct {
	Preparing  *Proof                 `json:"preparing,omitempty"`
	PartSize   int64                  `json:"part_size_bytes,omitempty"`
	Parts      map[int32]VerifiedPart `json:"parts,omitempty"`
	Completing bool                   `json:"completing,omitempty"`
}

type Receipt struct {
	Status, Phase, Version, ETag string
	Size                         int64
}

type Outcome struct {
	State, Code, TargetVersion, TargetETag string
	RetryAfter                             time.Duration
	RetryStreak                            int32
	ClearAttempt                           bool
	ConfirmedFailure                       bool
	RequireUnadmittedDelete                bool
}

type Repository interface {
	Claim(context.Context, string) (*Work, error)
	RenewTransferLease(context.Context, Work, time.Duration) error
	SaveAttempt(context.Context, Work, string, Proof) error
	SaveDeleteAttempt(context.Context, Work, string) error
	SaveMultipartProgress(context.Context, Work) error
	FindMultipartAttempt(context.Context, Work, Proof) (string, error)
	Receipt(context.Context, Work) (Receipt, error)
	Finish(context.Context, Work, Outcome) error
}

type Version struct {
	ID, ETag string
	Deleted  bool
}

type PreparedWrite struct {
	ID   string
	Send func(context.Context) error
}

type StagedPayload struct {
	Proof   Proof
	Data    io.ReaderAt
	Close   func()
	Prepare func(context.Context, string) (PreparedWrite, error)
}

type Placement interface {
	CheckVersioning(context.Context, Policy) error
	SinglePutLimit(context.Context, Policy) (int64, error)
	Current(context.Context, string, string, string) (Version, error)
	HasVersion(context.Context, string, string, string, string, bool) (bool, error)
	DeleteMarker(context.Context, Work) (api.ObjectDeletion, error)
	FindDeleteMarkerReceipt(context.Context, Work) (api.ObjectDeletion, bool, error)
	Stage(context.Context, Work) (StagedPayload, error)
	Verify(context.Context, Work, Receipt) error
	BeginMultipart(context.Context, Work, Proof) (api.ObjectMultipartUpload, error)
	GetMultipart(context.Context, Work) (api.ObjectMultipartUpload, error)
	ListParts(context.Context, Work, int32) (api.ObjectMultipartPartList, error)
	SendPart(context.Context, Work, int32, io.Reader, int64, string) (VerifiedPart, error)
	CompleteMultipart(context.Context, Work, []api.ObjectMultipartCompletedPart) (api.ObjectMultipartUpload, error)
	AbortMultipart(context.Context, Work) error
}
