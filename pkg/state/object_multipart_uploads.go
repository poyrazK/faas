package state

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
)

// ObjectMultipartMetadata is the durable, provider-neutral object metadata
// captured when a multipart upload is initiated. ContentType remains a
// top-level upload field for compatibility with the original control-plane
// multipart API.
type ObjectMultipartMetadata struct {
	CacheControl       string            `json:"cache_control,omitempty"`
	ContentDisposition string            `json:"content_disposition,omitempty"`
	ContentEncoding    string            `json:"content_encoding,omitempty"`
	ContentLanguage    string            `json:"content_language,omitempty"`
	UserMetadata       map[string]string `json:"metadata,omitempty"`
	Tags               map[string]string `json:"tags,omitempty"`
	// ResumeFingerprint belongs to the upload session and is never sent
	// to the storage provider as object metadata.
	ResumeFingerprint string `json:"resume_fingerprint,omitempty"`
	// IfMatch and IfNoneMatch bind management uploads to their destination at creation.
	IfMatch     string `json:"if_match,omitempty"`
	IfNoneMatch string `json:"if_none_match,omitempty"`
}

// ErrObjectMultipartResumeMismatch rejects resumption before reusing parts
// when one side of the request is bound to a different file or is unbound.
var ErrObjectMultipartResumeMismatch = fmt.Errorf("multipart resume fingerprint differs: %w", ErrConflict)

const ObjectMultipartLeaseDuration = 2 * time.Minute
const ObjectMultipartRecoveryMaxCooldown = 2 * time.Minute

const (
	ObjectMultipartInitiating            = "initiating"
	ObjectMultipartActive                = "active"
	ObjectMultipartCompleting            = "completing"
	ObjectMultipartCompletingConditional = "completing_conditional"
	ObjectMultipartAborting              = "aborting"
	ObjectMultipartCompleted             = "completed"
	ObjectMultipartAborted               = "aborted"
)

type ObjectMultipartUpload struct {
	ID, AccountID, AppID, BucketID  string
	Key                             string
	SizeBytes, PartSizeBytes        int64
	PartCount                       int32
	PartRevision                    int64
	ContentType                     string
	Metadata                        ObjectMultipartMetadata
	Checksum                        objectchecksum.Snapshot       `json:"-"`
	Protection                      ObjectWriteProtectionSnapshot `json:"-"`
	Encryption                      ObjectEncryptionSnapshot      `json:"-"`
	FixedAdmission                  bool                          `json:"-"`
	QueueNodeSettlement             bool                          `json:"-"`
	EncryptionDefaultRevision       int64                         `json:"-"`
	ProviderUploadID                string
	Parts                           []api.ObjectMultipartCompletedPart
	CompletionConditions            api.ObjectWriteConditions
	CompletionErrorCode             string
	CompletionETag                  string
	CompletionVersionID             string
	CompletionRecoveryCursor        string                          `json:"-"`
	CompletionVersionsObserved      bool                            `json:"-"`
	CompletionDispatched            bool                            `json:"-"`
	PartURLUnsafeUntil              time.Time                       `json:"-"`
	LifecycleAbort                  ObjectLifecycleMultipartBinding `json:"-"`
	lifecycleReleasedPartBytes      *int64
	State                           string
	ExpiresAt, CreatedAt, UpdatedAt time.Time
	LeaseToken                      string
	LeaseUntil, RetryAt             time.Time
	AttemptCount                    int32
	LastErrorCode                   string
	recoveryFirstFailedAt           time.Time
}

type ObjectMultipartUploadStore interface {
	ReserveObjectMultipartUpload(context.Context, ObjectMultipartUpload, int) (ObjectMultipartUpload, error)
	ListObjectMultipartUploads(context.Context, string, string, string, int32, string) ([]ObjectMultipartUpload, string, error)
	GetObjectMultipartUpload(context.Context, string, string, string, string) (ObjectMultipartUpload, error)
	ClaimObjectMultipartUpload(context.Context, string, string, string, string, string, string, []api.ObjectMultipartCompletedPart, bool) (ObjectMultipartUpload, error)
	ActivateObjectMultipartUpload(context.Context, string, string, string) error
	SetObjectMultipartUploadSize(context.Context, string, string, int64) error
	FinishObjectMultipartUpload(context.Context, string, string, string) error
	RetryObjectMultipartUpload(context.Context, string, string, string, time.Duration) error
	DueObjectMultipartUploads(context.Context, int32) ([]ObjectMultipartUpload, error)
}

type ObjectMultipartRecoveryCandidate struct {
	Upload    ObjectMultipartUpload
	BackendID string
}

