package state

import (
	"context"
	"fmt"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	feedbacksql "github.com/onebox-faas/faas/pkg/state/docsfeedback/sqlc"
)

// DocsFeedback is one report about a docs page (ADR-20261223190000). Message
// is untrusted free text.
type DocsFeedback struct {
	ID        string
	AccountID string
	Page      string
	Section   string
	Message   string
	CreatedAt time.Time
}

// DocsFeedbackStore records and reads docs feedback. Both PgStore and
// MemStore implement it; callers type-assert.
type DocsFeedbackStore interface {
	// RecordDocsFeedback stores f unless the account already has limit
	// reports created after since. It returns the stored row's id, or an
	// empty id and the number of reports that reached the limit.
	RecordDocsFeedback(ctx context.Context, f DocsFeedback, since time.Time, limit int) (id string, used int, err error)
	// ListDocsFeedback returns reports created at or after since, newest
	// first; an empty page matches every page.
	ListDocsFeedback(ctx context.Context, since time.Time, page string, limit int) ([]DocsFeedback, error)
	// DeleteDocsFeedbackBefore deletes up to batch reports created before
	// cutoff and returns how many it deleted.
	DeleteDocsFeedbackBefore(ctx context.Context, cutoff time.Time, batch int) (int64, error)
}

var (
	_ DocsFeedbackStore = (*PgStore)(nil)
	_ DocsFeedbackStore = (*MemStore)(nil)
)

func validDocsFeedback(f DocsFeedback, limit int) bool {
	within := func(s string, lo, hi int) bool {
		n := utf8.RuneCountInString(s)
		return n >= lo && n <= hi
	}
	return limit > 0 && !f.CreatedAt.IsZero() && within(f.Page, 1, api.DocsFeedbackPageMaxChars) &&
		within(f.Section, 0, api.DocsFeedbackPageMaxChars) && within(f.Message, 1, api.DocsFeedbackMessageMaxChars)
}

// RecordDocsFeedback implements DocsFeedbackStore.
func (s *PgStore) RecordDocsFeedback(ctx context.Context, f DocsFeedback, since time.Time, limit int) (string, int, error) {
	account := mustPgUUID(f.AccountID)
	if !account.Valid || !validDocsFeedback(f, limit) {
		return "", 0, ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", 0, fmt.Errorf("state: record docs feedback: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := feedbacksql.New()
	if err := q.LockDocsFeedbackAccount(ctx, tx, account); err != nil {
		return "", 0, fmt.Errorf("state: record docs feedback: lock: %w", mapErr(err))
	}
	used, err := q.CountDocsFeedback(ctx, tx, feedbacksql.CountDocsFeedbackParams{
		AccountID: account, Since: pgtype.Timestamptz{Time: since.UTC(), Valid: true}})
	if err != nil {
		return "", 0, fmt.Errorf("state: record docs feedback: count: %w", mapErr(err))
	}
	if int(used) >= limit {
		return "", int(used), nil
	}
	id, err := q.InsertDocsFeedback(ctx, tx, feedbacksql.InsertDocsFeedbackParams{
		AccountID: account, Page: f.Page, Section: f.Section, Message: f.Message,
		CreatedAt: pgtype.Timestamptz{Time: f.CreatedAt.UTC(), Valid: true}})
	if err != nil {
		return "", 0, fmt.Errorf("state: record docs feedback: %w", mapErr(err))
	}
	if err := tx.Commit(ctx); err != nil {
		return "", 0, fmt.Errorf("state: record docs feedback: commit: %w", err)
	}
	return uuid.UUID(id.Bytes).String(), int(used) + 1, nil
}

// ListDocsFeedback implements DocsFeedbackStore.
func (s *PgStore) ListDocsFeedback(ctx context.Context, since time.Time, page string, limit int) ([]DocsFeedback, error) {
	if limit <= 0 {
		return nil, ErrInvalidArgument
	}
	rows, err := feedbacksql.New().ListDocsFeedback(ctx, s.pool, feedbacksql.ListDocsFeedbackParams{
		Since: pgtype.Timestamptz{Time: since.UTC(), Valid: true}, Page: page, RowLimit: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("state: list docs feedback: %w", mapErr(err))
	}
	out := make([]DocsFeedback, 0, len(rows))
	for _, r := range rows {
		out = append(out, DocsFeedback{ID: uuid.UUID(r.ID.Bytes).String(), AccountID: uuid.UUID(r.AccountID.Bytes).String(),
			Page: r.Page, Section: r.Section, Message: r.Message, CreatedAt: r.CreatedAt.Time.UTC()})
	}
	return out, nil
}

// DeleteDocsFeedbackBefore implements DocsFeedbackStore.
func (s *PgStore) DeleteDocsFeedbackBefore(ctx context.Context, cutoff time.Time, batch int) (int64, error) {
	if batch <= 0 {
		return 0, ErrInvalidArgument
	}
	n, err := feedbacksql.New().DeleteDocsFeedbackBefore(ctx, s.pool, feedbacksql.DeleteDocsFeedbackBeforeParams{
		Cutoff: pgtype.Timestamptz{Time: cutoff.UTC(), Valid: true}, Batch: int32(batch)})
	if err != nil {
		return 0, fmt.Errorf("state: delete old docs feedback: %w", mapErr(err))
	}
	return n, nil
}

// RecordDocsFeedback implements DocsFeedbackStore.
func (m *MemStore) RecordDocsFeedback(_ context.Context, f DocsFeedback, since time.Time, limit int) (string, int, error) {
	if !validDocsFeedback(f, limit) {
		return "", 0, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.accounts[f.AccountID]; !ok {
		return "", 0, ErrNotFound
	}
	used := 0
	for _, row := range m.docsFeedback {
		if row.AccountID == f.AccountID && row.CreatedAt.After(since) {
			used++
		}
	}
	if used >= limit {
		return "", used, nil
	}
	f.ID, f.CreatedAt = uuid.NewString(), f.CreatedAt.UTC()
	m.docsFeedback = append(m.docsFeedback, f)
	return f.ID, used + 1, nil
}

// ListDocsFeedback implements DocsFeedbackStore.
func (m *MemStore) ListDocsFeedback(_ context.Context, since time.Time, page string, limit int) ([]DocsFeedback, error) {
	if limit <= 0 {
		return nil, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []DocsFeedback{}
	for _, row := range m.docsFeedback {
		if !row.CreatedAt.Before(since) && (page == "" || row.Page == page) {
			out = append(out, row)
		}
	}
	slices.SortStableFunc(out, func(a, b DocsFeedback) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return out[:min(limit, len(out))], nil
}

// DeleteDocsFeedbackBefore implements DocsFeedbackStore.
func (m *MemStore) DeleteDocsFeedbackBefore(_ context.Context, cutoff time.Time, batch int) (int64, error) {
	if batch <= 0 {
		return 0, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	m.docsFeedback = slices.DeleteFunc(m.docsFeedback, func(row DocsFeedback) bool {
		if n >= int64(batch) || !row.CreatedAt.Before(cutoff) {
			return false
		}
		n++
		return true
	})
	return n, nil
}
