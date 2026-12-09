package state

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// Why an alert episode ended without its rule recovering
// (ADR-20261104142830); mirrors alert_channel_stand_downs_reason_check.
const (
	StandDownDisabled     = "disabled"
	StandDownNotReleased  = "not_released"
	StandDownAppDeleted   = "app_deleted"
	StandDownDeleted      = "deleted"
	StandDownRouteChanged = "route_changed"
)

// AlertChannelStandDown is a recovery notice a notification channel is owed
// for an episode that ended without its rule recovering. It carries the
// rule's name and metric so it can still be sent once the rule is gone.
type AlertChannelStandDown struct {
	RuleID, ChannelID, AccountID string
	AppID                        string // "" for an account-wide rule
	RuleName, RuleMetric, Reason string
	QueuedAt                     time.Time
	Attempts                     int
	PagerDutyTargetSealed        []byte
	PagerDutyRegion              string
}

// AlertChannelStandDownStore queues and drains those notices. Optional on
// Store; callers type-assert. A deleted rule's notices are queued by the
// alert_rules_channel_stand_downs trigger (MemStore: deleteAlertRuleLocked).
type AlertChannelStandDownStore interface {
	// QueueAlertChannelStandDowns owes each channel bound to the rule a
	// notice when the rule has an open episode, and moves the rule's
	// undelivered resolve retries into the queue. It returns the rows
	// queued; a channel already owed one keeps it.
	QueueAlertChannelStandDowns(ctx context.Context, ruleID, reason string, at time.Time) (int64, error)
	// DueAlertChannelStandDowns lists up to maxRows notices due at now, the
	// longest-waiting first.
	DueAlertChannelStandDowns(ctx context.Context, now time.Time, maxRows int) ([]AlertChannelStandDown, error)
	// LeaseAlertChannelStandDown claims the terminal send across workers.
	LeaseAlertChannelStandDown(ctx context.Context, notice AlertChannelStandDown, now, until time.Time) (bool, error)
	FinishAlertChannelStandDown(ctx context.Context, notice AlertChannelStandDown, lease, next time.Time, lastErr string, sentToPagerDuty bool) error
	// RecordAlertChannelStandDownAttempt counts a failed attempt.
	RecordAlertChannelStandDownAttempt(ctx context.Context, ruleID, channelID string, next time.Time, lastErr string) error
	DeleteAlertChannelStandDown(ctx context.Context, ruleID, channelID string) error
	// AlertChannelStandDownPending reports a terminal notice from entering
	// Observe only. A new fire may supersede ordinary queued notices.
	AlertChannelStandDownPending(ctx context.Context, ruleID, channelID string, supersede bool) (bool, error)
	// ListPagerDutyObservationStandDownChannels includes unbound channels
	// that still owe a resolve and may share a binding's routing key.
	ListPagerDutyObservationStandDownChannels(ctx context.Context, ruleID string) ([]NotificationChannel, error)
	// ClearAlertChannelStandDowns drops ordinary notices for a rule.
	ClearAlertChannelStandDowns(ctx context.Context, ruleID string) error
	// ListStrandedAlertRules lists up to maxRows rules that are not ok but
	// are no longer evaluated: disabled, or their app deleted.
	ListStrandedAlertRules(ctx context.Context, maxRows int) ([]AlertRule, error)
	// AlertRuleEpisodeOpen reports whether the rule has an open episode,
	// that is, it turned firing and has not been ok since.
	AlertRuleEpisodeOpen(ctx context.Context, ruleID string) (bool, error)
}

func (s *PgStore) QueueAlertChannelStandDowns(ctx context.Context, ruleID, reason string, at time.Time) (int64, error) {
	rule, err := alertPgUUID(ruleID)
	if err != nil || !rule.Valid || !validStandDownReason(reason) {
		return 0, ErrInvalidArgument
	}
	n, err := sqlc.New().QueueAlertChannelStandDowns(ctx, s.pool, sqlc.QueueAlertChannelStandDownsParams{
		RuleID: rule, Reason: reason, At: pgtype.Timestamptz{Time: at.UTC(), Valid: true},
	})
	if err != nil {
		return 0, fmt.Errorf("state: queue channel stand-downs: %w", mapErr(err))
	}
	return n, nil
}

