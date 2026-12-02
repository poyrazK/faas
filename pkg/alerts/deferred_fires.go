package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/webhookout"
)

const (
	alertDeliveryWriteBudget = 5 * time.Second
	alertNotificationLease   = 2 * time.Minute
)

func (e *Evaluator) deferredFireRecipients(ctx context.Context, ruleID string, firedAt time.Time) (state.AlertDeferredRecipients, bool) {
	store, ok := e.store.(state.AlertDeferredFireStore)
	if !ok || firedAt.IsZero() {
		return state.AlertDeferredRecipients{}, true
	}
	held, err := store.AlertDeferredFireRecipients(ctx, ruleID, firedAt)
	if err != nil {
		e.log.Warn("alerts: read recipients waiting for a stand-down", "rule", ruleID, "err", err)
	}
	return held, err == nil
}

// dispatchClaimedAlertFire sends ready recipients under the leases reserved
// by the claim. The committed snapshot still owns these sends if an edit
// arrives after the claim. Its terminal events wait for the leases to settle.
func (e *Evaluator) dispatchClaimedAlertFire(ctx context.Context, rule state.AlertRule, recipients state.AlertFireRecipients, payload map[string]any, observed float64, now time.Time, stats *Stats) {
	store, ok := e.store.(state.AlertDeferredFireStore)
	if !ok {
		return
	}
	if len(recipients.Channels) > 0 && !channelsOff(ctx) {
		e.clearChannelResolves(ctx, rule.ID, now, true)
	}
	type channelOutcome struct {
		fire      state.AlertDeferredFire
		channel   state.NotificationChannel
		delivered bool
	}
	outcomes := make(chan channelOutcome, len(recipients.Ready))
	var sends sync.WaitGroup
	for _, fire := range recipients.Ready {
		fire.Observed, fire.FiredAt, fire.Status = observed, now, state.AlertDeliveryPending
		if fire.WebhookURL != "" {
			e.send(ctx, stats, func(stats *Stats) {
				e.sendLeasedAlertWebhook(ctx, ctx, store, rule, fire, payload, now, stats)
			})
			continue
		}
		for _, channel := range recipients.Channels {
			if fire.ChannelID == channel.ID {
				sends.Go(func() {
					delivered := e.sendAlertChannelTransport(ctx, rule, channel, fire, now)
					outcomes <- channelOutcome{fire, channel, delivered}
				})
				break
			}
		}
	}
	sends.Wait()
	close(outcomes)
	var channelDelivered bool
	for outcome := range outcomes {
		if channelDelivered {
			outcome.fire.Status = state.AlertDeliveryDelivered
		}
		if e.settleLeasedAlertChannel(ctx, store, rule, outcome.fire, outcome.channel, outcome.delivered, now, stats) {
			channelDelivered = true
		}
	}
}

func (e *Evaluator) dueDeferredAlertFires(ctx context.Context, now time.Time, ordinaryOnly bool) []state.AlertDeferredFire {
	store, ok := e.store.(state.AlertDeferredFireStore)
	if !ok {
		return nil
	}
	readCtx, cancel := context.WithTimeout(ctx, api.AlertObserveBudget)
	defer cancel()
	due, err := store.DueDeferredAlertFires(readCtx, now, api.AlertChannelResolveRetryBatch, ordinaryOnly)
	if err != nil {
		e.log.Warn("alerts: list deferred fires", "err", err)
		return nil
	}
	return due
}

func (e *Evaluator) deliverDeferredAlertFires(ctx context.Context, now time.Time, stats *Stats, due []state.AlertDeferredFire, overLimits map[string]bool) {
	store, ok := e.store.(state.AlertDeferredFireStore)
	if !ok || len(due) == 0 {
		return
	}
	batchCtx, cancel := context.WithTimeout(ctx, api.AlertWebhookBudget)
	defer cancel()
	pool := newWebhookPool()
	sendCtx := withWebhookPool(batchCtx, pool)
	settledChannels := make(map[string]bool)
	for _, fire := range due {
		if batchCtx.Err() != nil {
			break
		}
		rule, err := e.store.AlertRuleByID(batchCtx, fire.RuleID)
		if err != nil {
			if !errors.Is(err, state.ErrNotFound) {
				e.log.Warn("alerts: load rule for deferred fire", "rule", fire.RuleID, "err", err)
				e.retryDeferredFire(ctx, store, fire, now)
			}
			continue
		}
		if settledChannels[fire.DeliveryID] {
			fire.Status = state.AlertDeliveryDelivered
		}
		if !deferredFireCurrent(rule, fire, now) {
			e.finishDeferredFire(ctx, store, rule, fire, now, "the deferred fire was superseded or expired", nil, stats)
			continue
		}
		// Insufficient or unavailable telemetry leaves the live episode open.
		// Keep the original trigger until a check confirms it is still firing.
		if overLimits[rule.ID] || fire.Blocked || !fire.Ordinary && rule.State != state.AlertStateFiring {
			e.retryDeferredFire(ctx, store, fire, now)
			continue
		}
		if e.release != nil && (fire.Ordinary || api.IsAnomalyAlertComparison(string(rule.Comparison))) {
			if release := e.release(batchCtx, rule.AccountID); release != nil {
				if evaluate, _ := release(batchCtx, rule); !evaluate {
					e.retryDeferredFire(ctx, store, fire, now)
					continue
				}
			}
		}
		if fire.WebhookURL != "" {
			e.send(sendCtx, stats, func(stats *Stats) {
				if batchCtx.Err() == nil {
					e.deliverDeferredWebhookFire(ctx, batchCtx, store, rule, fire, now, stats)
				}
			})
			continue
		}
		if e.deliverDeferredChannelFire(ctx, batchCtx, store, rule, fire, now, stats) && fire.ChannelOnly {
			settledChannels[fire.DeliveryID] = true
		}
	}
	stats.add(pool.wait())
}

