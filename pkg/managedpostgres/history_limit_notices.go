package managedpostgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// History limit notices (ADR-20261123062111 D2): the first sweep in a month
// to shorten one of a subject's restore windows records it, and the account
// is mailed once. The notice is a CapEvent with Threshold
// CapThresholdHistoryLimited and Used, Allowance and Ceiling in byte-seconds:
// the month's restore history and snapshots, the included history and the
// limit. It has its own table, never managed_postgres_cap_events, whose
// compute ranking a release before it would misread.

// HistoryLimitNoticeStore is an optional UsageStore capability.
// RecordHistoryLimitNotice reports whether the notice is new; a repeat for
// the same subject and month is a no-op. HistoryLimitNotice reads one back,
// or nil.
type HistoryLimitNoticeStore interface {
	RecordHistoryLimitNotice(ctx context.Context, event CapEvent) (bool, error)
	HistoryLimitNotice(ctx context.Context, subjectID string, periodStart time.Time) (*CapEvent, error)
}

func validHistoryLimitNotice(event CapEvent) bool {
	return event.Threshold == CapThresholdHistoryLimited && event.SubjectID != "" && event.DatabaseID == "" &&
		!event.PeriodStart.IsZero() && event.PeriodStart.Equal(monthStart(event.PeriodStart)) && !event.ReachedAt.Before(event.PeriodStart) &&
		event.Used >= 0 && event.Allowance > 0 && event.Ceiling >= event.Allowance
}

// RecordHistoryLimitNotice implements HistoryLimitNoticeStore.
func (s *PostgresStore) RecordHistoryLimitNotice(ctx context.Context, event CapEvent) (bool, error) {
	subject, err := postgresUUID(event.SubjectID)
	if err != nil || !validHistoryLimitNotice(event) {
		return false, ErrInvalid
	}
	_, err = sqlc.New().RecordManagedPostgresHistoryLimitNotice(ctx, s.catalog, sqlc.RecordManagedPostgresHistoryLimitNoticeParams{
		SubjectID: subject, PeriodStart: pgtype.Timestamptz{Time: event.PeriodStart.UTC(), Valid: true},
		ReachedAt: pgtype.Timestamptz{Time: event.ReachedAt.UTC(), Valid: true}, UsedByteSeconds: event.Used,
		IncludedByteSeconds: event.Allowance, LimitByteSeconds: event.Ceiling,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, mapPostgresError(err)
	}
	return true, nil
}

// HistoryLimitNotice implements HistoryLimitNoticeStore.
func (s *PostgresStore) HistoryLimitNotice(ctx context.Context, subjectID string, periodStart time.Time) (*CapEvent, error) {
	subject, err := postgresUUID(subjectID)
	if err != nil || periodStart.IsZero() {
		return nil, ErrInvalid
	}
	month := monthStart(periodStart)
	row, err := sqlc.New().ManagedPostgresHistoryLimitNotice(ctx, s.catalog, sqlc.ManagedPostgresHistoryLimitNoticeParams{
		SubjectID: subject, PeriodStart: pgtype.Timestamptz{Time: month, Valid: true},
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, mapPostgresError(err)
	}
	return &CapEvent{SubjectID: subjectID, PeriodStart: month, Threshold: CapThresholdHistoryLimited, ReachedAt: row.ReachedAt.Time.UTC(),
		Used: row.UsedByteSeconds, Allowance: row.IncludedByteSeconds, Ceiling: row.LimitByteSeconds, Mailed: row.Mailed}, nil
}

func (s *PostgresStore) linkHistoryLimitNoticeMail(ctx context.Context, event CapEvent, subject, mail pgtype.UUID) (bool, error) {
	n, err := sqlc.New().LinkManagedPostgresHistoryLimitNoticeMail(ctx, s.catalog, sqlc.LinkManagedPostgresHistoryLimitNoticeMailParams{
		MailID: mail, SubjectID: subject, PeriodStart: pgtype.Timestamptz{Time: event.PeriodStart.UTC(), Valid: true}})
	if err != nil {
		return false, mapPostgresError(err)
	}
	return n == 1, nil
}

type memoryHistoryLimitKey struct {
	subject string
	period  time.Time
}

// RecordHistoryLimitNotice implements HistoryLimitNoticeStore.
func (s *MemoryStore) RecordHistoryLimitNotice(_ context.Context, event CapEvent) (bool, error) {
	if !validHistoryLimitNotice(event) {
		return false, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := memoryHistoryLimitKey{event.SubjectID, event.PeriodStart.UTC()}
	if _, ok := s.historyLimits[key]; ok {
		return false, nil
	}
	event.Mailed = false
	s.historyLimits[key] = event
	return true, nil
}

// HistoryLimitNotice implements HistoryLimitNoticeStore.
func (s *MemoryStore) HistoryLimitNotice(_ context.Context, subjectID string, periodStart time.Time) (*CapEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	event, ok := s.historyLimits[memoryHistoryLimitKey{subjectID, monthStart(periodStart)}]
	if !ok {
		return nil, nil
	}
	return &event, nil
}

// linkHistoryLimitNoticeMailLocked marks the subject's notice mailed; s.mu
// is held.
func (s *MemoryStore) linkHistoryLimitNoticeMailLocked(event CapEvent) bool {
	key := memoryHistoryLimitKey{event.SubjectID, monthStart(event.PeriodStart)}
	stored, ok := s.historyLimits[key]
	if !ok || stored.Mailed {
		return false
	}
	stored.Mailed = true
	s.historyLimits[key] = stored
	return true
}
