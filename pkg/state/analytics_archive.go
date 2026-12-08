package state

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// Analytics cold tier (ADR 20261208165344): raw events older than the hot
// window move to the archive bucket one (environment, UTC day) at a time;
// analytics_daily keeps the day's per-event summary.

// AnalyticsArchiveCandidate is an environment's UTC day with raw events
// older than the hot window.
type AnalyticsArchiveCandidate struct {
	AccountID, EnvironmentID string
	Day                      time.Time
}

// AnalyticsArchivedDay is one archived (environment, UTC day) object. Done
// is false while an archiver holds the day's claim; raw events of a day are
// deleted only once it is done.
type AnalyticsArchivedDay struct {
	AccountID, EnvironmentID string
	Day                      time.Time
	ObjectKey                string
	Events, Bytes            int64
	ArchivedAt               time.Time
	Done                     bool
}

// AnalyticsDailyRow is one event's summary of one archived UTC day.
type AnalyticsDailyRow struct {
	Day                                 time.Time
	Events, Customers, Subjects, Values int64
}

// AnalyticsArchiveStore keeps the analytics cold tier's bookkeeping.
type AnalyticsArchiveStore interface {
	// AnalyticsArchiveCandidates lists, oldest first, the days with raw
	// events before hotStart of accounts on one of plans.
	AnalyticsArchiveCandidates(ctx context.Context, hotStart time.Time, plans []string, limit int) ([]AnalyticsArchiveCandidate, error)
	// AnalyticsArchiveDay reads an archived day; ok is false when the day
	// is not archived.
	AnalyticsArchiveDay(ctx context.Context, environmentID string, day time.Time) (AnalyticsArchivedDay, bool, error)
	// ClaimAnalyticsArchiveDay claims d's day for claimID at now: a new
	// claim, or one taken before staleBefore. It reports false when the day
	// is done or another archiver holds a live claim.
	ClaimAnalyticsArchiveDay(ctx context.Context, d AnalyticsArchivedDay, claimID string, now, staleBefore time.Time) (bool, error)
	// CompleteAnalyticsArchiveDay marks a claimed day done and summarizes
	// its raw events into analytics_daily, in one transaction. It reports
	// false when the claim is no longer claimID's.
	CompleteAnalyticsArchiveDay(ctx context.Context, environmentID string, day time.Time, claimID string, events, bytes int64) (bool, error)
	// DeleteAnalyticsEventsOfDay deletes up to batch raw events of the day.
	DeleteAnalyticsEventsOfDay(ctx context.Context, environmentID string, day time.Time, batch int) (int64, error)
	// AnalyticsArchiveDays lists an environment's done archived days in
	// [from, until), oldest first.
	AnalyticsArchiveDays(ctx context.Context, environmentID string, from, until time.Time) ([]AnalyticsArchivedDay, error)
	// AnalyticsDailySeries reads one event's day summaries in [from, until).
	AnalyticsDailySeries(ctx context.Context, environmentID, name string, from, until time.Time) ([]AnalyticsDailyRow, error)
	// ExpiredAnalyticsArchiveDays lists archived or claimed days past their
	// plan's retention, of plans without a cold tier, or of deleted
	// environments, each once.
	ExpiredAnalyticsArchiveDays(ctx context.Context, now time.Time, retentionDays map[string]int, coldPlans []string, limit int) ([]AnalyticsArchivedDay, error)
	// ForgetAnalyticsArchiveDay deletes an archived day's row and summaries
	// once its object is gone.
	ForgetAnalyticsArchiveDay(ctx context.Context, environmentID string, day time.Time) error
}

