package managedpostgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// NoticeMailLinker is an optional store capability for mailing the compute
// cap, egress hold, restore slot and plan excess notices directly through
// the platform mailer (ADR-20261025094915 amendment 2026-12-15). apid sends
// first and links after: each Link stores the send's id where the outbox
// stores its intent id, so the notice reads as mailed, and reports false
// when the notice was already linked. Sending before linking means a notice
// is never marked mailed without an email; a crash between the two re-sends
// under the same provider idempotency key.
type NoticeMailLinker interface {
	// LinkCapEventMail links a compute threshold, or a per-database egress
	// hold when event.DatabaseID is set.
	LinkCapEventMail(ctx context.Context, event CapEvent, mailID string) (bool, error)
	LinkRestoreSlotNoticeMail(ctx context.Context, databaseID, kind, mailID string) (bool, error)
	// LinkPlanExcessNoticeMail links the first plan excess email and records
	// the deletion date it named (zero: none). The database is deleted only
	// on a date its owner was mailed (ADR-20261110184700).
	LinkPlanExcessNoticeMail(ctx context.Context, databaseID string, deleteAt time.Time, mailID string) (bool, error)
	// LinkPlanExcessReminderMail links the one reminder, which names the
	// date the first email named.
	LinkPlanExcessReminderMail(ctx context.Context, databaseID string, deleteAt time.Time, mailID string) (bool, error)
}

var (
	_ NoticeMailLinker = (*PostgresStore)(nil)
	_ NoticeMailLinker = (*MemoryStore)(nil)
)

// LinkCapEventMail implements NoticeMailLinker.
func (s *PostgresStore) LinkCapEventMail(ctx context.Context, event CapEvent, mailID string) (bool, error) {
	subject, err := postgresUUID(event.SubjectID)
	if err != nil || event.PeriodStart.IsZero() {
		return false, ErrInvalid
	}
	id, err := postgresUUID(mailID)
	if err != nil {
		return false, ErrInvalid
	}
	if event.Threshold == CapThresholdHistoryLimited {
		return s.linkHistoryLimitNoticeMail(ctx, event, subject, id)
	}
	period := pgtype.Timestamptz{Time: event.PeriodStart.UTC(), Valid: true}
	var n int64
	if event.DatabaseID != "" {
		database, err := postgresUUID(event.DatabaseID)
		if err != nil {
			return false, ErrInvalid
		}
		n, err = sqlc.New().LinkManagedPostgresEgressHoldNoticeMail(ctx, s.catalog, sqlc.LinkManagedPostgresEgressHoldNoticeMailParams{
			MailID: id, DatabaseID: database, PeriodStart: period, SubjectID: subject})
		if err != nil {
			return false, mapPostgresError(err)
		}
		return n == 1, nil
	}
	n, err = sqlc.New().LinkManagedPostgresCapEventMail(ctx, s.catalog, sqlc.LinkManagedPostgresCapEventMailParams{
		MailID: id, SubjectID: subject, PeriodStart: period, Threshold: event.Threshold})
	if err != nil {
		return false, mapPostgresError(err)
	}
	return n == 1, nil
}

// LinkRestoreSlotNoticeMail implements NoticeMailLinker.
func (s *PostgresStore) LinkRestoreSlotNoticeMail(ctx context.Context, databaseID, kind, mailID string) (bool, error) {
	database, err := postgresUUID(databaseID)
	if err != nil || kind == "" {
		return false, ErrInvalid
	}
	id, err := postgresUUID(mailID)
	if err != nil {
		return false, ErrInvalid
	}
	n, err := sqlc.New().LinkManagedPostgresRestoreSlotNoticeMail(ctx, s.catalog, sqlc.LinkManagedPostgresRestoreSlotNoticeMailParams{
		MailID: id, DatabaseID: database, Kind: kind})
	if err != nil {
		return false, mapPostgresError(err)
	}
	return n == 1, nil
}

