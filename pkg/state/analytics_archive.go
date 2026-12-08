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

// AnalyticsArchivedDay is one archived (environment, UTC day) object.
type AnalyticsArchivedDay struct {
	AccountID, EnvironmentID string
	Day                      time.Time
	ObjectKey                string
	Events, Bytes            int64
	ArchivedAt               time.Time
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
	// RecordAnalyticsArchiveDay summarizes the day's raw events into
	// analytics_daily and records the archived object, in one transaction.
	RecordAnalyticsArchiveDay(ctx context.Context, d AnalyticsArchivedDay) error
	// DeleteAnalyticsEventsOfDay deletes up to batch raw events of the day.
	DeleteAnalyticsEventsOfDay(ctx context.Context, environmentID string, day time.Time, batch int) (int64, error)
	// AnalyticsArchiveDays lists an environment's archived days in
	// [from, until), oldest first.
	AnalyticsArchiveDays(ctx context.Context, environmentID string, from, until time.Time) ([]AnalyticsArchivedDay, error)
	// AnalyticsDailySeries reads one event's day summaries in [from, until).
	AnalyticsDailySeries(ctx context.Context, environmentID, name string, from, until time.Time) ([]AnalyticsDailyRow, error)
	// ExpiredAnalyticsArchiveDays lists archived days past their plan's
	// retention, of plans without a cold tier, or of deleted environments.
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
		Day: AnalyticsDay(r.Day.Time), ObjectKey: r.ObjectKey, Events: r.Events, Bytes: r.Bytes, ArchivedAt: r.ArchivedAt.Time.UTC()}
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

// RecordAnalyticsArchiveDay implements AnalyticsArchiveStore.
func (s *PgStore) RecordAnalyticsArchiveDay(ctx context.Context, d AnalyticsArchivedDay) error {
	day := AnalyticsDay(d.Day)
	q := sqlc.New()
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := q.UpsertAnalyticsDailyForDay(ctx, tx, sqlc.UpsertAnalyticsDailyForDayParams{
			Day: pgDay(day), EnvironmentID: uuidToPgtype(d.EnvironmentID),
			DayStart: pgTimestamptzUTC(day), DayEnd: pgTimestamptzUTC(day.AddDate(0, 0, 1))}); err != nil {
			return err
		}
		return q.InsertAnalyticsArchiveDay(ctx, tx, sqlc.InsertAnalyticsArchiveDayParams{
			AccountID: uuidToPgtype(d.AccountID), EnvironmentID: uuidToPgtype(d.EnvironmentID), Day: pgDay(day),
			ObjectKey: d.ObjectKey, Events: d.Events, Bytes: d.Bytes})
	})
	if err != nil {
		return fmt.Errorf("record analytics archive day: %w", err)
	}
	return nil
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
	return out, nil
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