// AnalyticsDay is the UTC day t falls in.
func AnalyticsDay(t time.Time) time.Time {
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func pgDay(t time.Time) pgtype.Date {
	return pgtype.Date{Time: AnalyticsDay(t), Valid: true}
}

func analyticsArchivedDay(r sqlc.AnalyticsArchiveDay) AnalyticsArchivedDay {
	return AnalyticsArchivedDay{AccountID: pgUUIDString(r.AccountID), EnvironmentID: pgUUIDString(r.EnvironmentID),
		Day: AnalyticsDay(r.Day.Time), ObjectKey: r.ObjectKey, Events: r.Events, Bytes: r.Bytes, ArchivedAt: r.ArchivedAt.Time.UTC(),
		Done: r.State == "done"}
}

func analyticsArchivedDays(rows []sqlc.AnalyticsArchiveDay) []AnalyticsArchivedDay {
	out := make([]AnalyticsArchivedDay, 0, len(rows))
	for _, r := range rows {
		out = append(out, analyticsArchivedDay(r))
	}
	return out
}

// AnalyticsArchiveCandidates implements AnalyticsArchiveStore.
func (s *PgStore) AnalyticsArchiveCandidates(ctx context.Context, hotStart time.Time, plans []string, limit int) ([]AnalyticsArchiveCandidate, error) {
	rows, err := sqlc.New().AnalyticsArchiveCandidates(ctx, s.pool, sqlc.AnalyticsArchiveCandidatesParams{
		HotStart: pgTimestamptzUTC(hotStart), Plans: plans, MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("analytics archive candidates: %w", err)
	}
	out := make([]AnalyticsArchiveCandidate, 0, len(rows))
	for _, r := range rows {
		out = append(out, AnalyticsArchiveCandidate{AccountID: pgUUIDString(r.AccountID),
			EnvironmentID: pgUUIDString(r.EnvironmentID), Day: AnalyticsDay(r.Day.Time)})
	}
	return out, nil
}

// AnalyticsArchiveDay implements AnalyticsArchiveStore.
func (s *PgStore) AnalyticsArchiveDay(ctx context.Context, environmentID string, day time.Time) (AnalyticsArchivedDay, bool, error) {
	r, err := sqlc.New().GetAnalyticsArchiveDay(ctx, s.pool, sqlc.GetAnalyticsArchiveDayParams{
		EnvironmentID: uuidToPgtype(environmentID), Day: pgDay(day)})
	if errors.Is(err, pgx.ErrNoRows) {
		return AnalyticsArchivedDay{}, false, nil
	}
	if err != nil {
		return AnalyticsArchivedDay{}, false, fmt.Errorf("analytics archive day: %w", err)
	}
	return analyticsArchivedDay(r), true, nil
}

// ClaimAnalyticsArchiveDay implements AnalyticsArchiveStore.
func (s *PgStore) ClaimAnalyticsArchiveDay(ctx context.Context, d AnalyticsArchivedDay, claimID string, now, staleBefore time.Time) (bool, error) {
	n, err := sqlc.New().ClaimAnalyticsArchiveDay(ctx, s.pool, sqlc.ClaimAnalyticsArchiveDayParams{
		AccountID: uuidToPgtype(d.AccountID), EnvironmentID: uuidToPgtype(d.EnvironmentID), Day: pgDay(d.Day),
		ObjectKey: d.ObjectKey, ClaimID: uuidToPgtype(claimID), ClaimedAt: pgTimestamptzUTC(now), StaleBefore: pgTimestamptzUTC(staleBefore)})
	if err != nil {
		return false, fmt.Errorf("claim analytics archive day: %w", err)
	}
	return n == 1, nil
}

// CompleteAnalyticsArchiveDay implements AnalyticsArchiveStore.
func (s *PgStore) CompleteAnalyticsArchiveDay(ctx context.Context, environmentID string, day time.Time, claimID string, events, bytes int64) (bool, error) {
	day = AnalyticsDay(day)
	q := sqlc.New()
	var done bool
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		n, err := q.CompleteAnalyticsArchiveDay(ctx, tx, sqlc.CompleteAnalyticsArchiveDayParams{Events: events, Bytes: bytes,
			EnvironmentID: uuidToPgtype(environmentID), Day: pgDay(day), ClaimID: uuidToPgtype(claimID)})
		if err != nil || n != 1 {
			return err
		}
		done = true
		return q.UpsertAnalyticsDailyForDay(ctx, tx, sqlc.UpsertAnalyticsDailyForDayParams{
			Day: pgDay(day), EnvironmentID: uuidToPgtype(environmentID),
			DayStart: pgTimestamptzUTC(day), DayEnd: pgTimestamptzUTC(day.AddDate(0, 0, 1))})
	})
	if err != nil {
		return false, fmt.Errorf("complete analytics archive day: %w", err)
	}
	return done, nil
}

// DeleteAnalyticsEventsOfDay implements AnalyticsArchiveStore.
func (s *PgStore) DeleteAnalyticsEventsOfDay(ctx context.Context, environmentID string, day time.Time, batch int) (int64, error) {
	day = AnalyticsDay(day)
	n, err := sqlc.New().DeleteAnalyticsEventsOfDay(ctx, s.pool, sqlc.DeleteAnalyticsEventsOfDayParams{
		EnvironmentID: uuidToPgtype(environmentID), DayStart: pgTimestamptzUTC(day),
		DayEnd: pgTimestamptzUTC(day.AddDate(0, 0, 1)), MaxRows: int32(batch)})
	if err != nil {
		return 0, fmt.Errorf("delete archived analytics events: %w", err)
	}
	return n, nil
}