func (s *PgStore) DueAlertChannelStandDowns(ctx context.Context, now time.Time, maxRows int) ([]AlertChannelStandDown, error) {
	rows, err := sqlc.New().DueAlertChannelStandDowns(ctx, s.pool, sqlc.DueAlertChannelStandDownsParams{
		Now: pgtype.Timestamptz{Time: now.UTC(), Valid: true}, MaxRows: int32(maxRows),
	})
	if err != nil {
		return nil, fmt.Errorf("state: list due channel stand-downs: %w", err)
	}
	out := make([]AlertChannelStandDown, 0, len(rows))
	for _, row := range rows {
		out = append(out, AlertChannelStandDown{
			RuleID: row.RuleID, ChannelID: row.ChannelID, AccountID: row.AccountID, AppID: row.AppID,
			RuleName: row.RuleName, RuleMetric: row.RuleMetric, Reason: row.Reason,
			QueuedAt: row.QueuedAt.Time.UTC(), Attempts: int(row.Attempts),
			PagerDutyTargetSealed: row.PagerdutyTargetSealed, PagerDutyRegion: row.PagerdutyRegion,
		})
	}
	return out, nil
}

func (s *PgStore) LeaseAlertChannelStandDown(ctx context.Context, notice AlertChannelStandDown, now, until time.Time) (bool, error) {
	rule, channel, err := alertChannelRetryKeys(notice.RuleID, notice.ChannelID)
	if err != nil {
		return false, err
	}
	n, err := sqlc.New().LeaseAlertChannelStandDown(ctx, s.pool, sqlc.LeaseAlertChannelStandDownParams{
		RuleID: rule, ChannelID: channel, QueuedAt: pgtype.Timestamptz{Time: notice.QueuedAt, Valid: true},
		Now: pgtype.Timestamptz{Time: now.UTC(), Valid: true}, LeaseUntil: pgtype.Timestamptz{Time: until.UTC(), Valid: true},
	})
	return n == 1, err
}

func (s *PgStore) FinishAlertChannelStandDown(ctx context.Context, notice AlertChannelStandDown, lease, next time.Time, lastErr string, sentToPagerDuty bool) error {
	rule, channel, err := alertChannelRetryKeys(notice.RuleID, notice.ChannelID)
	if err != nil {
		return err
	}
	return sqlc.New().FinishAlertChannelStandDown(ctx, s.pool, sqlc.FinishAlertChannelStandDownParams{
		RuleID: rule, ChannelID: channel, LeaseUntil: pgtype.Timestamptz{Time: lease.UTC(), Valid: true},
		NextAttemptAt:   pgtype.Timestamptz{Time: next.UTC(), Valid: !next.IsZero()},
		LastError:       truncateUTF8Bytes(lastErr, alertChannelRetryErrorMax),
		SentToPagerduty: sentToPagerDuty,
	})
}

func (s *PgStore) RecordAlertChannelStandDownAttempt(ctx context.Context, ruleID, channelID string, next time.Time, lastErr string) error {
	rule, channel, err := alertChannelRetryKeys(ruleID, channelID)
	if err != nil {
		return err
	}
	err = sqlc.New().RecordAlertChannelStandDownAttempt(ctx, s.pool, sqlc.RecordAlertChannelStandDownAttemptParams{
		NextAttemptAt: pgtype.Timestamptz{Time: next.UTC(), Valid: true},
		LastError:     truncateUTF8Bytes(lastErr, alertChannelRetryErrorMax), RuleID: rule, ChannelID: channel,
	})
	if err != nil {
		return fmt.Errorf("state: record channel stand-down attempt: %w", err)
	}
	return nil
}

