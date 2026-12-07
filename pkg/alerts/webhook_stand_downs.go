package alerts

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// startWebhookStandDowns snapshots existing terminal events before this tick
// can claim any fires. Transport runs alongside the account evaluations.
func (e *Evaluator) startWebhookStandDowns(ctx context.Context, now time.Time) <-chan Stats {
	result := make(chan Stats, 1)
	store, ok := e.store.(state.AlertWebhookStandDownStore)
	if !ok {
		result <- Stats{}
		return result
	}
	readCtx, cancel := context.WithTimeout(ctx, api.AlertObserveBudget)
	due, err := store.DueAlertWebhookStandDowns(readCtx, now, api.AlertChannelResolveRetryBatch)
	cancel()
	if err != nil {
		e.log.Warn("alerts: list webhook stand-downs", "err", err)
	}
	if len(due) == 0 || err != nil {
		result <- Stats{}
		return result
	}
	go func(ctx context.Context) {
		result <- e.deliverWebhookStandDowns(ctx, store, due)
	}(ctx)
	return result
}

func (e *Evaluator) deliverWebhookStandDowns(ctx context.Context, store state.AlertWebhookStandDownStore, due []state.AlertWebhookStandDown) Stats {
	batchCtx, cancel := context.WithTimeout(ctx, api.AlertWebhookBudget)
	defer cancel()
	var stats Stats
	pool := newWebhookPool()
	sendCtx := withWebhookPool(batchCtx, pool)
	for _, notice := range due {
		if batchCtx.Err() != nil {
			break
		}
		e.send(sendCtx, &stats, func(stats *Stats) {
			e.sendWebhookStandDown(ctx, batchCtx, store, notice, stats)
		})
	}
	stats.add(pool.wait())
	return stats
}

func (e *Evaluator) sendWebhookStandDown(ctx, sendCtx context.Context, store state.AlertWebhookStandDownStore, notice state.AlertWebhookStandDown, stats *Stats) {
	if sendCtx.Err() != nil {
		return
	}
	sentAt := e.now()
	until := sentAt.Add(alertNotificationLease)
	attemptCtx, cancelAttempt := context.WithTimeout(sendCtx, api.AlertWebhookBudget)
	defer cancelAttempt()
	secret, won, err := store.LeaseAlertWebhookStandDown(attemptCtx, notice.ID, sentAt, until)
	if err != nil {
		e.log.Warn("alerts: lease webhook recovery notice", "rule", notice.Rule.ID, "err", err)
	}
	if !won {
		return
	}
	// Rotation can finish between scanning the queue and claiming a notice.
	notice.Rule.WebhookSecretSealed = secret
	reason := notice.Reason
	if reason == "" && notice.Observed == nil {
		reason = state.StandDownDisabled
	}
	var next time.Time
	var sent bool
	// A nil secret from a successful lease means this receiver did not
	// accept a fire for the episode. Settle the notice without sending.
	if secret != nil {
		if sentAt.Sub(notice.QueuedAt) > api.AlertChannelResolveRetryWindow {
			e.log.Warn("alerts: gave up on a webhook recovery notice", "rule", notice.Rule.ID, "attempts", notice.Attempts)
		} else {
			sent = e.sendResolve(attemptCtx, notice.Rule, notice.Observed, reason, notice.ID, notice.QueuedAt, sentAt, stats)
			if !sent {
				next = sentAt.Add(resolveRetryBackoff(notice.Attempts + 1))
			}
		}
	}
	writeCtx, cancel := context.WithTimeout(ctx, alertDeliveryWriteBudget)
	defer cancel()
	if err := store.FinishAlertWebhookStandDown(writeCtx, notice.ID, until, next, sent); err != nil {
		e.log.Warn("alerts: finish webhook recovery notice", "rule", notice.Rule.ID, "err", err)
	}
}