// AnalyticsArchiveDays implements AnalyticsArchiveStore.
func (s *PgStore) AnalyticsArchiveDays(ctx context.Context, environmentID string, from, until time.Time) ([]AnalyticsArchivedDay, error) {
	rows, err := sqlc.New().ListAnalyticsArchiveDays(ctx, s.pool, sqlc.ListAnalyticsArchiveDaysParams{
		EnvironmentID: uuidToPgtype(environmentID), FromDay: pgDay(from), UntilDay: pgDay(until)})
	if err != nil {
		return nil, fmt.Errorf("analytics archive days: %w", err)
	}
	return analyticsArchivedDays(rows), nil
}

// AnalyticsDailySeries implements AnalyticsArchiveStore.
func (s *PgStore) AnalyticsDailySeries(ctx context.Context, environmentID, name string, from, until time.Time) ([]AnalyticsDailyRow, error) {
	rows, err := sqlc.New().AnalyticsDailySeries(ctx, s.pool, sqlc.AnalyticsDailySeriesParams{
		EnvironmentID: uuidToPgtype(environmentID), Name: name, FromDay: pgDay(from), UntilDay: pgDay(until)})
	if err != nil {
		return nil, fmt.Errorf("analytics daily series: %w", err)
	}
	out := make([]AnalyticsDailyRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, AnalyticsDailyRow{Day: AnalyticsDay(r.Day.Time), Events: r.Events,
			Customers: r.Customers, Subjects: r.Subjects, Values: r.ValueSum})
	}
	return out, nil
}

// ExpiredAnalyticsArchiveDays implements AnalyticsArchiveStore.
func (s *PgStore) ExpiredAnalyticsArchiveDays(ctx context.Context, now time.Time, retentionDays map[string]int, coldPlans []string, limit int) ([]AnalyticsArchivedDay, error) {
	q := sqlc.New()
	// A nil slice is NULL, and NOT (plan = ANY(NULL)) matches nothing.
	known := append([]string{}, coldPlans...)
	rows, err := q.OrphanAnalyticsArchiveDays(ctx, s.pool, sqlc.OrphanAnalyticsArchiveDaysParams{Plans: known, MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("orphan analytics archive days: %w", err)
	}
	out := analyticsArchivedDays(rows)
	plans := append([]string(nil), coldPlans...)
	sort.Strings(plans)
	for _, p := range plans {
		if len(out) >= limit {
			break
		}
		rows, err := q.ExpiredAnalyticsArchiveDaysForPlan(ctx, s.pool, sqlc.ExpiredAnalyticsArchiveDaysForPlanParams{
			CutoffDay: pgDay(now.UTC().AddDate(0, 0, -retentionDays[p])), Plan: p, MaxRows: int32(limit - len(out))})
		if err != nil {
			return nil, fmt.Errorf("expired analytics archive days: %w", err)
		}
		out = append(out, analyticsArchivedDays(rows)...)
	}
	return uniqueArchivedDays(out), nil
}

// uniqueArchivedDays drops a day listed twice (an orphan past retention).
func uniqueArchivedDays(days []AnalyticsArchivedDay) []AnalyticsArchivedDay {
	seen := map[string]bool{}
	out := days[:0]
	for _, d := range days {
		k := d.EnvironmentID + "/" + d.Day.Format(time.DateOnly)
		if !seen[k] {
			seen[k] = true
			out = append(out, d)
		}
	}
	return out
}

// ForgetAnalyticsArchiveDay implements AnalyticsArchiveStore.
func (s *PgStore) ForgetAnalyticsArchiveDay(ctx context.Context, environmentID string, day time.Time) error {
	q := sqlc.New()
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := q.DeleteAnalyticsDailyOfDay(ctx, tx, sqlc.DeleteAnalyticsDailyOfDayParams{
			EnvironmentID: uuidToPgtype(environmentID), Day: pgDay(day)}); err != nil {
			return err
		}
		return q.DeleteAnalyticsArchiveDay(ctx, tx, sqlc.DeleteAnalyticsArchiveDayParams{
			EnvironmentID: uuidToPgtype(environmentID), Day: pgDay(day)})
	})
	if err != nil {
		return fmt.Errorf("forget analytics archive day: %w", err)
	}
	return nil
}

var _ AnalyticsArchiveStore = (*PgStore)(nil)