func deferredFireCurrent(rule state.AlertRule, fire state.AlertDeferredFire, now time.Time) bool {
	if fire.Superseded || !rule.Enabled || rule.ObserveOnly || rule.State == state.AlertStateOk ||
		!rule.LastFiredAt.Truncate(time.Microsecond).Equal(fire.FiredAt.Truncate(time.Microsecond)) ||
		now.Sub(fire.FiredAt) > api.AlertChannelResolveRetryWindow {
		return false
	}
	return fire.WebhookURL == "" || fire.Status == state.AlertDeliveryPending && rule.WebhookURL == fire.WebhookURL
}

func (e *Evaluator) deliverDeferredChannelFire(ctx, batchCtx context.Context, store state.AlertDeferredFireStore, rule state.AlertRule, fire state.AlertDeferredFire, now time.Time, stats *Stats) bool {
	bindings, ok := e.store.(state.AlertRuleChannelStore)
	if !ok || e.channels == nil {
		e.retryDeferredFire(ctx, store, fire, now)
		return false
	}
	channel, found, err := boundChannel(batchCtx, bindings, rule.ID, fire.ChannelID)
	if err != nil || batchCtx.Err() != nil {
		e.retryDeferredFire(ctx, store, fire, now)
		return false
	}
	if !found {
		e.finishDeferredFire(ctx, store, rule, fire, now, "the notification channel is no longer available for this rule", nil, stats)
		return false
	}
	if !e.channelsReleased(batchCtx, rule) || e.channelStandDownPending(batchCtx, rule.ID, fire.ChannelID, true) ||
		e.pagerDutyStandDownPending(batchCtx, rule.ID, channel) {
		e.retryDeferredFire(ctx, store, fire, now)
		return false
	}
	fire, started := e.leaseDeferredFire(ctx, batchCtx, store, fire)
	if !started {
		return false
	}
	if fire.Ordinary {
		e.clearChannelResolves(batchCtx, rule.ID, now, true)
	}
	sent := e.sendAlertChannelTransport(batchCtx, rule, channel, fire, now)
	delivered := e.settleLeasedAlertChannel(ctx, store, rule, fire, channel, sent, now, stats)
	if delivered {
		stats.ChannelFiresRetried++
	}
	return delivered
}

func (e *Evaluator) sendAlertChannelTransport(ctx context.Context, rule state.AlertRule, channel state.NotificationChannel, fire state.AlertDeferredFire, now time.Time) bool {
	ctx, cancel := e.leasedFireTransportContext(ctx, fire)
	defer cancel()
	if ctx.Err() != nil {
		return false
	}
	message := e.channelMessage(ctx, rule, alertchannels.EventFire, fire.Observed, fire.FiredAt)
	// Preserve the delivery identity when a restart follows a send.
	message.IdempotencyKey = fire.DeliveryID + ":" + fire.ChannelID
	_, delivered := e.sendToChannels(ctx, []state.NotificationChannel{channel}, message, now, func(ch state.NotificationChannel, errMsg string) {
		if errMsg != "" {
			e.auditChannelFailure(ctx, rule, ch, alertchannels.EventFire, errMsg)
		}
	})
	return delivered != 0
}