func (s *PgStore) DeleteAlertChannelStandDown(ctx context.Context, ruleID, channelID string) error {
	rule, channel, err := alertChannelRetryKeys(ruleID, channelID)
	if err != nil {
		return err
	}
	if err := sqlc.New().DeleteAlertChannelStandDown(ctx, s.pool, sqlc.DeleteAlertChannelStandDownParams{RuleID: rule, ChannelID: channel}); err != nil {
		return fmt.Errorf("state: delete channel stand-down: %w", err)
	}
	return nil
}

func (s *PgStore) AlertChannelStandDownPending(ctx context.Context, ruleID, channelID string, supersede bool) (bool, error) {
	rule, channel, err := alertChannelRetryKeys(ruleID, channelID)
	if err != nil {
		return false, err
	}
	return sqlc.New().AlertChannelStandDownPending(ctx, s.pool, sqlc.AlertChannelStandDownPendingParams{
		RuleID: rule, ChannelID: channel, Supersede: supersede,
	})
}

func (s *PgStore) ListPagerDutyObservationStandDownChannels(ctx context.Context, ruleID string) ([]NotificationChannel, error) {
	rule, err := alertPgUUID(ruleID)
	if err != nil || !rule.Valid {
		return nil, ErrInvalidArgument
	}
	rows, err := sqlc.New().ListPagerDutyObservationStandDownChannels(ctx, s.pool, rule)
	if err != nil {
		return nil, fmt.Errorf("state: list PagerDuty stand-down destinations: %w", err)
	}
	out := make([]NotificationChannel, 0, len(rows))
	for _, row := range rows {
		channel := channelFromRow(row.NotificationChannel)
		channel.TargetSealed = row.StandDownTargetSealed
		channel.PagerDutyRegion = row.StandDownRegion
		out = append(out, channel)
	}
	return out, nil
}

func (s *PgStore) ClearAlertChannelStandDowns(ctx context.Context, ruleID string) error {
	rule, err := alertPgUUID(ruleID)
	if err != nil || !rule.Valid {
		return ErrInvalidArgument
	}
	if err := sqlc.New().ClearAlertChannelStandDowns(ctx, s.pool, rule); err != nil {
		return fmt.Errorf("state: clear channel stand-downs: %w", err)
	}
	return nil
}

func (s *PgStore) ListStrandedAlertRules(ctx context.Context, maxRows int) ([]AlertRule, error) {
	return customerAlertRules(sqlc.New().ListStrandedAlertRules(ctx, s.pool, int32(maxRows)))
}

func (s *PgStore) AlertRuleEpisodeOpen(ctx context.Context, ruleID string) (bool, error) {
	rule, err := alertPgUUID(ruleID)
	if err != nil || !rule.Valid {
		return false, ErrInvalidArgument
	}
	open, err := sqlc.New().AlertRuleEpisodeOpen(ctx, s.pool, rule)
	if err != nil {
		return false, fmt.Errorf("state: read open alert episode: %w", err)
	}
	return open, nil
}

func validStandDownReason(reason string) bool {
	switch reason {
	case StandDownDisabled, StandDownNotReleased, StandDownAppDeleted, StandDownDeleted, StandDownRouteChanged:
		return true
	}
	return false
}

// memStandDown is one queued notice and its retry state.
type memStandDown struct {
	AlertChannelStandDown
	nextAttemptAt         time.Time
	leasedUntil           time.Time
	lastError             string
	observationTransition bool
}

