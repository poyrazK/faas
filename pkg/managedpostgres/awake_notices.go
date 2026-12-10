package managedpostgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// Awake notices (ADR-20261125231222): once a week, the account is told about
// each scale-to-zero database that was awake at least
// api.ManagedPostgresAwakeNoticeHoursPerDay a day over the last complete UTC
// week while one cause held at least api.ManagedPostgresAwakeNoticeCauseSharePercent
// of its starts. Notices are recorded per database and week, so a database is
// noticed at most once a week, and mailed once.

// AwakeNotice is one recorded notice.
type AwakeNotice struct {
	DatabaseID   string
	AccountID    string
	DatabaseName string
	WeekStart    time.Time
	AwakeSeconds int64
	Starts       int
	Cause        string
	AppSlug      string
	Detail       string
	CauseStarts  int
	RecordedAt   time.Time
}

// AwakeHoursPerDay is the week's average, rounded down.
func (n AwakeNotice) AwakeHoursPerDay() int {
	return int(n.AwakeSeconds / (7 * 3600))
}

// AwakeNoticeStore is an optional store capability.
type AwakeNoticeStore interface {
	// RecordAwakeNotices records the week's notices; a database already
	// noticed that week is left alone. It reports how many it recorded.
	RecordAwakeNotices(ctx context.Context, weekStart time.Time, minAwakeSeconds int64, minCausePercent int) (int64, error)
	// UnmailedAwakeNotices lists notices recorded at or after since that no
	// email has claimed, oldest first.
	UnmailedAwakeNotices(ctx context.Context, since time.Time, limit int) ([]AwakeNotice, error)
}

var _ AwakeNoticeStore = (*PostgresStore)(nil)

// RecordAwakeNotices implements AwakeNoticeStore.
func (s *PostgresStore) RecordAwakeNotices(ctx context.Context, weekStart time.Time, minAwakeSeconds int64, minCausePercent int) (int64, error) {
	n, err := sqlc.New().RecordManagedPostgresAwakeNotices(ctx, s.catalog, sqlc.RecordManagedPostgresAwakeNoticesParams{
		WeekStart: pgtype.Date{Time: weekStart.UTC(), Valid: true}, MinAwakeSeconds: minAwakeSeconds, MinCausePercent: int32(minCausePercent)})
	return n, mapPostgresError(err)
}

// UnmailedAwakeNotices implements AwakeNoticeStore.
func (s *PostgresStore) UnmailedAwakeNotices(ctx context.Context, since time.Time, limit int) ([]AwakeNotice, error) {
	if limit < 1 || limit > 500 {
		return nil, ErrInvalid
	}
	rows, err := sqlc.New().ListUnmailedManagedPostgresAwakeNotices(ctx, s.catalog, sqlc.ListUnmailedManagedPostgresAwakeNoticesParams{
		Since: databaseNullableTime(since), RowLimit: int32(limit)})
	if err != nil {
		return nil, mapPostgresError(err)
	}
	out := make([]AwakeNotice, 0, len(rows))
	for _, row := range rows {
		out = append(out, AwakeNotice{DatabaseID: postgresUUIDString(row.DatabaseID), AccountID: postgresUUIDString(row.AccountID),
			DatabaseName: row.Name, WeekStart: row.WeekStart.Time.UTC(), AwakeSeconds: row.AwakeSeconds, Starts: int(row.Starts),
			Cause: row.Cause, AppSlug: row.CauseAppSlug, Detail: row.CauseDetail, CauseStarts: int(row.CauseStarts),
			RecordedAt: row.RecordedAt.Time.UTC()})
	}
	return out, nil
}

// lastCompleteWeek is the Monday 00:00 UTC that starts the last complete
// week before now.
func lastCompleteWeek(now time.Time) time.Time {
	day := now.UTC().Truncate(24 * time.Hour)
	sinceMonday := (int(day.Weekday()) + 6) % 7
	return day.AddDate(0, 0, -sinceMonday-7)
}

