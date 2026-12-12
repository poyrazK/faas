package state

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
)

const (
	ObjectUploadPrepared   = "prepared"
	ObjectUploadDispatched = "dispatched"
	ObjectUploadSettled    = "settled"
)

// ObjectTrackedUploadStore owns the single provider attempt and its capacity
// reservation. Begin returns created=false for a replay, without spending quota.
// Dispatch must succeed before contacting the provider. Recovery never reuploads
// a body. Settlement requires an exact provider receipt: committed, or a durable
// terminal rejection. Absence and elapsed time never establish failure.
type ObjectTrackedUploadStore interface {
	GetObjectUploadReceipt(context.Context, string, string, string, string, string) (ObjectUploadCompletion, error)
	BeginTrackedObjectUpload(context.Context, ObjectUploadCompletion, api.ObjectStoragePolicy) (ObjectUploadCompletion, bool, error)
	DispatchTrackedObjectUpload(context.Context, string, string, string) (ObjectUploadCompletion, error)
	FinishTrackedObjectUpload(context.Context, ObjectUploadCompletion) (ObjectUploadCompletion, error)
	DueTrackedObjectUploads(context.Context, int32) ([]ObjectUploadCompletion, error)
	ClaimTrackedObjectUploadRecovery(context.Context, string, string, string, string) (ObjectUploadCompletion, error)
	FinishTrackedObjectUploadRecovery(context.Context, ObjectUploadCompletion) (ObjectUploadCompletion, error)
	RetryTrackedObjectUploadRecovery(context.Context, ObjectUploadCompletion, string) error
}

// ObjectPreparedUploadFailureStore settles a rejected URL preflight atomically
// against dispatch. It cannot retire a concurrent dispatched native attempt.
type ObjectPreparedUploadFailureStore interface {
	FailPreparedObjectUpload(context.Context, ObjectUploadCompletion) (ObjectUploadCompletion, error)
}

// ObjectTrackedGatewayUploadStore shares dispatch, settlement and recovery with
// route receipts. Every client PUT is a distinct intent; keys are not idempotency keys.
type ObjectTrackedGatewayUploadStore interface {
	ObjectTrackedUploadStore
	BeginTrackedGatewayUpload(context.Context, ObjectUploadCompletion, api.ObjectStoragePolicy) (ObjectUploadCompletion, error)
}

// ObjectTrackedGatewayCopyStore records the measured source identity with the
// destination receipt. Recovery confirms the destination and never replays a copy.
type ObjectTrackedGatewayCopyStore interface {
	ObjectTrackedGatewayUploadStore
	BeginTrackedGatewayCopy(context.Context, ObjectUploadCompletion, api.ObjectStoragePolicy) (ObjectUploadCompletion, error)
}

func validTrackedObjectUpload(c ObjectUploadCompletion) bool {
	if _, err := uuid.Parse(c.RouteID); err != nil || c.Origin != "" && c.Origin != "route" || c.ChecksumSHA256 != "" || c.SourceKey != "" || c.SourceETag != "" || !emptyCopySourceProvenance(c) {
		return false
	}
	return validTrackedUploadIdentity(c)
}
func validTrackedGatewayUpload(c ObjectUploadCompletion) bool {
	return validGatewayReceiptShape(c) && c.SourceKey == "" && c.SourceETag == "" && emptyCopySourceProvenance(c) && (c.Origin == "" || c.Origin == "gateway") && validTrackedUploadIdentity(c)
}
func validTrackedGatewayCopy(c ObjectUploadCompletion) bool {
	return c.ChecksumSHA256 == "" && validCopySourceProvenance(c) && validGatewayReceiptShape(c) && (c.Origin == "" || c.Origin == "gateway_copy") && c.SourceKey != "" && len(c.SourceKey) <= 1024 && validObjectUploadETag(c.SourceETag) && validTrackedUploadIdentity(c)
}
func validGatewayReceiptShape(c ObjectUploadCompletion) bool {
	return c.RouteID == "" && c.IdempotencyKey == "" && c.RequestFingerprint == ""
}
func validTrackedUploadIdentity(c ObjectUploadCompletion) bool {
	if !validNodeSettlementEnrollment(c.ID, c.QueueNodeSettlement) || c.ChecksumVerified || c.VerifiedChecksumSHA256 != "" || c.ChecksumSHA256 != "" && !objectchecksum.ValidPart("SHA256", c.ChecksumSHA256) {
		return false
	}
	for _, id := range []string{c.ID, c.AccountID, c.AppID, c.BucketID} {
		if _, err := uuid.Parse(id); err != nil {
			return false
		}
	}
	return c.Protection.ValidInput() && c.VerifiedProtection == "" && c.Encryption.ValidFor(c.AccountID) && c.VerifiedEncryption.Empty() && c.Status == "pending" && c.Bytes >= 0 && c.Bytes <= api.MaxObjectSinglePutBytes && c.Key != "" && len(c.Key) <= 1024 && c.SubjectID != "" && len(c.SubjectID) <= 128 && len(c.IdempotencyKey) <= 128 && len(c.RequestFingerprint) <= 64 && (c.IdempotencyKey == "" || c.RequestFingerprint != "")
}