type ObjectMultipartBackendBacklog struct {
	DueUploads    int64
	OldestDueAt   time.Time
	SlotBusy      bool
	OldestFailure ObjectMultipartRecoveryFailure
}

type ObjectMultipartRecoveryFailure struct {
	FirstFailedAt time.Time
	Operation     string
	ErrorCode     string
}

// ObjectMultipartRecoveryBacklog is a point-in-time observation of due uploads
// and live recovery slots keyed by backend ID.
type ObjectMultipartRecoveryBacklog map[string]ObjectMultipartBackendBacklog

func (b ObjectMultipartRecoveryBacklog) OldestDueAt() time.Time {
	var oldest time.Time
	for _, backend := range b {
		if !backend.OldestDueAt.IsZero() && (oldest.IsZero() || backend.OldestDueAt.Before(oldest)) {
			oldest = backend.OldestDueAt
		}
	}
	return oldest
}

var ErrObjectMultipartBackendBusy = errors.New("object storage backend already has a multipart recovery in progress")

func (c ObjectMultipartRecoveryCandidate) operation() string {
	if c.Upload.State == ObjectMultipartActive {
		return ObjectMultipartAborting
	}
	return c.Upload.State
}

// ObjectMultipartRecoveryStore selects due work without claiming a lease.
// Backends already at their concurrency limit are filtered before selection.
type ObjectMultipartRecoveryStore interface {
	ObjectMultipartUploadStore
	NextObjectMultipartRecovery(ctx context.Context, excludedBackends, skippedUploads []string, pauseInitiation bool) (ObjectMultipartRecoveryCandidate, error)
	ClaimObjectMultipartRecovery(ctx context.Context, candidate ObjectMultipartRecoveryCandidate, token string) (ObjectMultipartUpload, error)
	ReleaseObjectMultipartRecoverySlot(ctx context.Context, backendID, token string) error
	DeferObjectMultipartRecoverySlot(ctx context.Context, backendID, token string, delay time.Duration) error
	OldestDueObjectMultipartRecovery(ctx context.Context, pauseInitiation bool) (time.Time, error)
	ObjectMultipartRecoveryBacklog(ctx context.Context, pauseInitiation bool) (ObjectMultipartRecoveryBacklog, error)
}

func validMultipartRecoveryCooldown(delay time.Duration) bool {
	return delay >= time.Second && delay <= ObjectMultipartRecoveryMaxCooldown && delay%time.Second == 0
}

// ObjectMultipartPartURLStore commits a legacy part URL's drain deadline before
// it can be returned to its caller. An abort/completion race rejects publication.
type ObjectMultipartPartURLStore interface {
	RecordObjectMultipartPartURL(context.Context, ObjectMultipartUpload, time.Time) error
}

// ObjectMultipartCompletionStore atomically commits the actual result and its
// public version mapping before releasing reservations. Recovery cursors and
// observed native history survive owner restart; dispatch is a sticky latch.
type ObjectMultipartCompletionStore interface {
	DispatchObjectMultipartCompletion(context.Context, ObjectMultipartUpload) error
	FinishObjectMultipartCompletion(context.Context, ObjectMultipartUpload, ObjectMultipartCompletionResult) (ObjectMultipartUpload, error)
	RetryObjectMultipartCompletion(context.Context, ObjectMultipartUpload, ObjectMultipartCompletionResult, string, time.Duration) error
	RejectObjectMultipartCompletionResult(context.Context, ObjectMultipartUpload, ObjectMultipartCompletionResult, string) error
}

// ObjectMultipartRepairGuardStore fences the first dispatch of a repair
// until the completion owner has checked the destination under key custody.
type ObjectMultipartRepairGuardStore interface {
	ObjectMultipartRepairGuard(context.Context, ObjectMultipartUpload) (*ObjectMultipartRepairGuard, error)
	DispatchVerifiedObjectMultipartCompletion(context.Context, ObjectMultipartUpload, ObjectMultipartRepairGuard) error
}

type ObjectMultipartRepairGuard struct {
	// Empty means the key must have no current object or delete marker.
	ExpectedNativeVersionID string
}

// OwnedMultipartCompletionReservationStore isolates the first owned-node
// attempt's capacity hold until dispatch becomes definitive or uncertain.
type OwnedMultipartCompletionReservationStore interface {
	PrepareOwnedObjectMultipartCompletion(context.Context, ObjectMultipartUpload, string, int64, []api.ObjectMultipartCompletedPart, api.ObjectStoragePolicy) (ObjectMultipartUpload, error)
	ReleaseUnstartedObjectMultipartCompletion(context.Context, ObjectMultipartUpload) error
}

