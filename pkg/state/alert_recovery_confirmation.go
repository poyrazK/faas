package state

import (
	"context"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// AlertAnomalyRecoveryStore closes a live incident only while its healthy
// evaluation and rule configuration are still current.
type AlertAnomalyRecoveryStore interface {
	AlertAnomalyEvaluationStore
	AlertRuleEpisodeOpen(ctx context.Context, ruleID string) (bool, error)
	StandDownAlertAnomaly(ctx context.Context, rule AlertRule, reason string, at time.Time) (bool, *AlertWebhookStandDown, error)
	ResolveEvaluatedAlertAnomaly(ctx context.Context, rule AlertRule, evaluatedAt time.Time, confirmed bool, delivery *AlertAnomalyRecoveryDelivery) (bool, *AlertWebhookStandDown, error)
}

// AlertAnomalyRecoveryDelivery describes which terminal notifications are
// owed for a healthy evaluation of an open episode.
type AlertAnomalyRecoveryDelivery struct {
	Observed  float64
	PagerDuty bool
}

var (
	_ AlertAnomalyRecoveryStore = (*PgStore)(nil)
	_ AlertAnomalyRecoveryStore = (*MemStore)(nil)
)

func validAlertRecoveryConfirmation(rule AlertRule) bool {
	return rule.RecoveryConfirmationChecks == 1 ||
		(rule.RecoveryConfirmationChecks == api.AnomalyReplayRecoveryChecks &&
			rule.AppID != "" && api.IsAnomalyAlertComparison(string(rule.Comparison)))
}

// ConfirmAlertAnomalyRecovery advances the streak after a healthy check on
// an open incident. The latest recorded evaluation is the durable checkpoint.
func ConfirmAlertAnomalyRecovery(rule AlertRule, evidence api.AlertAnomalyEvaluation) api.AlertAnomalyEvaluation {
	if rule.RecoveryConfirmationChecks != api.AnomalyReplayRecoveryChecks {
		return evidence
	}
	evidence.Reason = api.AlertAnomalyRecoveryPending
	evidence.Count = 1
	evidence.RequiredCount = int64(rule.RecoveryConfirmationChecks)
	previous := rule.AnomalyEvaluation
	if previous.EvaluatedAt.Equal(rule.LastEvaluatedAt) &&
		(previous.Reason == api.AlertAnomalyRecoveryPending || previous.Reason == api.AlertAnomalyRecoveryConfirmed) {
		evidence.Reason = api.AlertAnomalyRecoveryConfirmed
		evidence.Count = evidence.RequiredCount
	}
	return evidence
}

func (s *PgStore) ResolveEvaluatedAlertAnomaly(ctx context.Context, rule AlertRule, at time.Time, confirmed bool, delivery *AlertAnomalyRecoveryDelivery) (bool, *AlertWebhookStandDown, error) {
	at = at.UTC().Truncate(time.Microsecond)
	id, err := alertPgUUID(rule.ID)
	if err != nil {
		return false, nil, err
	}
	var changed bool
	var notice *AlertWebhookStandDown
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		queries := sqlc.New()
		// A fire lease changes the outbox row under this same lock. Read
		// its state in the following statement after taking the lock.
		if _, err := queries.LockCustomerAlertRule(ctx, tx, id); err != nil {
			return mapErr(err)
		}
		var err error
		changed, err = setAlertRuleState(ctx, tx, rule.ID, AlertStateOk, at, &rule.UpdatedAt, confirmed)
		if err != nil || !changed || delivery == nil {
			return err
		}
		if delivery.PagerDuty {
			err = queries.QueueAnomalyPagerDutyResolves(ctx, tx, sqlc.QueueAnomalyPagerDutyResolvesParams{
				RuleID: id, Observed: delivery.Observed, ResolvedAt: pgtype.Timestamptz{Time: at, Valid: true},
			})
			if err != nil {
				return err
			}
		}
		notice, err = queueAlertWebhookNotice(ctx, tx, rule, at, &delivery.Observed, "")
		return err
	})
	return changed && err == nil, notice, err
}

func (m *MemStore) ResolveEvaluatedAlertAnomaly(_ context.Context, rule AlertRule, at time.Time, confirmed bool, delivery *AlertAnomalyRecoveryDelivery) (bool, *AlertWebhookStandDown, error) {
	at = at.UTC().Truncate(time.Microsecond)
	m.mu.Lock()
	defer m.mu.Unlock()
	changed, err := m.setAlertRuleStateLocked(rule.ID, AlertStateOk, at, &rule.UpdatedAt, confirmed)
	if err != nil || !changed || delivery == nil {
		return changed, nil, err
	}
	live := m.alertRules[rule.ID]
	if delivery.PagerDuty {
		m.queueAnomalyPagerDutyResolvesLocked(live, delivery.Observed, at)
	}
	return true, m.queueAlertWebhookNoticeLocked(live, at, &delivery.Observed, ""), nil
}