func validTrackedUploadChecksumResult(old, result ObjectUploadCompletion) bool {
	if old.ChecksumSHA256 != result.ChecksumSHA256 {
		return false
	}
	if result.Status == "completed" {
		return result.VerifiedChecksumSHA256 == old.ChecksumSHA256
	}
	return result.VerifiedChecksumSHA256 == ""
}
func validTrackedUploadFinish(c ObjectUploadCompletion) bool {
	if c.Status == "completed" {
		return validObjectUploadETag(c.ETag) && c.ErrorCode == "" && (c.ProviderVersionID == "" || validVersionReferences([]ObjectVersionIdentity{{Key: c.Key, ProviderVersionID: c.ProviderVersionID}}))
	}
	if c.Status != "failed" || c.ETag != "" || c.ProviderVersionID != "" {
		return false
	}
	switch c.ErrorCode {
	case "preparation_expired", "staging_failed", "usage_unavailable", "dispatch_failed", "provider_write_rejected":
		return true
	default:
		return false
	}
}
func validObjectUploadETag(etag string) bool {
	return strings.TrimSpace(etag) != "" && len(etag) <= api.MaxObjectWriteETagBytes && !strings.ContainsAny(etag, "\r\n")
}
func validTrackedUploadRecovery(c ObjectUploadCompletion, now time.Time) bool {
	return c.WritePhase == ObjectUploadDispatched && c.RecoveryToken != "" && c.RecoveryLeaseUntil.After(now)
}

func validTrackedUploadRecoveryOutcome(c ObjectUploadCompletion) bool {
	return c.Status == "completed" || c.Status == "failed" && c.ErrorCode == "provider_write_rejected"
}
func validTrackedUploadRetry(code string) bool {
	switch code {
	case "provider_write_uncertain", "configuration":
		return true
	default:
		return false
	}
}

func validTrackedUploadCursor(c ObjectUploadCompletion) bool {
	return len(c.RecoveryCursor) <= api.ObjectUploadHistoryCursorMaxBytes && utf8.ValidString(c.RecoveryCursor) && !strings.ContainsRune(c.RecoveryCursor, 0)
}

func emptyCopySourceProvenance(c ObjectUploadCompletion) bool {
	return c.SourceBucketID == "" && c.SourceCopyGrantID == ""
}
func validCopySourceProvenance(c ObjectUploadCompletion) bool {
	if emptyCopySourceProvenance(c) {
		return true
	}
	for _, id := range []string{c.SourceBucketID, c.SourceCopyGrantID, c.SubjectID} {
		parsed, err := uuid.Parse(id)
		if err != nil || parsed == uuid.Nil || parsed.String() != id {
			return false
		}
	}
	return c.SourceBucketID != c.BucketID
}
func sameCopySourceProvenance(a, b ObjectUploadCompletion) bool {
	if a.SourceBucketID != "" && (a.ID != b.ID || a.AccountID != b.AccountID || a.AppID != b.AppID || a.BucketID != b.BucketID || a.SubjectID != b.SubjectID || a.Origin != b.Origin || a.Key != b.Key || a.Bytes != b.Bytes) {
		return false
	}
	return a.SourceBucketID == b.SourceBucketID && a.SourceCopyGrantID == b.SourceCopyGrantID && a.SourceKey == b.SourceKey && a.SourceETag == b.SourceETag
}
