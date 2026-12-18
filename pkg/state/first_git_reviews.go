package state

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// Unsubmitted reviews kept per account. Submitted reviews are trimmed only by
// expiry; discovery lists the newest of each kind, capped separately.
const (
	firstGitReviewLimit          = 20
	firstGitSubmittedReviewLimit = 50
)

// FirstGitReviewRecord indexes signed operations for discovery. Submission
// receipts remain authoritative even after a review falls out of the index.
type FirstGitReviewRecord struct {
	AttemptID, OperationID string
	ExpiresAt              time.Time
	// Submitted reviews have (or are about to have) a deployment behind them.
	// They are exempt from the count trim and stay listed until they expire.
	Submitted bool
}

type FirstGitReviewStore interface {
	SaveFirstGitReview(context.Context, string, FirstGitReviewRecord) error
	// SubmitFirstGitReview records (or re-inserts) a review as submitted.
	SubmitFirstGitReview(context.Context, string, FirstGitReviewRecord) error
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

func (s *PgStore) SubmitFirstGitReview(ctx context.Context, account string, review FirstGitReviewRecord) error {
	id := mustPgUUID(account)
	q := sqlc.New()
	// Same account lock as SaveFirstGitReview: a trim never races a submit.
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := q.LockFirstGitReviewAccount(ctx, tx, id); err != nil {
			return err
		}
		return q.SubmitFirstGitReview(ctx, tx, sqlc.SubmitFirstGitReviewParams{
			AccountID: id, AttemptID: review.AttemptID, OperationID: review.OperationID,
			ExpiresAt: pgTimestamptzUTC(review.ExpiresAt),
		})
	})
}

func (s *PgStore) ListFirstGitReviews(ctx context.Context, account string) ([]string, error) {
	return sqlc.New().ListFirstGitReviews(ctx, s.pool, sqlc.ListFirstGitReviewsParams{
		AccountID: mustPgUUID(account), UnsubmittedCount: firstGitReviewLimit, SubmittedCount: firstGitSubmittedReviewLimit,
	})
}

func (m *MemStore) SaveFirstGitReview(_ context.Context, account string, review FirstGitReviewRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.firstGitPreviewReviews == nil {
		m.firstGitPreviewReviews = make(map[string][]FirstGitReviewRecord)
	}
	m.firstGitPreviewReviews[account] = trimMemFirstGitReviews(append(m.firstGitPreviewReviews[account], review))
	return nil
}

func (m *MemStore) SubmitFirstGitReview(_ context.Context, account string, review FirstGitReviewRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.firstGitPreviewReviews == nil {
		m.firstGitPreviewReviews = make(map[string][]FirstGitReviewRecord)
	}
	records := m.firstGitPreviewReviews[account]
	for i := range records {
		if records[i].AttemptID == review.AttemptID {
			records[i].Submitted = true
			return nil
		}
	}
	review.Submitted = true
	m.firstGitPreviewReviews[account] = trimMemFirstGitReviews(append(records, review))
	return nil
}

// Mirrors TrimFirstGitReviews: newest expiry first; only unsubmitted reviews
// count toward the cap.
func trimMemFirstGitReviews(records []FirstGitReviewRecord) []FirstGitReviewRecord {
	slices.SortFunc(records, func(a, b FirstGitReviewRecord) int {
		if c := b.ExpiresAt.Compare(a.ExpiresAt); c != 0 {
			return c
		}
		return strings.Compare(b.AttemptID, a.AttemptID)
	})
	kept, unsubmitted := records[:0], 0
	for _, review := range records {
		if !review.Submitted {
			if unsubmitted == firstGitReviewLimit {
				continue
			}
			unsubmitted++
		}
		kept = append(kept, review)
	}
	return kept
}

func (m *MemStore) ListFirstGitReviews(_ context.Context, account string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	var ids []string
	unsubmitted, submitted := 0, 0
	for _, review := range m.firstGitPreviewReviews[account] {
		if !now.Before(review.ExpiresAt) {
			continue
		}
		if review.Submitted {
			if submitted == firstGitSubmittedReviewLimit {
				continue
			}
			submitted++
		} else {
			if unsubmitted == firstGitReviewLimit {
				continue
			}
			unsubmitted++
		}
		ids = append(ids, review.OperationID)
	}
	return ids, nil
}