type ObjectMultipartCompletionResult struct {
	ETag               string
	Checksum           objectchecksum.Digest `json:"-"`
	ProviderVersionID  string                `json:"-"`
	RecoveryCursor     string                `json:"-"`
	VersionsObserved   bool                  `json:"-"`
	VerifiedProtection string                `json:"-"`
	VerifiedEncryption api.ObjectEncryption  `json:"-"`
}

func validObjectMultipartOperation(operation string) bool {
	return operation == ObjectMultipartInitiating || ObjectMultipartIsCompleting(operation) || operation == ObjectMultipartAborting
}

func validObjectMultipartRetry(code string, delay time.Duration) bool {
	return code != "" && len(code) <= 32 && delay >= time.Second && delay <= time.Hour
}

func (u *ObjectMultipartUpload) deferRecovery(now time.Time, code string, delay time.Duration) {
	u.LeaseToken, u.LeaseUntil = "", time.Time{}
	u.LastErrorCode, u.UpdatedAt, u.RetryAt = code, now, now.Add(delay)
	if u.recoveryFirstFailedAt.IsZero() {
		u.recoveryFirstFailedAt = now
	}
}

func (f ObjectMultipartRecoveryFailure) earlierThan(other ObjectMultipartRecoveryFailure) bool {
	if other.FirstFailedAt.IsZero() {
		return true
	}
	if comparison := f.FirstFailedAt.Compare(other.FirstFailedAt); comparison != 0 {
		return comparison < 0
	}
	if f.Operation != other.Operation {
		return f.Operation < other.Operation
	}
	return f.ErrorCode < other.ErrorCode
}

func cloneMultipartParts(parts []api.ObjectMultipartCompletedPart) []api.ObjectMultipartCompletedPart {
	return append([]api.ObjectMultipartCompletedPart(nil), parts...)
}

func cloneObjectMultipartMetadata(metadata ObjectMultipartMetadata) ObjectMultipartMetadata {
	metadata.UserMetadata = maps.Clone(metadata.UserMetadata)
	metadata.Tags = maps.Clone(metadata.Tags)
	return metadata
}

func (m ObjectMultipartMetadata) WriteConditions() api.ObjectWriteConditions {
	return api.ObjectWriteConditions{IfMatch: m.IfMatch, IfNoneMatch: m.IfNoneMatch}
}

func equalObjectMultipartMetadata(a, b ObjectMultipartMetadata) bool {
	return a.CacheControl == b.CacheControl &&
		a.ContentDisposition == b.ContentDisposition &&
		a.ContentEncoding == b.ContentEncoding &&
		a.ContentLanguage == b.ContentLanguage &&
		a.ResumeFingerprint == b.ResumeFingerprint && a.WriteConditions() == b.WriteConditions() &&
		maps.Equal(a.UserMetadata, b.UserMetadata) && maps.Equal(a.Tags, b.Tags)
}

// ObjectMultipartCapacityStore reserves incomplete parts before provider writes.
// Reservations survive failures and are released only after confirmed completion. Abort reclamation requires provider reconciliation.
type ObjectMultipartCapacityStore interface {
	AdmitObjectMultipartPart(context.Context, string, string, string, int32, int64, int64, api.ObjectStoragePolicy) error
	AdmitObjectMultipartCompletion(context.Context, string, string, string, string, int64, api.ObjectStoragePolicy) error
}

// ObjectFixedMultipartAdmissionStore binds declared object capacity to its
// owned session before any native initialization. Replays do not spend quota.
type ObjectFixedMultipartAdmissionStore interface {
	ReserveAdmittedObjectMultipartUpload(context.Context, ObjectMultipartUpload, int, api.ObjectStoragePolicy) (ObjectMultipartUpload, error)
}

func validFixedMultipartLayout(u ObjectMultipartUpload) bool {
	return api.ValidObjectMultipartResumeFingerprint(u.Metadata.ResumeFingerprint) && u.Metadata.WriteConditions().Valid() &&
		u.SizeBytes > 0 && u.SizeBytes <= api.MaxObjectUploadBytes &&
		u.PartSizeBytes > 0 && u.PartSizeBytes <= api.MaxObjectSinglePutBytes &&
		u.PartCount > 0 && u.PartCount <= api.MaxMultipartParts &&
		int64(u.PartCount) == (u.SizeBytes+u.PartSizeBytes-1)/u.PartSizeBytes
}

// ObjectS3MultipartLister excludes terminal history and uses S3 key/upload markers.
type ObjectS3MultipartLister interface {
	ListObjectS3MultipartUploads(context.Context, string, string, string, string, string, string, int32) ([]ObjectMultipartUpload, error)
}