func (e *Evaluator) settleLeasedAlertChannel(ctx context.Context, store state.AlertDeferredFireStore, rule state.AlertRule, fire state.AlertDeferredFire, channel state.NotificationChannel, delivered bool, now time.Time, stats *Stats) bool {
	if !delivered {
		e.retryDeferredFire(ctx, store, fire, now)
		return false
	}
	if fire.ChannelOnly && fire.Status == state.AlertDeliveryPending {
		writeCtx, cancel := context.WithTimeout(ctx, alertDeliveryWriteBudget)
		err := e.recordResult(writeCtx, rule, fire.DeliveryID, fire.Observed,
			webhookout.Result{Attempts: 1, StatusCode: http.StatusOK}, now, stats)
		cancel()
		if err != nil {
			return false
		}
	}
	e.finishDeferredFire(ctx, store, rule, fire, now, "", &channel, stats)
	return true
}

func (e *Evaluator) deliverDeferredWebhookFire(ctx, batchCtx context.Context, store state.AlertDeferredFireStore, rule state.AlertRule, fire state.AlertDeferredFire, now time.Time, stats *Stats) {
	var payload map[string]any
	if err := json.Unmarshal(fire.Payload, &payload); err != nil {
		e.finishDeferredFire(ctx, store, rule, fire, now, "the deferred webhook payload is invalid", nil, stats)
		return
	}
	fire, started := e.leaseDeferredFire(ctx, batchCtx, store, fire)
	if !started {
		return
	}
	e.sendLeasedAlertWebhook(ctx, batchCtx, store, rule, fire, payload, now, stats)
}

func (e *Evaluator) sendLeasedAlertWebhook(ctx, batchCtx context.Context, store state.AlertDeferredFireStore, rule state.AlertRule, fire state.AlertDeferredFire, payload map[string]any, now time.Time, stats *Stats) {
	sendCtx, cancel := e.leasedFireTransportContext(batchCtx, fire)
	defer cancel()
	if sendCtx.Err() == nil && e.sendAlertWebhook(ctx, sendCtx, rule, fire.DeliveryID, fire.Observed, payload, now, stats) {
		e.finishDeferredFire(ctx, store, rule, fire, now, "", nil, stats)
		return
	}
	e.retryDeferredFire(ctx, store, fire, now)
}

// A reserved fire can wait for a transport slot. Leave time to settle its
// result and let the durable queue retry if the reservation has run out.
func (e *Evaluator) leasedFireTransportContext(ctx context.Context, fire state.AlertDeferredFire) (context.Context, context.CancelFunc) {
	remaining := fire.LeaseUntil.Sub(e.now()) - alertDeliveryWriteBudget
	return context.WithTimeout(ctx, remaining)
}

// Use the transport clock even when this account waited in the tick queue.
func (e *Evaluator) leaseDeferredFire(ctx, batchCtx context.Context, store state.AlertDeferredFireStore, fire state.AlertDeferredFire) (state.AlertDeferredFire, bool) {
	now := e.now()
	until := now.Add(alertNotificationLease)
	started, err := store.StartDeferredAlertFire(batchCtx, fire.ID, now, until)
	if err != nil {
		e.log.Warn("alerts: lease pending fire", "rule", fire.RuleID, "err", err)
		e.retryDeferredFire(ctx, store, fire, now)
	}
	if started {
		fire.LeaseUntil = until
	}
	return fire, started
}

func (e *Evaluator) retryDeferredFire(ctx context.Context, store state.AlertDeferredFireStore, fire state.AlertDeferredFire, now time.Time) {
	writeCtx, cancel := context.WithTimeout(ctx, alertDeliveryWriteBudget)
	defer cancel()
	if err := store.RetryDeferredAlertFire(writeCtx, fire.ID, now, fire.LeaseUntil, now.Add(fireRetryBackoff(1))); err != nil {
		e.log.Warn("alerts: reschedule deferred fire", "rule", fire.RuleID, "err", err)
	}
}

func (e *Evaluator) finishDeferredFire(ctx context.Context, store state.AlertDeferredFireStore, rule state.AlertRule, fire state.AlertDeferredFire, now time.Time, failure string, deliveredTo *state.NotificationChannel, stats *Stats) {
	writeCtx, cancel := context.WithTimeout(ctx, alertDeliveryWriteBudget)
	defer cancel()
	failed, err := store.FinishDeferredAlertFire(writeCtx, fire.ID, now, fire.LeaseUntil, failure, deliveredTo)
	if err != nil {
		e.log.Warn("alerts: finish deferred fire", "rule", fire.RuleID, "err", err)
		return
	}
	if failed {
		stats.Failed++
		if e.ops != nil {
			e.ops.AlertDeliveryAttemptsTotal(AlertOutcomeFailed)()
		}
		e.auditDeliveryResult(writeCtx, rule, fire.DeliveryID, fire.Observed, webhookout.Result{}, state.AlertDeliveryFailed)
	}
}