func (m *MemStore) QueueAlertChannelStandDowns(_ context.Context, ruleID, reason string, at time.Time) (int64, error) {
	if !validStandDownReason(reason) {
		return 0, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rule, ok := m.alertRules[ruleID]
	if !ok {
		return 0, nil
	}
	return m.queueAlertChannelStandDownsLocked(rule, reason, at.UTC(), false, nil), nil
}

// queueAlertChannelStandDownsLocked mirrors QueueAlertChannelStandDowns and
// the alert_rules_channel_stand_downs trigger; m.mu is held.
func (m *MemStore) queueAlertChannelStandDownsLocked(rule AlertRule, reason string, at time.Time, observationTransition bool, retained []string) int64 {
	owed := map[string]bool{}
	if m.alertRuleEpisodeOpenLocked(rule.ID) &&
		(!api.IsAnomalyAlertComparison(string(rule.Comparison)) || rule.anomalyEpisodeChannels == nil || *rule.anomalyEpisodeChannels) {
		for _, id := range m.alertRuleChannels[rule.ID] {
			if api.IsAnomalyAlertComparison(string(rule.Comparison)) && rule.anomalyEpisodeChannels != nil &&
				m.isPagerDutyResolveChannelLocked(rule, id) && !m.alertPagerDutyFireAcceptedOrActiveLocked(rule.ID, id, at) {
				continue
			}
			owed[id] = true
		}
	}
	for k := range m.alertChannelResolveRetries {
		if k.rule == rule.ID {
			owed[k.channel] = true
		}
	}
	live := make(map[string]NotificationChannel)
	for _, c := range m.notificationChannels[rule.AccountID] {
		live[c.ID] = c
	}
	if m.alertChannelStandDowns == nil {
		m.alertChannelStandDowns = map[alertChannelRetryKey]memStandDown{}
	}
	var queued int64
	for channelID := range owed {
		ch, exists := live[channelID]
		if !exists || retained != nil && (ch.Kind != "pagerduty" || slices.Contains(retained, channelID)) {
			continue
		}
		key := alertChannelRetryKey{rule.ID, channelID}
		if !m.alertChannelResolveRetries[key].LeaseUntil.After(at) {
			delete(m.alertChannelResolveRetries, key)
		}
		notice, exists := m.alertChannelStandDowns[key]
		if !exists {
			notice = memStandDown{
				AlertChannelStandDown: AlertChannelStandDown{
					RuleID: rule.ID, ChannelID: channelID, AccountID: rule.AccountID, AppID: rule.AppID,
					RuleName: rule.Name, RuleMetric: string(rule.Metric), Reason: reason, QueuedAt: at,
				},
				nextAttemptAt: at,
			}
			queued++
		}
		if (observationTransition || ch.Kind == "pagerduty" && api.IsAnomalyAlertComparison(string(rule.Comparison))) && !notice.observationTransition {
			notice.observationTransition = true
			if ch.Kind == "pagerduty" {
				notice.PagerDutyTargetSealed = bytes.Clone(ch.TargetSealed)
				notice.PagerDutyRegion = ch.PagerDutyRegion
			}
		}
		m.alertChannelStandDowns[key] = notice
	}
	return queued
}

func (m *MemStore) alertPagerDutyFireAcceptedOrActiveLocked(ruleID, channelID string, at time.Time) bool {
	for _, episode := range m.alertEpisodes {
		if episode.RuleID == ruleID && episode.ResolvedAt == nil &&
			(slices.Contains(episode.deliveredPagerDutyChannelIDs, channelID) || !episode.unsettledPagerDutyFires[channelID].IsZero()) {
			return true
		}
	}
	return m.alertFireLeasedLocked(ruleID, channelID, "", at)
}

// The delete cascades remove leases along with the original deliveries.
func (m *MemStore) queueDeletedAlertChannelStandDownsLocked(rule AlertRule, at time.Time) {
	m.queueAlertChannelStandDownsLocked(rule, StandDownDeleted, at, false, nil)
	for key, notice := range m.alertChannelStandDowns {
		if key.rule != rule.ID {
			continue
		}
		if notice.PagerDutyTargetSealed == nil {
			for _, channel := range m.notificationChannels[rule.AccountID] {
				if channel.ID == key.channel && channel.Kind == "pagerduty" {
					notice.PagerDutyTargetSealed = bytes.Clone(channel.TargetSealed)
					notice.PagerDutyRegion = channel.PagerDutyRegion
					break
				}
			}
		}
		if lease := m.alertChannelResolveRetries[key].LeaseUntil; lease.After(notice.nextAttemptAt) {
			notice.nextAttemptAt = lease
		}
		for _, fire := range m.alertDeferredFires {
			if fire.RuleID == rule.ID && fire.ChannelID == key.channel && fire.LeaseUntil.After(notice.nextAttemptAt) {
				notice.nextAttemptAt = fire.LeaseUntil
			}
		}
		m.alertChannelStandDowns[key] = notice
	}
}

func (m *MemStore) alertRuleEpisodeOpenLocked(ruleID string) bool {
	for _, ep := range m.alertEpisodes {
		if ep.RuleID == ruleID && ep.ResolvedAt == nil {
			return true
		}
	}
	return false
}

func (m *MemStore) DueAlertChannelStandDowns(_ context.Context, now time.Time, maxRows int) ([]AlertChannelStandDown, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	type due struct {
		AlertChannelStandDown
		next time.Time
	}
	var rows []due
	for _, s := range m.alertChannelStandDowns {
		if !s.nextAttemptAt.After(now) && !s.leasedUntil.After(now) && !m.alertFireLeasedLocked(s.RuleID, s.ChannelID, "", now) &&
			!m.alertChannelResolveRetries[alertChannelRetryKey{s.RuleID, s.ChannelID}].LeaseUntil.After(now) {
			rows = append(rows, due{s.AlertChannelStandDown, s.nextAttemptAt})
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if !rows[i].next.Equal(rows[j].next) {
			return rows[i].next.Before(rows[j].next)
		}
		if rows[i].RuleID != rows[j].RuleID {
			return rows[i].RuleID < rows[j].RuleID
		}
		return rows[i].ChannelID < rows[j].ChannelID
	})
	out := make([]AlertChannelStandDown, 0, min(len(rows), maxRows))
	for _, r := range rows[:min(len(rows), maxRows)] {
		out = append(out, r.AlertChannelStandDown)
	}
	return out, nil
}

func (m *MemStore) LeaseAlertChannelStandDown(_ context.Context, notice AlertChannelStandDown, now, until time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := alertChannelRetryKey{notice.RuleID, notice.ChannelID}
	s, ok := m.alertChannelStandDowns[key]
	if !ok || !s.QueuedAt.Equal(notice.QueuedAt) || s.nextAttemptAt.After(now) || s.leasedUntil.After(now) ||
		m.alertFireLeasedLocked(s.RuleID, s.ChannelID, "", now) || m.alertChannelResolveRetries[key].LeaseUntil.After(now) {
		return false, nil
	}
	s.leasedUntil = until
	m.alertChannelStandDowns[key] = s
	return true, nil
}

func (m *MemStore) FinishAlertChannelStandDown(_ context.Context, notice AlertChannelStandDown, lease, next time.Time, lastErr string, sentToPagerDuty bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := alertChannelRetryKey{notice.RuleID, notice.ChannelID}
	s, ok := m.alertChannelStandDowns[key]
	if !ok || !s.leasedUntil.Equal(lease) {
		return nil
	}
	if next.IsZero() {
		delete(m.alertChannelStandDowns, key)
		if sentToPagerDuty {
			episode := m.alertEpisodeForFireLocked(s.RuleID, s.QueuedAt)
			if i := slices.Index(episode.deliveredPagerDutyChannelIDs, s.ChannelID); i >= 0 {
				episode.deliveredPagerDutyChannelIDs = slices.Delete(episode.deliveredPagerDutyChannelIDs, i, i+1)
			}
			if episode.ID != "" {
				delete(episode.unsettledPagerDutyFires, s.ChannelID)
				m.putAlertEpisodeLocked(episode.ID, episode)
			}
		}
		return nil
	}
	s.Attempts++
	s.nextAttemptAt, s.leasedUntil, s.lastError = next, time.Time{}, truncateUTF8Bytes(lastErr, alertChannelRetryErrorMax)
	m.alertChannelStandDowns[key] = s
	return nil
}

func (m *MemStore) RecordAlertChannelStandDownAttempt(_ context.Context, ruleID, channelID string, next time.Time, lastErr string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := alertChannelRetryKey{ruleID, channelID}
	s, ok := m.alertChannelStandDowns[key]
	if !ok {
		return nil
	}
	s.Attempts++
	s.nextAttemptAt, s.lastError = next, truncateUTF8Bytes(lastErr, alertChannelRetryErrorMax)
	m.alertChannelStandDowns[key] = s
	return nil
}

func (m *MemStore) DeleteAlertChannelStandDown(_ context.Context, ruleID, channelID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.alertChannelStandDowns, alertChannelRetryKey{ruleID, channelID})
	return nil
}

