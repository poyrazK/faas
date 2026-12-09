package state

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

var (
	ErrObjectDownloadBatchChanged = errors.New("download batch identifier is bound to different parts")
	ErrObjectDownloadBatchGone    = errors.New("download batch grants are no longer available")
)

// ObjectDownloadBatchID identifies a caller's attempt without storing their
// recovery token.
type ObjectDownloadBatchID struct {
	AccountID, BucketID string
	ID                  [32]byte
}

type ObjectDownloadBatchKey struct {
	ObjectDownloadBatchID
	Fingerprint [32]byte
}

type ObjectDownloadURLReleaseStore interface {
	// Release returns the number of unused grants revoked by this call.
	ReleaseObjectDownloadURLBatch(context.Context, ObjectDownloadBatchID) (int64, error)
}

type ObjectDownloadURLRecoveryStore interface {
	// Recover returns nil when the attempt has never been committed.
	RecoverObjectDownloadURLBatch(context.Context, ObjectDownloadBatchKey) ([][]byte, error)
	// Issue atomically admits a prefix and saves its encrypted reply. If an
	// identical caller already committed, it returns that receipt instead.
	IssueRecoverableObjectDownloadURLBatch(context.Context, ObjectDownloadBatchKey, []ObjectS3Credential, [][]byte, api.ObjectStoragePolicy) ([][]byte, error)
	PruneObjectDownloadBatchReceipts(context.Context) error
}

type objectDownloadBatchRecovery struct {
	key   ObjectDownloadBatchKey
	parts [][]byte
}

type objectDownloadBatchAdmission struct {
	count  int
	sealed [][]byte
}

func (r *objectDownloadBatchRecovery) valid(batch []ObjectS3Credential) bool {
	if r.key.AccountID != batch[0].AccountID || r.key.BucketID != batch[0].BucketID || len(r.parts) != len(batch) {
		return false
	}
	for _, part := range r.parts {
		if len(part) == 0 || len(part) > 8192 {
			return false
		}
	}
	return true
}

func objectDownloadBatchExpiry(batch []ObjectS3Credential) time.Time {
	expiry := batch[0].URL.ExpiresAt
	for _, c := range batch[1:] {
		if c.URL.ExpiresAt.Before(expiry) {
			expiry = c.URL.ExpiresAt
		}
	}
	return expiry
}

var (
	_ ObjectDownloadURLRecoveryStore = (*PgStore)(nil)
	_ ObjectDownloadURLRecoveryStore = (*MemStore)(nil)
	_ ObjectDownloadURLReleaseStore  = (*PgStore)(nil)
	_ ObjectDownloadURLReleaseStore  = (*MemStore)(nil)
)
