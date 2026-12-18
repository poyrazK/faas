package state

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var (
	_ ObjectURLDownloadClaimStore = (*MemStore)(nil)
	_ ObjectURLDownloadClaimStore = (*PgStore)(nil)
)

func (m *MemStore) ClaimObjectURLDownload(ctx context.Context, id string, lease time.Duration) error {
	if lease <= 0 || lease > api.MaxObjectTransferTimeout {
		return ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	c, ok := m.objectS3Credentials[id]
	if !ok || c.URL == nil || !c.URL.SingleUseDownload ||
		!m.objectURLCredentialLiveLocked(c) || !m.objectCredentialLiveLocked(c, m.objectBuckets[c.BucketID]) {
		return ErrConflict
	}
	if deadline, ok := ctx.Deadline(); ok {
		lease = min(lease, time.Until(deadline))
		if lease <= 0 {
			return context.DeadlineExceeded
		}
	}
	c.URL.downloadClaimUntil = m.clock().Add(lease)
	m.objectS3Credentials[id] = c
	return nil
}

func (m *MemStore) FinishObjectURLDownload(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}
	if c, ok := m.objectS3Credentials[id]; ok && c.URL != nil && c.URL.SingleUseDownload && !c.URL.downloadClaimUntil.IsZero() {
		delete(m.objectS3Credentials, id)
	}
	return nil
}

func (s *PgStore) ClaimObjectURLDownload(ctx context.Context, id string, lease time.Duration) error {
	if lease <= 0 || lease > api.MaxObjectTransferTimeout {
		return ErrInvalidArgument
	}
	key, err := parsePgUUID(id)
	if err != nil {
		return ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return mapErr(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	q := sqlc.New()
	// Serialize the expiry-to-claim transition with bucket slot admission.
	if _, err := q.LockObjectURLDownloadBucket(ctx, tx, key); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrConflict
		}
		return mapErr(err)
	}
	if deadline, ok := ctx.Deadline(); ok {
		lease = min(lease, time.Until(deadline))
		if lease <= 0 {
			return context.DeadlineExceeded
		}
	}
	// Round up so the claim covers the whole request deadline.
	ms := int64((lease + time.Millisecond - 1) / time.Millisecond)
	n, err := q.ClaimObjectURLDownload(ctx, tx, sqlc.ClaimObjectURLDownloadParams{ID: key, LeaseMs: ms})
	if err != nil {
		return mapErr(err)
	}
	if n == 0 {
		return ErrConflict
	}
	return mapErr(tx.Commit(ctx))
}

func (s *PgStore) FinishObjectURLDownload(ctx context.Context, id string) error {
	key, err := parsePgUUID(id)
	if err != nil {
		return ErrInvalidArgument
	}
	return mapErr(sqlc.New().FinishObjectURLDownload(ctx, s.pool, key))
}
