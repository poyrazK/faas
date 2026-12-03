package state

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// AlertAnomalyEvaluationStore stamps the latest anomaly evaluation and its
// explanation together. The passed rule is the version the evaluator read.
type AlertAnomalyEvaluationStore interface {
	RecordAlertAnomalyEvaluation(context.Context, AlertRule, time.Time, api.AlertAnomalyEvaluation) (bool, error)
}

var (
	_ AlertAnomalyEvaluationStore = (*PgStore)(nil)
	_ AlertAnomalyEvaluationStore = (*MemStore)(nil)
)

type alertFireEvaluationKey struct{}

type alertFireEvaluation struct {
	updatedAt       time.Time
	includeChannels bool
	leaseUntil      time.Time
}

func fireEvaluationFromContext(ctx context.Context) (alertFireEvaluation, bool) {
	evaluation, ok := ctx.Value(alertFireEvaluationKey{}).(alertFireEvaluation)
	return evaluation, ok
}

// WithAlertFireEvaluation fences a fire against edits and newer evaluations
// made after the evaluator recorded this rule's breach.
func WithAlertFireEvaluation(ctx context.Context, rule AlertRule, includeChannels bool, leaseUntil time.Time) context.Context {
	return context.WithValue(ctx, alertFireEvaluationKey{}, alertFireEvaluation{updatedAt: rule.UpdatedAt, includeChannels: includeChannels, leaseUntil: leaseUntil})
}

func alertFireEvaluationCurrent(ctx context.Context, current AlertRule, at time.Time) bool {
	expected, guarded := fireEvaluationFromContext(ctx)
	return !guarded || current.Enabled && current.UpdatedAt.Equal(expected.updatedAt) &&
		current.LastEvaluatedAt.Equal(at.Truncate(time.Microsecond))
}

// anomalyCheckedAt identifies the exact telemetry window used by the
// evaluator. Wall-clock time still orders delivery and state writes.
func anomalyCheckedAt(ctx context.Context) pgtype.Timestamptz {
	scheduled, ok := ctx.Value(alertObservationScheduleKey{}).(time.Time)
	return pgtype.Timestamptz{Time: scheduled.Truncate(time.Second), Valid: ok && !scheduled.IsZero()}
}

// A rule written by an older evaluator has only the wall-clock stamp.
// It bounds that evaluation's telemetry timestamp from above.
func acceptAnomalyCheck(ctx context.Context, rule *AlertRule) bool {
	checked := anomalyCheckedAt(ctx)
	if !checked.Valid {
		return true
	}
	previous := rule.anomalyCheckedAt
	if previous.IsZero() {
		previous = rule.LastEvaluatedAt.Truncate(time.Second)
	}
	if !checked.Time.After(previous) {
		return false
	}
	rule.anomalyCheckedAt = checked.Time
	return true
}

// A rule edit must invalidate evaluations even when two writes land in the
// same PostgreSQL microsecond.
func nextAlertRuleEditAt(previous time.Time) time.Time {
	now := time.Now().UTC().Truncate(time.Microsecond)
	if !now.After(previous) {
		return previous.UTC().Truncate(time.Microsecond).Add(time.Microsecond)
	}
	return now
}

// A continued breach can restore firing only as part of the checked
// evaluation write, while the original incident is still open.
func anomalyEvaluationState(reason api.AlertAnomalyEvaluationReason, comparison AlertComparison) AlertState {
	if reason == api.AlertAnomalyNotificationCooldown {
		return AlertStateFiring
	}
	return anomalySkippedState(reason, comparison)
}

func anomalySkippedState(reason api.AlertAnomalyEvaluationReason, comparison AlertComparison) AlertState {
	switch reason {
	case api.AlertAnomalyInsufficientTraffic, api.AlertAnomalyInsufficientHistory, api.AlertAnomalyZeroBaseline:
		return AlertStateUnknown
	case api.AlertAnomalyMinimumNotReached:
		if comparison == AlertBelowBaseline {
			return AlertStateUnknown
		}
	case api.AlertAnomalyTelemetryMissing, api.AlertAnomalyTelemetryUnavailable:
		return AlertStateDegraded
	}
	return ""
}

func (s *PgStore) RecordAlertAnomalyEvaluation(ctx context.Context, rule AlertRule, at time.Time, evidence api.AlertAnomalyEvaluation) (bool, error) {
	id, err := alertPgUUID(rule.ID)
	if err != nil {
		return false, err
	}
	// PostgreSQL stores timestamps at microsecond precision. Match the JSON
	// timestamp to the row so the read can reject mismatched evaluation stamps.
	at = at.UTC().Truncate(time.Microsecond)
	var payload []byte
	if evidence.Reason != "" {
		evidence.EvaluatedAt = at
		payload, err = json.Marshal(evidence)
		if err != nil {
			return false, err
		}
	}
	nextState := anomalyEvaluationState(evidence.Reason, rule.Comparison)
	rows, err := sqlc.New().RecordCustomerAlertAnomalyEvaluation(ctx, s.pool, sqlc.RecordCustomerAlertAnomalyEvaluationParams{
		ID: id, EvaluatedAt: pgtype.Timestamptz{Time: at, Valid: true}, CheckedAt: anomalyCheckedAt(ctx),
		ExpectedUpdatedAt:       pgtype.Timestamptz{Time: rule.UpdatedAt, Valid: true},
		ExpectedLastEvaluatedAt: pgtype.Timestamptz{Time: rule.LastEvaluatedAt, Valid: !rule.LastEvaluatedAt.IsZero()},
		Evidence:                payload, SkippedState: pgtype.Text{String: string(nextState), Valid: nextState != ""},
	})
	return rows > 0, err
}

func (m *MemStore) RecordAlertAnomalyEvaluation(ctx context.Context, rule AlertRule, at time.Time, evidence api.AlertAnomalyEvaluation) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, ok := m.alertRules[rule.ID]
	at = at.UTC().Truncate(time.Microsecond)
	if !ok || !current.Enabled || current.ObserveOnly || !api.IsAnomalyAlertComparison(string(current.Comparison)) ||
		!current.UpdatedAt.Equal(rule.UpdatedAt) || !at.After(current.LastEvaluatedAt) {
		return false, nil
	}
	if !acceptAnomalyCheck(ctx, &current) {
		return false, nil
	}
	if current.RecoveryConfirmationChecks > 1 && !current.LastEvaluatedAt.Equal(rule.LastEvaluatedAt) {
		return false, nil
	}
	if evidence.Reason != "" {
		evidence.EvaluatedAt = at
	}
	nextState := anomalyEvaluationState(evidence.Reason, current.Comparison)
	if nextState == AlertStateFiring && current.State != AlertStateFiring && !m.alertRuleEpisodeOpenLocked(rule.ID) {
		return false, nil
	}
	current.LastEvaluatedAt = at
	current.AnomalyEvaluation = evidence
	if nextState != "" && current.State != nextState {
		current.State = nextState
		if at.After(current.UpdatedAt) {
			current.UpdatedAt = at
		}
	}
	m.alertRules[rule.ID] = current
	return true, nil
}