func validMultipartCapacityUpload(u ObjectMultipartUpload, account, bucket string, completion bool, now time.Time) bool {
	if u.AccountID != account || u.BucketID != bucket || u.PartCount != 0 && (!completion || !u.FixedAdmission) {
		return false
	}
	if completion {
		return u.State == ObjectMultipartActive || ObjectMultipartIsCompleting(u.State)
	}
	return u.State == ObjectMultipartActive && u.ExpiresAt.After(now)
}

func withoutMultipartReservation(s ObjectUsageSnapshot, bucket string, reserved int64) ObjectUsageSnapshot {
	for i := range s.Buckets {
		if s.Buckets[i].Bucket.ID == bucket {
			s.Buckets[i].MultipartBytes -= reserved
		}
	}
	return s
}

// ObjectMultipartTransferStore fences provider writes and atomically releases
// tracked reservations only after the caller verifies provider cleanup.
// Failed/uncertain writes retain a deadline; expiry alone never releases quota.
type ObjectMultipartTransferStore interface {
	BeginObjectMultipartPart(context.Context, string, string, string, string, int32, int64, int64, api.ObjectStoragePolicy) error
	SettleObjectMultipartPart(context.Context, string, string, int32, string) error
	PrepareObjectMultipartCompletion(context.Context, ObjectMultipartUpload, string, int64, []api.ObjectMultipartCompletedPart, api.ObjectStoragePolicy) (ObjectMultipartUpload, error)
	ObjectMultipartAbortReady(context.Context, string, string) (bool, error)
	FinishVerifiedObjectMultipartAbort(context.Context, string, string) error
	RejectObjectMultipartCompletion(context.Context, string, string, string) error
}

// ObjectMultipartAbandonedPartSettler resolves part attempts whose client
// gave up mid-transfer. Such an attempt stays dispatched and unsettled, and
// an uncertain attempt blocks the upload's abort, so the abort retried
// forever (11-04 prod test). Once the attempt's transfer window has passed it
// can no longer land; after the caller verified that the native upload is
// aborted with no parts, the attempt provably wrote nothing and settles.
// Only attempts whose grant still holds their transfer token and whose
// unsafe window has ended are settled, and only on an aborting upload under
// the caller's lease. It returns how many attempts it settled.
type ObjectMultipartAbandonedPartSettler interface {
	SettleAbandonedObjectMultipartPartWriters(ctx context.Context, id, token string) (int, error)
}

type multipartPartTransfer struct {
	copySource  ObjectMultipartCopySource
	token       string
	unsafeUntil time.Time
	tracked     bool
}

func multipartTransferWindow() time.Duration {
	return api.ObjectTransferTimeout + time.Duration(api.ObjectMultipartPartURLTTLSeconds)*time.Second + api.ObjectMultipartCleanupGrace
}

func ObjectMultipartIsCompleting(s string) bool {
	return s == ObjectMultipartCompleting || s == ObjectMultipartCompletingConditional
}

func multipartCompletionOperation(c api.ObjectWriteConditions) string {
	if !c.Empty() {
		return ObjectMultipartCompletingConditional
	}
	return ObjectMultipartCompleting
}

func validMultipartCompletionFailure(code string) bool {
	return code == "precondition_failed" || code == "conditional_conflict" || code == "conditional_not_found" ||
		code == "completion_unsupported"
}

func cloneObjectMultipartUpload(u ObjectMultipartUpload) ObjectMultipartUpload {
	u.Checksum = u.Checksum.Clone()
	u.Parts = cloneMultipartParts(u.Parts)
	u.Metadata = cloneObjectMultipartMetadata(u.Metadata)
	u.Protection = u.Protection.Clone()
	u.Encryption = u.Encryption.Clone()
	return u
}

// ObjectMultipartCopySource captures private authority before the single native
// part attempt. Begin is the durable dispatch point, atomic with byte admission.
type ObjectMultipartCopySource struct{ SubjectID, BucketID, GrantID, Key string }
type ObjectCrossBucketMultipartStore interface {
	ObjectMultipartTransferStore
	BeginObjectCrossBucketMultipartPart(context.Context, string, string, string, string, int32, int64, int64, api.ObjectStoragePolicy, ObjectMultipartCopySource) error
}

func validMultipartCopyAuthority(s ObjectMultipartCopySource, destination string) bool {
	return s.Key != "" && validObjectCopySourcePrefix(s.Key) && validCopySourceProvenance(ObjectUploadCompletion{BucketID: destination, SourceBucketID: s.BucketID, SourceCopyGrantID: s.GrantID, SubjectID: s.SubjectID}) && s.BucketID != ""
}