// LinkPlanExcessNoticeMail implements NoticeMailLinker.
func (s *PostgresStore) LinkPlanExcessNoticeMail(ctx context.Context, databaseID string, deleteAt time.Time, mailID string) (bool, error) {
	database, err := postgresUUID(databaseID)
	if err != nil {
		return false, ErrInvalid
	}
	id, err := postgresUUID(mailID)
	if err != nil {
		return false, ErrInvalid
	}
	var at pgtype.Timestamptz
	if !deleteAt.IsZero() {
		at = pgtype.Timestamptz{Time: deleteAt.UTC(), Valid: true}
	}
	n, err := sqlc.New().LinkManagedPostgresPlanExcessNoticeMail(ctx, s.catalog, sqlc.LinkManagedPostgresPlanExcessNoticeMailParams{
		MailID: id, DeleteAt: at, DatabaseID: database})
	if err != nil {
		return false, mapPostgresError(err)
	}
	return n == 1, nil
}

// LinkPlanExcessReminderMail implements NoticeMailLinker.
func (s *PostgresStore) LinkPlanExcessReminderMail(ctx context.Context, databaseID string, deleteAt time.Time, mailID string) (bool, error) {
	database, err := postgresUUID(databaseID)
	if err != nil || deleteAt.IsZero() {
		return false, ErrInvalid
	}
	id, err := postgresUUID(mailID)
	if err != nil {
		return false, ErrInvalid
	}
	n, err := sqlc.New().LinkManagedPostgresPlanExcessReminderMail(ctx, s.catalog, sqlc.LinkManagedPostgresPlanExcessReminderMailParams{
		MailID: id, DatabaseID: database, DeleteAt: pgtype.Timestamptz{Time: deleteAt.UTC(), Valid: true}})
	if err != nil {
		return false, mapPostgresError(err)
	}
	return n == 1, nil
}

// LinkCapEventMail implements NoticeMailLinker.
func (s *MemoryStore) LinkCapEventMail(_ context.Context, event CapEvent, _ string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if event.Threshold == CapThresholdHistoryLimited {
		return s.linkHistoryLimitNoticeMailLocked(event), nil
	}
	if event.DatabaseID != "" {
		key := memoryEgressHoldKey{event.DatabaseID, monthStart(event.PeriodStart)}
		stored, ok := s.egressHolds[key]
		if !ok || stored.Mailed || stored.SubjectID != event.SubjectID {
			return false, nil
		}
		stored.Mailed = true
		s.egressHolds[key] = stored
		return true, nil
	}
	key := memoryCapEventKey{event.SubjectID, monthStart(event.PeriodStart), event.Threshold}
	if _, ok := s.capEvents[key]; !ok || s.capEventsMailed[key] {
		return false, nil
	}
	s.capEventsMailed[key] = true
	return true, nil
}

// LinkRestoreSlotNoticeMail implements NoticeMailLinker.
func (s *MemoryStore) LinkRestoreSlotNoticeMail(_ context.Context, databaseID, kind, _ string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := memoryRestoreSlotNoticeKey{databaseID, kind}
	if _, ok := s.restoreSlotNotices[key]; !ok || s.restoreSlotNoticesMailed[key] {
		return false, nil
	}
	s.restoreSlotNoticesMailed[key] = true
	return true, nil
}

// LinkPlanExcessNoticeMail implements NoticeMailLinker.
func (s *MemoryStore) LinkPlanExcessNoticeMail(_ context.Context, databaseID string, deleteAt time.Time, _ string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.planExcessNotices[databaseID]
	if !ok || n.mailed {
		return false, nil
	}
	n.mailed, n.deleteAt = true, deleteAt.UTC()
	s.planExcessNotices[databaseID] = n
	return true, nil
}

// LinkPlanExcessReminderMail implements NoticeMailLinker.
func (s *MemoryStore) LinkPlanExcessReminderMail(_ context.Context, databaseID string, deleteAt time.Time, _ string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.planExcessNotices[databaseID]
	if !ok || !n.mailed || n.reminded || n.deleteAt.IsZero() || !n.deleteAt.Equal(deleteAt.UTC()) {
		return false, nil
	}
	n.reminded = true
	s.planExcessNotices[databaseID] = n
	return true, nil
}
