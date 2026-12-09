package state

import (
	"context"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func (s *PgStore) ReleaseObjectDownloadURLBatch(ctx context.Context, id ObjectDownloadBatchID) (int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, mapErr(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	q := sqlc.New()
	bucket, account := mustPgUUID(id.BucketID), mustPgUUID(id.AccountID)
	// Both issuance and redemption take this lock. The winner determines
	// whether an unclaimed grant can be removed or belongs to a live stream.
	if _, err := q.ObjectURLCredentialLockBucket(ctx, tx, sqlc.ObjectURLCredentialLockBucketParams{ID: bucket, AccountID: account}); err != nil {
		return 0, mapErr(err)
	}
	freed, err := q.ObjectDownloadBatchRelease(ctx, tx, sqlc.ObjectDownloadBatchReleaseParams{
		BucketID: bucket, AccountID: account, RequestID: id.ID[:],
	})
	if err != nil {
		return 0, mapErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, mapErr(err)
	}
	return freed, nil
}