// StandDownAlertAnomaly commits terminal notices with the episode closure.
// A stale pause or entitlement decision cannot end a newer rule version.
func (s *PgStore) StandDownAlertAnomaly(ctx context.Context, rule AlertRule, reason string, at time.Time) (bool, *AlertWebhookStandDown, error) {
	id, err := alertPgUUID(rule.ID)
	if err != nil {
		return false, nil, err
	}
	if !validStandDownReason(reason) {
		return false, nil, ErrInvalidArgument
	}
	at = at.UTC().Truncate(time.Microsecond)
	var open bool
	var notice *AlertWebhookStandDown
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New()
		live, err := customerAlertRuleResult(q.LockCustomerAlertRule(ctx, tx, id))
		if err != nil || !anomalyStandDownCurrent(rule, live) {
			return err
		}
		open, err = q.AlertRuleEpisodeOpen(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err = q.QueueAlertChannelStandDowns(ctx, tx, sqlc.QueueAlertChannelStandDownsParams{
			RuleID: id, Reason: reason, At: pgtype.Timestamptz{Time: at, Valid: true}, ObservationTransition: true,
		}); err != nil {
			return err
		}
		notice, err = queueAlertWebhookNotice(ctx, tx, live, at, nil, reason)
		if err != nil {
			return err
		}
		_, err = setAlertRuleState(ctx, tx, rule.ID, AlertStateOk, at, nil, false)
		return err
	})
	return open && err == nil, notice, err
}

func (m *MemStore) StandDownAlertAnomaly(_ context.Context, rule AlertRule, reason string, at time.Time) (bool, *AlertWebhookStandDown, error) {
	if !validStandDownReason(reason) {
		return false, nil, ErrInvalidArgument
	}
	at = at.UTC().Truncate(time.Microsecond)
	m.mu.Lock()
	defer m.mu.Unlock()
	live, ok := m.alertRules[rule.ID]
	if !ok || !anomalyStandDownCurrent(rule, live) {
		return false, nil, nil
	}
	open := m.alertRuleEpisodeOpenLocked(rule.ID)
	m.queueAlertChannelStandDownsLocked(live, reason, at, true, nil)
	notice := m.queueAlertWebhookNoticeLocked(live, at, nil, reason)
	_, err := m.setAlertRuleStateLocked(rule.ID, AlertStateOk, at, nil, false)
	return open, notice, err
}

func anomalyStandDownCurrent(expected, live AlertRule) bool {
	return !live.ObserveOnly && live.State != AlertStateOk && live.State == expected.State &&
		live.UpdatedAt.Equal(expected.UpdatedAt) && live.LastEvaluatedAt.Equal(expected.LastEvaluatedAt) &&
		live.LastFiredAt.Equal(expected.LastFiredAt) && api.IsAnomalyAlertComparison(string(live.Comparison))
}

func (m *MemStore) queueAnomalyPagerDutyResolvesLocked(rule AlertRule, observed float64, at time.Time) {
	var accepted []string
	var unsettled map[string]time.Time
	for _, episode := range m.alertEpisodes {
		if episode.RuleID == rule.ID && episode.ResolvedAt != nil && episode.ResolvedAt.Equal(at) {
			accepted, unsettled = episode.deliveredPagerDutyChannelIDs, episode.unsettledPagerDutyFires
			break
		}
	}
	for _, channel := range m.listAlertRuleChannelsLocked(rule) {
		if channel.Kind != "pagerduty" || (!slices.Contains(accepted, channel.ID) && unsettled[channel.ID].IsZero()) {
			continue
		}
		key := alertChannelRetryKey{rule.ID, channel.ID}
		if _, stoodDown := m.alertChannelStandDowns[key]; stoodDown {
			continue
		}
		if m.alertChannelResolveRetries == nil {
			m.alertChannelResolveRetries = make(map[alertChannelRetryKey]AlertChannelResolveRetry)
		}
		m.alertChannelResolveRetries[key] = AlertChannelResolveRetry{
			RuleID: rule.ID, ChannelID: channel.ID, Observed: observed, ResolvedAt: at, Attempts: 1, NextAttemptAt: at,
		}
	}
}
