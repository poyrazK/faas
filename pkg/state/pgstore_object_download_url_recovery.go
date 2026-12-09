package state

import (
	"bytes"
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func (s *PgStore) RecoverObjectDownloadURLBatch(ctx context.Context, key ObjectDownloadBatchKey) ([][]byte, error) {
	return recoverObjectDownloadURLBatchSQL(ctx, s.pool, key)
}

func recoverObjectDownloadURLBatchSQL(ctx context.Context, db sqlc.DBTX, key ObjectDownloadBatchKey) ([][]byte, error) {
	row, err := sqlc.New().ObjectDownloadBatchReceiptGet(ctx, db, sqlc.ObjectDownloadBatchReceiptGetParams{
		AccountID: mustPgUUID(key.AccountID), BucketID: mustPgUUID(key.BucketID), RequestID: key.ID[:],
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, mapErr(err)
	}
	if row.Released {
		return nil, ErrObjectDownloadBatchGone
	}
	if !bytes.Equal(row.Fingerprint, key.Fingerprint[:]) {
		return nil, ErrObjectDownloadBatchChanged
	}
	if !row.Live || row.Unclaimed != int64(row.Grants) || len(row.SealedParts) != int(row.Grants) {
		return nil, ErrObjectDownloadBatchGone
	}
	return row.SealedParts, nil
}

func (s *PgStore) PruneObjectDownloadBatchReceipts(ctx context.Context) error {
	const limit = 1000
	q := sqlc.New()
	if err := q.ObjectDownloadBatchReceiptClearExpired(ctx, s.pool, limit); err != nil {
		return mapErr(err)
	}
	if err := q.ObjectDownloadBatchReceiptPrune(ctx, s.pool, limit); err != nil {
		return mapErr(err)
	}
	return mapErr(q.ObjectDownloadBatchReleasePrune(ctx, s.pool, limit))
}
