package alerts

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// An alert episode can end without its rule recovering (ADR-20261104142830):
// the rule is disabled, its plan, flags or account stop covering it, its app
// is deleted, or the rule itself is deleted. Each of those used to leave the
// PagerDuty incident the fire opened, and the Slack thread, without a
// recovery notice. The evaluator now stands such a rule down: it queues a
// notice for every channel the episode notified, sends the webhook's
// alert.resolved when the rule asks for one, and turns the rule ok. A
// deleted rule's notices are queued by a trigger, since the evaluator never
// sees it again. Queued notices are delivered and retried like a recovery
// notice, for up to AlertChannelResolveRetryWindow.

// standDownNotes explain, per reason, why a notice arrives without the
// metric recovering.
var standDownNotes = map[string]string{
	state.StandDownDisabled:     "Live notifications for this rule were disabled.",
	state.StandDownNotReleased:  "The account's plan or features no longer cover this rule, so Gregale stopped evaluating it.",
	state.StandDownAppDeleted:   "The app was deleted, so Gregale stopped evaluating this rule.",
	state.StandDownDeleted:      "The rule was deleted.",
	state.StandDownRouteChanged: "This destination was removed from the rule.",
}

// standDown ends a not-ok rule the evaluator no longer evaluates. The
// notices are queued before the rule turns ok, so a failure in between
// leaves the rule stranded and the next tick tries again.
func (e *Evaluator) standDown(ctx context.Context, rule state.AlertRule, reason string, now time.Time, stats *Stats) {
	// MCP readiness rules run their own incident lifecycle and notices.
	if rule.ObserveOnly || rule.State == state.AlertStateOk || string(rule.Metric) == api.MetricMCPReadinessUnhealthy {
		return
	}
	if api.IsAnomalyAlertComparison(string(rule.Comparison)) {
		store, ok := e.store.(state.AlertAnomalyRecoveryStore)
		if !ok {
			e.log.Warn("alerts: anomaly stand-down store unavailable", "rule", rule.ID)
			return
		}
		ended, notice, err := store.StandDownAlertAnomaly(ctx, rule, reason, now)
		if err != nil {
			e.log.Warn("alerts: stand down anomaly rule", "rule", rule.ID, "err", err)
			return
		}
		if ended {
			e.recordStandDown(ctx, rule, reason, stats)
		}
		if notice != nil {
			if webhooks, ok := e.store.(state.AlertWebhookStandDownStore); ok {
				e.send(ctx, stats, func(stats *Stats) {
					e.sendWebhookStandDown(ctx, ctx, webhooks, *notice, stats)
				})
			}
		}
		return
	}
	wasFiring := e.episodeWasFiring(ctx, rule)
	e.clearChannelFires(rule.ID)
	if store, ok := e.store.(state.AlertChannelStandDownStore); ok {
		if _, err := store.QueueAlertChannelStandDowns(ctx, rule.ID, reason, now); err != nil {
			e.log.Warn("alerts: queue channel stand-downs", "rule", rule.ID, "err", err)
			return
		}
	}
	changed, err := e.store.SetAlertRuleState(ctx, rule.ID, state.AlertStateOk, now)
	if err != nil {
		e.log.Warn("alerts: stand down rule", "rule", rule.ID, "err", err)
		return
	}
	if !changed || !wasFiring {
		return
	}
	e.recordStandDown(ctx, rule, reason, stats)
	if rule.NotifyResolved && rule.WebhookURL != "" {
		if held, ok := e.deferredFireRecipients(ctx, rule.ID, rule.LastFiredAt); ok && held.WebhookURL != rule.WebhookURL {
			e.deliverResolve(ctx, rule, nil, reason, now, stats)
		}
	}
}

func (e *Evaluator) recordStandDown(ctx context.Context, rule state.AlertRule, reason string, stats *Stats) {
	stats.StoodDown++
	if e.audit != nil {
		e.audit.Emit(ctx, "alert.resolved", &rule.AccountID, map[string]any{
			"rule_id": rule.ID, "rule": rule.Name, "reason": reason,
		})
	}
}

// episodeWasFiring reports whether a not-ok rule has an open episode: it
// turned firing and has not been ok since, whatever degraded or unknown
// reads came after. Only an episode's end is announced as a recovery.
func (e *Evaluator) episodeWasFiring(ctx context.Context, rule state.AlertRule) bool {
	switch rule.State {
	case state.AlertStateFiring:
		return true
	case state.AlertStateOk:
		return false
	}
	store, ok := e.store.(state.AlertChannelStandDownStore)
	if !ok {
		return false
	}
	open, err := store.AlertRuleEpisodeOpen(ctx, rule.ID)
	if err != nil {
		e.log.Warn("alerts: read open episode", "rule", rule.ID, "err", err)
		return false
	}
	return open
}