func (m *MemStore) AlertChannelStandDownPending(_ context.Context, ruleID, channelID string, supersede bool) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := alertChannelRetryKey{ruleID, channelID}
	notice := m.alertChannelStandDowns[key]
	if notice.observationTransition || !notice.leasedUntil.IsZero() {
		return true, nil
	}
	if supersede {
		delete(m.alertChannelStandDowns, key)
	}
	return false, nil
}

func (m *MemStore) ListPagerDutyObservationStandDownChannels(_ context.Context, ruleID string) ([]NotificationChannel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pagerDutyObservationStandDownChannelsLocked(m.alertRules[ruleID]), nil
}

func (m *MemStore) pagerDutyObservationStandDownChannelsLocked(rule AlertRule) []NotificationChannel {
	var channels []NotificationChannel
	for _, ch := range m.notificationChannels[rule.AccountID] {
		notice := m.alertChannelStandDowns[alertChannelRetryKey{rule.ID, ch.ID}]
		if ch.Kind == "pagerduty" && notice.observationTransition {
			if notice.PagerDutyTargetSealed != nil {
				ch.TargetSealed = bytes.Clone(notice.PagerDutyTargetSealed)
				ch.PagerDutyRegion = notice.PagerDutyRegion
			}
			channels = append(channels, ch)
		}
	}
	return channels
}

