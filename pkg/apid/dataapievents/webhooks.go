package dataapievents

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Webhooks lists an app's webhooks and enqueues their deliveries;
// state.Store implements it.
type Webhooks interface {
	ListAppWebhooksForApp(ctx context.Context, appID string) ([]state.AppWebhook, error)
	RecordAppWebhookDelivery(ctx context.Context, in state.AppWebhookDelivery) (state.AppWebhookDelivery, error)
}

// changeHooks are the app's enabled webhooks that select data_api.change
// with rules (ADR-20261129210000).
type changeHooks struct {
	acct  state.Account
	appID string
	hooks []state.AppWebhook
	err   error
}

func (h Handler) changeHooks(ctx context.Context, acct state.Account, appID string) changeHooks {
	out := changeHooks{acct: acct, appID: appID}
	if h.Webhooks == nil {
		return out
	}
	// Without the list nobody can tell whether the app has a data-change
	// webhook, so a failure stays retryable rather than risk losing
	// deliveries; republished events dedupe by key. One retry keeps a brief
	// blip from stalling every app's publishing.
	all, err := h.Webhooks.ListAppWebhooksForApp(ctx, appID)
	if err != nil && ctx.Err() == nil {
		all, err = h.Webhooks.ListAppWebhooksForApp(ctx, appID)
	}
	if err != nil {
		out.err = err
		return out
	}
	for _, hook := range all {
		if hook.Enabled && hook.DataChange != nil && slices.Contains(hook.EventFilter, api.DataAPIChangeWebhookEvent) {
			out.hooks = append(out.hooks, hook)
		}
	}
	return out
}

// enqueue records one delivery per matching webhook for a published change.
// The change event's ID makes each enqueue idempotent, so the runtime's
// retry of an event whose enqueue failed records only what is missing.
//
// A full outbox skips that webhook's delivery instead of failing: the backlog
// can last as long as a receiver is down, and a retryable rejection would
// hold every later change of the app, for every consumer, behind it. The
// skip is logged and counted. A republished (duplicate) change skips
// webhooks created after it happened, so a new subscription does not receive
// an old change as if it were new.
func (c changeHooks) enqueue(ctx context.Context, h Handler, event api.DataAPIChangeEvent, duplicate bool) error {
	if c.err != nil {
		return c.err
	}
	if len(c.hooks) == 0 {
		return nil
	}
	var data api.DataAPIChangeData
	_ = json.Unmarshal(event.Data, &data) // a non-object carries no changed columns or rows
	var payload []byte
	limits, _ := api.LimitsFor(c.acct.Plan)
	for _, hook := range c.hooks {
		if !hook.DataChange.Matches(event.Type, data) || (duplicate && event.Time != nil && hook.CreatedAt.After(*event.Time)) {
			continue
		}
		if payload == nil {
			p := api.DataAPIChangeWebhookPayload{ID: event.ID, Type: event.Type, Data: event.Data}
			if event.Time != nil {
				p.Time = event.Time.UTC().Format(time.RFC3339Nano)
			}
			var err error
			if payload, err = json.Marshal(p); err != nil {
				return err
			}
		}
		now := h.now().UTC()
		_, err := h.Webhooks.RecordAppWebhookDelivery(ctx, state.AppWebhookDelivery{
			WebhookID: hook.ID, AppID: c.appID, AccountID: c.acct.ID,
			Event: state.AppWebhookEventDataAPIChange, Payload: payload,
			Status: state.AppWebhookDeliveryPending, NextAttemptAt: now, CreatedAt: now,
			SourceEventID: event.ID,
			// ADR-20261101093517: the account's undelivered backlog is capped.
			AdmissionMaxPending:      limits.WebhookOutboxMaxPending,
			AdmissionMaxBacklogBytes: limits.WebhookOutboxMaxBacklogBytes,
		})
		var full *state.AppWebhookOutboxFullError
		if errors.As(err, &full) {
			h.Metrics.droppedDelivery("outbox_full")
			h.log().WarnContext(ctx, "data change webhook delivery dropped: outbox full",
				slog.String("account_id", c.acct.ID), slog.String("app_id", c.appID), slog.String("webhook_id", hook.ID),
				slog.String("event_id", event.ID), slog.Int64("limit", full.Limit), slog.Int64("observed", full.Observed))
			continue
		}
		if err != nil && !errors.Is(err, state.ErrAppWebhookDeliveryRecorded) {
			return err
		}
	}
	return nil
}

// webhookRetryable is the result for a published event whose webhook
// deliveries could not all be recorded for a passing reason (the store or
// the webhook list): the runtime retries it, and the event republishes as a
// duplicate while the missing deliveries are added.
func webhookRetryable(error) api.PublishEventBatchResult {
	return api.PublishEventBatchResult{Status: "rejected", Retryable: true, Problem: api.ErrCapacity("could not enqueue the change's webhook deliveries")}
}
