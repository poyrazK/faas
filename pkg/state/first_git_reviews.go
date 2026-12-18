package state

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const firstGitReviewLimit = 20

// FirstGitReviewRecord indexes signed operations for discovery. Submission
// receipts remain authoritative even after a review falls out of the index.
type FirstGitReviewRecord struct {
	AttemptID, OperationID string
	ExpiresAt              time.Time
}

type FirstGitReviewStore interface {
	SaveFirstGitReview(context.Context, string, FirstGitReviewRecord) error
	ListFirstGitReviews(context.Context, string) ([]string, error)
}

func (s *PgStore) SaveFirstGitReview(ctx context.Context, account string, review FirstGitReviewRecord) error {
	id := mustPgUUID(account)
	q := sqlc.New()
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := q.LockFirstGitReviewAccount(ctx, tx, id); err != nil {
			return err
		}
		if err := q.SaveFirstGitReview(ctx, tx, sqlc.SaveFirstGitReviewParams{
			AccountID: id, AttemptID: review.AttemptID, OperationID: review.OperationID,
			ExpiresAt: pgTimestamptzUTC(review.ExpiresAt),
		}); err != nil {
			return err
		}
		return q.TrimFirstGitReviews(ctx, tx, sqlc.TrimFirstGitReviewsParams{AccountID: id, KeepCount: firstGitReviewLimit})
	})
}

func (s *PgStore) ListFirstGitReviews(ctx context.Context, account string) ([]string, error) {
	return sqlc.New().ListFirstGitReviews(ctx, s.pool, sqlc.ListFirstGitReviewsParams{AccountID: mustPgUUID(account), MaxCount: firstGitReviewLimit})
}

func (m *MemStore) SaveFirstGitReview(_ context.Context, account string, review FirstGitReviewRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.firstGitPreviewReviews == nil {
		m.firstGitPreviewReviews = make(map[string][]FirstGitReviewRecord)
	}
	records := append(m.firstGitPreviewReviews[account], review)
	slices.SortFunc(records, func(a, b FirstGitReviewRecord) int {
		if c := b.ExpiresAt.Compare(a.ExpiresAt); c != 0 {
			return c
		}
		return strings.Compare(b.AttemptID, a.AttemptID)
	})
	m.firstGitPreviewReviews[account] = records[:min(len(records), firstGitReviewLimit)]
	return nil
}

func (m *MemStore) ListFirstGitReviews(_ context.Context, account string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	var ids []string
	for _, review := range m.firstGitPreviewReviews[account] {
		if now.Before(review.ExpiresAt) {
			ids = append(ids, review.OperationID)
		}
	}
	return ids, nil
}