func (m *MemStore) ClearAlertChannelStandDowns(_ context.Context, ruleID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.clearAlertChannelStandDownsLocked(func(k alertChannelRetryKey) bool {
		s := m.alertChannelStandDowns[k]
		return k.rule == ruleID && !s.observationTransition && s.leasedUntil.IsZero()
	})
	return nil
}

// clearAlertChannelStandDownsLocked drops the matching notices, as the
// channel and account foreign keys' ON DELETE CASCADE does.
func (m *MemStore) clearAlertChannelStandDownsLocked(match func(alertChannelRetryKey) bool) {
	for k := range m.alertChannelStandDowns {
		if match(k) {
			delete(m.alertChannelStandDowns, k)
		}
	}
}

func (m *MemStore) ListStrandedAlertRules(_ context.Context, maxRows int) ([]AlertRule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []AlertRule
	for _, r := range m.alertRules {
		if r.State == AlertStateOk {
			continue
		}
		if app, ok := m.apps[r.AppID]; !r.Enabled || ok && app.Status == AppDeleted {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.Before(out[j].UpdatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out[:min(len(out), maxRows)], nil
}

func (m *MemStore) AlertRuleEpisodeOpen(_ context.Context, ruleID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.alertRuleEpisodeOpenLocked(ruleID), nil
}

var (
	_ AlertChannelStandDownStore = (*PgStore)(nil)
	_ AlertChannelStandDownStore = (*MemStore)(nil)
)