// awakeNoticeBatch bounds the notices one pass mails.
const awakeNoticeBatch = 100

// noticeAwake records the last complete week's notices once the week has
// settled, and mails the unmailed ones, at most once an hour. A failure is
// logged; the next pass retries.
func (c *UsageCollector) noticeAwake(ctx context.Context) {
	store, ok := c.store.(AwakeNoticeStore)
	now := c.now()
	if !ok || c.notifyAwake == nil || now.Sub(c.awakeNoticedAt) < time.Hour {
		return
	}
	c.awakeNoticedAt = now
	minAwake := int64(api.ManagedPostgresAwakeNoticeHoursPerDay) * 7 * 3600
	week := lastCompleteWeek(now.Add(-api.ManagedPostgresAwakeNoticeSettle))
	if _, err := store.RecordAwakeNotices(ctx, week, minAwake, api.ManagedPostgresAwakeNoticeCauseSharePercent); err != nil {
		c.logger.Warn("managed postgres awake notices not recorded", "error", err)
		return
	}
	notices, err := store.UnmailedAwakeNotices(ctx, now.Add(-api.InternalMailManagedPostgresAwakeTTL), awakeNoticeBatch)
	if err != nil {
		c.logger.Warn("managed postgres awake notices not listed", "error", err)
		return
	}
	for _, notice := range notices {
		if err := c.notifyAwake(ctx, notice); err != nil {
			c.logger.Warn("managed postgres awake email not queued", "database_id", notice.DatabaseID, "error", err)
		}
	}
}

// AwakeNoticeMailClaimer is an optional store capability for mailing awake
// notices directly through the platform mailer (ADR-20261125231222
// amendment 2026-12-10). Claim marks one unmailed notice mailed at the given
// time and reports false when it was already mailed; Release clears that
// mark after the send failed, so the next pass retries the notice.
type AwakeNoticeMailClaimer interface {
	ClaimAwakeNoticeMail(ctx context.Context, databaseID string, weekStart, at time.Time) (bool, error)
	ReleaseAwakeNoticeMail(ctx context.Context, databaseID string, weekStart, at time.Time) error
}

var _ AwakeNoticeMailClaimer = (*PostgresStore)(nil)

// ClaimAwakeNoticeMail implements AwakeNoticeMailClaimer.
func (s *PostgresStore) ClaimAwakeNoticeMail(ctx context.Context, databaseID string, weekStart, at time.Time) (bool, error) {
	id, err := postgresUUID(databaseID)
	if err != nil || weekStart.IsZero() || at.IsZero() {
		return false, ErrInvalid
	}
	n, err := sqlc.New().ClaimManagedPostgresAwakeNoticeMail(ctx, s.catalog, sqlc.ClaimManagedPostgresAwakeNoticeMailParams{
		DatabaseID: id, WeekStart: pgtype.Date{Time: weekStart.UTC(), Valid: true}, MailedAt: pgtype.Timestamptz{Time: at.UTC(), Valid: true}})
	if err != nil {
		return false, mapPostgresError(err)
	}
	return n == 1, nil
}

// ReleaseAwakeNoticeMail implements AwakeNoticeMailClaimer.
func (s *PostgresStore) ReleaseAwakeNoticeMail(ctx context.Context, databaseID string, weekStart, at time.Time) error {
	id, err := postgresUUID(databaseID)
	if err != nil || weekStart.IsZero() || at.IsZero() {
		return ErrInvalid
	}
	_, err = sqlc.New().ReleaseManagedPostgresAwakeNoticeMail(ctx, s.catalog, sqlc.ReleaseManagedPostgresAwakeNoticeMailParams{
		DatabaseID: id, WeekStart: pgtype.Date{Time: weekStart.UTC(), Valid: true}, MailedAt: pgtype.Timestamptz{Time: at.UTC(), Valid: true}})
	return mapPostgresError(err)
}