// standDownStranded stands down the not-ok rules RunOnce did not list:
// disabled ones and those of deleted apps.
func (e *Evaluator) standDownStranded(ctx context.Context, now time.Time, stats *Stats) {
	store, ok := e.store.(state.AlertChannelStandDownStore)
	if !ok {
		return
	}
	rules, err := store.ListStrandedAlertRules(ctx, api.AlertChannelResolveRetryBatch)
	if err != nil {
		e.log.Warn("alerts: list stranded rules", "err", err)
		return
	}
	for _, rule := range rules {
		if ctx.Err() != nil {
			return
		}
		reason := state.StandDownAppDeleted
		if !rule.Enabled {
			reason = state.StandDownDisabled
		}
		e.standDown(ctx, rule, reason, now, stats)
	}
}

// RunChannelRecoveries drains terminal notices independently of the meter's
// evaluation schedule. Each queue gets its own bounded time to make progress.
func (e *Evaluator) RunChannelRecoveries(ctx context.Context) (stats Stats) {
	retryCtx, cancel := context.WithTimeout(ctx, channelSendBudget)
	stats.ChannelResolvesRetried, stats.ChannelResolvesAbandoned = e.retryChannelResolves(retryCtx, e.now())
	cancel()
	standDownCtx, cancel := context.WithTimeout(ctx, channelSendBudget)
	defer cancel()
	stats.ChannelStandDownsDelivered, stats.ChannelStandDownsAbandoned = e.deliverChannelStandDowns(standDownCtx, e.now())
	return stats
}

const channelStandDownWorkers = 8

func (e *Evaluator) deliverChannelStandDowns(ctx context.Context, now time.Time) (delivered, abandoned int) {
	store, ok := e.store.(state.AlertChannelStandDownStore)
	chans, ok2 := e.store.(state.NotificationChannelStore)
	if !ok || !ok2 || e.channels == nil {
		return 0, 0
	}
	due, err := store.DueAlertChannelStandDowns(ctx, now, api.AlertChannelResolveRetryBatch)
	if err != nil {
		e.log.Warn("alerts: list channel stand-downs", "err", err)
		return 0, 0
	}
	ids := e.unsealIdentities()
	type outcome struct{ delivered, abandoned bool }
	outcomes := make([]outcome, len(due))
	workers := make(chan struct{}, channelStandDownWorkers)
	var wg sync.WaitGroup
feed:
	for i, notice := range due {
		select {
		case <-ctx.Done():
			break feed
		case workers <- struct{}{}:
		}
		wg.Go(func() {
			defer func() { <-workers }()
			outcomes[i].delivered, outcomes[i].abandoned = e.sendChannelStandDown(ctx, store, chans, ids, notice)
		})
	}
	wg.Wait()
	for _, result := range outcomes {
		if result.delivered {
			delivered++
		}
		if result.abandoned {
			abandoned++
		}
	}
	return delivered, abandoned
}

func (e *Evaluator) sendChannelStandDown(ctx context.Context, store state.AlertChannelStandDownStore, chans state.NotificationChannelStore, ids []*agekey.Identity, s state.AlertChannelStandDown) (delivered, abandoned bool) {
	if ctx.Err() != nil {
		return false, false
	}
	sentAt := e.now()
	lease := sentAt.Add(alertNotificationLease)
	leased, err := store.LeaseAlertChannelStandDown(ctx, s, sentAt, lease)
	if err != nil {
		e.log.Warn("alerts: lease channel stand-down", "rule", s.RuleID, "channel", s.ChannelID, "err", err)
	}
	if !leased {
		return false, false
	}
	if sentAt.Sub(s.QueuedAt) > api.AlertChannelResolveRetryWindow {
		e.abandonStandDown(ctx, store, s, lease)
		return false, true
	}
	ch, err := chans.GetNotificationChannel(ctx, s.AccountID, s.ChannelID)
	if errors.Is(err, state.ErrNotFound) {
		e.finishStandDown(ctx, store, s, lease, time.Time{}, "", false)
		return false, false
	}
	next := sentAt.Add(resolveRetryBackoff(s.Attempts + 1))
	if err != nil {
		e.log.Warn("alerts: read channel for a stand-down", "channel", s.ChannelID, "err", err)
		e.finishStandDown(ctx, store, s, lease, next, err.Error(), false)
		return false, false
	}
	destination := ch
	if s.PagerDutyTargetSealed != nil {
		destination.TargetSealed = s.PagerDutyTargetSealed
		destination.PagerDutyRegion = s.PagerDutyRegion
	}
	errMsg := ""
	if target, ok := openTarget(ids, destination); !ok {
		errMsg = "could not open the channel destination; recreate the channel"
	} else if err := e.channels.Send(ctx, target, e.standDownMessage(ctx, s, sentAt)); err != nil {
		errMsg = err.Error()
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), alertDeliveryWriteBudget)
	defer cancel()
	if errMsg == "" {
		e.recordChannel(writeCtx, ch, sentAt, "", ChannelOutcomeDelivered)
		e.finishStandDown(ctx, store, s, lease, time.Time{}, "", ch.Kind == alertchannels.KindPagerDuty)
		return true, false
	}
	e.recordChannel(writeCtx, ch, sentAt, errMsg, ChannelOutcomeFailed)
	e.auditChannelFailure(writeCtx, state.AlertRule{ID: s.RuleID, AccountID: s.AccountID}, ch, alertchannels.EventResolve, errMsg)
	e.finishStandDown(ctx, store, s, lease, next, errMsg, false)
	return false, false
}

