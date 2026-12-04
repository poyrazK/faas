package state

import (
	"cmp"
	"context"
	"math"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const alertObservationCoverageWindow = 24 * time.Hour

type alertObservationIntervalKey struct{}

type alertObservationScheduleKey struct{}

// WithAlertObservationSchedule carries the scheduled tick through any
// backlog or telemetry wait to the coverage writer.
func WithAlertObservationSchedule(ctx context.Context, scheduled time.Time) context.Context {
	return context.WithValue(ctx, alertObservationScheduleKey{}, scheduled.UTC().Truncate(time.Microsecond))
}

func alertObservationScheduledAt(ctx context.Context, attemptedAt time.Time) time.Time {
	scheduled, ok := ctx.Value(alertObservationScheduleKey{}).(time.Time)
	if !ok || scheduled.IsZero() || scheduled.After(attemptedAt) {
		return attemptedAt
	}
	return scheduled
}

// WithAlertObservationInterval carries the meter's configured schedule to the
// observation writer so the API can report missed evaluations at that cadence.
func WithAlertObservationInterval(ctx context.Context, interval time.Duration) context.Context {
	seconds := interval / time.Second
	return context.WithValue(ctx, alertObservationIntervalKey{}, int32(min(max(seconds, 1), math.MaxInt32)))
}

func observationIntervalFromContext(ctx context.Context) pgtype.Int4 {
	seconds, ok := ctx.Value(alertObservationIntervalKey{}).(int32)
	return pgtype.Int4{Int32: seconds, Valid: ok}
}

func alertObservationCoverageEdit(prior AlertRule, patch UpdateAlertRuleParams, observeOnly, enabled bool, at time.Time) (started, ended time.Time, reset bool) {
	changed := observationConditionChanged(prior, patch)
	wasActive := prior.ObserveOnly && prior.Enabled
	switch {
	case !observeOnly || changed && !enabled:
		return time.Time{}, time.Time{}, prior.ObserveOnly
	case enabled && (!wasActive || changed):
		return at, time.Time{}, prior.ObserveOnly
	case wasActive && !enabled:
		return prior.observationStartedAt, at, false
	default:
		return prior.observationStartedAt, prior.observationEndedAt, false
	}
}

func observationCadence(rule AlertRule) time.Duration {
	if rule.observationIntervalSeconds <= 0 {
		return api.AlertEvaluationDefaultInterval
	}
	return time.Duration(rule.observationIntervalSeconds) * time.Second
}

func observationCoverageWindow(rule AlertRule, asOf time.Time) (start, end time.Time) {
	start, end = rule.observationStartedAt, asOf
	if !rule.observationEndedAt.IsZero() && rule.observationEndedAt.Before(end) {
		end = rule.observationEndedAt
	}
	if cutoff := asOf.Add(-alertObservationCoverageWindow); cutoff.After(start) {
		start = cutoff
	}
	return start, end
}

// observationSlot returns the scheduled boundary at or before a timestamp.
func observationSlot(at, anchor time.Time, interval time.Duration) time.Duration {
	delta := at.Sub(anchor)
	slot := delta / interval
	if delta < 0 && delta%interval != 0 {
		slot--
	}
	return slot
}

// AlertObservationCoverageStore reads coverage for the fetched rule version.
type AlertObservationCoverageStore interface {
	AlertObservationCoverage(context.Context, AlertRule, time.Time) (api.AlertObservationCoverage, error)
}

type alertObservationCheck struct {
	at, scheduled, anchor time.Time
	cadence               time.Duration
	skipReason            api.AlertAnomalyEvaluationReason
}

func observationSkipReason(reason api.AlertAnomalyEvaluationReason, comparison AlertComparison) api.AlertAnomalyEvaluationReason {
	if anomalySkippedState(reason, comparison) != "" {
		return reason
	}
	return ""
}

func appendAlertObservationCheck(checks []alertObservationCheck, check alertObservationCheck) []alertObservationCheck {
	cutoff := check.at.Add(-alertObservationCoverageWindow)
	// Retain the last prior check as the schedule in effect at the cutoff.
	for len(checks) > 1 && !checks[1].at.After(cutoff) {
		checks = checks[1:]
	}
	return append(checks, check)
}

func (s *PgStore) AlertObservationCoverage(ctx context.Context, rule AlertRule, asOf time.Time) (api.AlertObservationCoverage, error) {
	id, err := alertPgUUID(rule.ID)
	if err != nil {
		return api.AlertObservationCoverage{}, err
	}
	rows, err := sqlc.New().ListCustomerAlertObservationCoverage(ctx, s.pool, sqlc.ListCustomerAlertObservationCoverageParams{
		ID:                id,
		CoverageCutoff:    pgtype.Timestamptz{Time: asOf.Add(-alertObservationCoverageWindow), Valid: true},
		ExpectedUpdatedAt: pgtype.Timestamptz{Time: rule.UpdatedAt, Valid: true},
		AsOf:              pgtype.Timestamptz{Time: asOf, Valid: true},
	})
	if err != nil {
		return api.AlertObservationCoverage{}, err
	}
	checks := make([]alertObservationCheck, 0, len(rows))
	for _, row := range rows {
		checks = append(checks, alertObservationCheck{
			at: row.EvaluatedAt.Time, scheduled: row.ScheduledAt.Time, anchor: row.ScheduleAnchor.Time,
			cadence: time.Duration(row.IntervalSeconds) * time.Second, skipReason: api.AlertAnomalyEvaluationReason(row.SkipReason),
		})
	}
	return observationCoverage(rule, checks, asOf), nil
}

func (m *MemStore) AlertObservationCoverage(_ context.Context, rule AlertRule, asOf time.Time) (api.AlertObservationCoverage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, ok := m.alertRules[rule.ID]
	if !ok || !current.ObserveOnly || !current.UpdatedAt.Equal(rule.UpdatedAt) {
		return api.AlertObservationCoverage{}, nil
	}
	return observationCoverage(current, current.observationChecks, asOf), nil
}

func observationCoverage(rule AlertRule, checks []alertObservationCheck, asOf time.Time) api.AlertObservationCoverage {
	var coverage api.AlertObservationCoverage
	cutoff := asOf.Add(-alertObservationCoverageWindow)
	start, end := observationCoverageWindow(rule, asOf)
	skips := map[api.AlertAnomalyEvaluationReason]int{}
	anchor, cadence := rule.observationScheduleAt, observationCadence(rule)
	// Older writers record an attempt without schedule metadata. Use the
	// first known schedule for a legacy prefix, then carry the active phase
	// forward until an attempt supplies a new schedule.
	for _, check := range checks {
		if check.at.After(asOf) {
			break
		}
		if !check.anchor.IsZero() && check.cadence > 0 {
			anchor, cadence = check.anchor, check.cadence
			break
		}
	}
	var scheduled []alertObservationCheck
	for _, check := range checks {
		if check.at.After(asOf) {
			break
		}
		coverage.LastCheckedAt = check.at
		if check.at.After(cutoff) {
			skips[check.skipReason]++
		}
		if check.anchor.IsZero() || check.cadence <= 0 {
			if !check.scheduled.After(rule.observationStartedAt) {
				continue
			}
			if anchor.IsZero() {
				anchor = check.scheduled
			}
			check.anchor, check.cadence = anchor, cadence
		}
		anchor, cadence = check.anchor, check.cadence
		scheduled = append(scheduled, check)
	}
	for reason, count := range skips {
		addAlertObservationCoverage(&coverage, reason, count, coverage.LastCheckedAt)
	}
	slices.SortFunc(coverage.Skipped, func(a, b api.AlertObservationSkipCount) int {
		return cmp.Compare(a.Reason, b.Reason)
	})
	if rule.observationStartedAt.IsZero() || !end.After(start) {
		return coverage
	}
	if len(scheduled) == 0 {
		cadence := observationCadence(rule)
		coverage.Expected = int(end.Sub(start) / cadence)
		if anchor := rule.observationScheduleAt; !anchor.IsZero() {
			coverage.Expected = int(observationSlot(end, anchor, cadence) - observationSlot(start, anchor, cadence))
		}
		coverage.Missed = coverage.Expected
		return coverage
	}
	// Each cadence has its own phase. Count the slots between checks on that
	// schedule and leave the gap around a cadence change unassigned.
	for len(scheduled) > 0 {
		period := scheduled[0]
		n := 1
		for n < len(scheduled) && period.anchor.Equal(scheduled[n].anchor) && period.cadence == scheduled[n].cadence {
			n++
		}
		periodEnd := end
		if n < len(scheduled) {
			periodEnd = scheduled[n-1].scheduled
		}
		expected, covered := observationPeriodSlots(scheduled[:n], start, periodEnd, cutoff)
		coverage.Expected += expected
		coverage.Missed += expected - covered
		scheduled = scheduled[n:]
		if len(scheduled) > 0 && scheduled[0].anchor.After(start) {
			start = scheduled[0].anchor.Add(-time.Nanosecond)
		}
	}
	return coverage
}

func observationPeriodSlots(checks []alertObservationCheck, start, end, cutoff time.Time) (expected, covered int) {
	if !end.After(start) {
		return 0, 0
	}
	anchor, cadence := checks[0].anchor, checks[0].cadence
	first, last := observationSlot(start, anchor, cadence), observationSlot(end, anchor, cadence)
	slots := make(map[time.Duration]struct{}, len(checks))
	for _, check := range checks {
		slot := observationSlot(check.scheduled, anchor, cadence)
		if check.at.After(cutoff) && slot > first && slot <= last {
			slots[slot] = struct{}{}
		}
	}
	return int(last - first), len(slots)
}

func addAlertObservationCoverage(coverage *api.AlertObservationCoverage, reason api.AlertAnomalyEvaluationReason, count int, lastCheckedAt time.Time) {
	if lastCheckedAt.After(coverage.LastCheckedAt) {
		coverage.LastCheckedAt = lastCheckedAt
	}
	coverage.Attempted += count
	if reason == "" {
		coverage.Completed += count
	} else if count != 0 {
		coverage.Skipped = append(coverage.Skipped, api.AlertObservationSkipCount{Reason: reason, Count: count})
	}
}