func (e *Evaluator) standDownMessage(ctx context.Context, s state.AlertChannelStandDown, now time.Time) alertchannels.Message {
	msg := alertchannels.Message{
		Event: alertchannels.EventResolve, RuleName: s.RuleName, Metric: s.RuleMetric,
		Summary: standDownNotes[s.Reason], OccurredAt: now, DedupKey: s.RuleID,
		// One notice per rule, channel and queueing, however often a failed
		// attempt is retried.
		IdempotencyKey: s.RuleID + ":" + s.ChannelID + ":stand-down:" + s.QueuedAt.UTC().Format(time.RFC3339Nano),
	}
	if msg.AppSlug = e.appSlug(ctx, s.AppID); msg.AppSlug != "" && e.dashboardBaseURL != "" && s.Reason != state.StandDownAppDeleted {
		msg.DashboardURL = e.dashboardBaseURL + "/dashboard/apps/" + msg.AppSlug
	}
	return msg
}

func (e *Evaluator) finishStandDown(ctx context.Context, store state.AlertChannelStandDownStore, s state.AlertChannelStandDown, lease, next time.Time, outcome string, sentToPagerDuty bool) {
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), alertDeliveryWriteBudget)
	defer cancel()
	if err := store.FinishAlertChannelStandDown(writeCtx, s, lease, next, outcome, sentToPagerDuty); err != nil {
		e.log.Warn("alerts: finish channel stand-down", "rule", s.RuleID, "channel", s.ChannelID, "err", err)
	}
}

func (e *Evaluator) abandonStandDown(ctx context.Context, store state.AlertChannelStandDownStore, s state.AlertChannelStandDown, lease time.Time) {
	e.finishStandDown(ctx, store, s, lease, time.Time{}, "", false)
	e.log.Warn("alerts: gave up on a channel recovery notice", "rule", s.RuleID, "channel", s.ChannelID, "attempts", s.Attempts, "reason", s.Reason)
	if e.audit != nil {
		e.audit.Emit(ctx, "notification_channel.resolve_abandoned", &s.AccountID, map[string]any{
			"channel_id": s.ChannelID, "rule_id": s.RuleID, "attempts": s.Attempts, "reason": s.Reason,
		})
	}
}

// channelStandDownPending holds a new notification while the recipient still
// owes an earlier episode a terminal event from entering Observe only.
func (e *Evaluator) channelStandDownPending(ctx context.Context, ruleID, channelID string, fire bool) bool {
	store, ok := e.store.(state.AlertChannelStandDownStore)
	if !ok {
		return false
	}
	pending, err := store.AlertChannelStandDownPending(ctx, ruleID, channelID, fire)
	if err != nil {
		e.log.Warn("alerts: check channel stand-down", "rule", ruleID, "channel", channelID, "err", err)
		return true
	}
	return pending
}

// pagerDutyStandDownPending uses the remote destination, since different
// Gregale channel rows can share a PagerDuty routing key and incident key.
func (e *Evaluator) pagerDutyStandDownPending(ctx context.Context, ruleID string, ch state.NotificationChannel) bool {
	store, ok := e.store.(state.AlertChannelStandDownStore)
	if !ok || ch.Kind != alertchannels.KindPagerDuty {
		return false
	}
	channels, err := store.ListPagerDutyObservationStandDownChannels(ctx, ruleID)
	if err != nil {
		e.log.Warn("alerts: check PagerDuty stand-down destinations", "rule", ruleID, "err", err)
		return true
	}
	if len(channels) == 0 {
		return false
	}

	ids := e.unsealIdentities()
	target, ok := openTarget(ids, ch)
	if !ok {
		return true
	}
	for _, earlier := range channels {
		if earlier.PagerDutyRegion != target.Region {
			continue
		}
		previous, opened := openTarget(ids, earlier)
		if !opened || previous.RoutingKey == target.RoutingKey {
			return true
		}
	}
	return false
}
