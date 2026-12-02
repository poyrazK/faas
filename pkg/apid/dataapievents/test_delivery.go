package dataapievents

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// TestDeliveryStore loads a webhook and records its deliveries; state.Store
// implements it.
type TestDeliveryStore interface {
	AppWebhookByID(ctx context.Context, id string) (state.AppWebhook, error)
	RecordAppWebhookDelivery(ctx context.Context, in state.AppWebhookDelivery) (state.AppWebhookDelivery, error)
}

// TestDelivery is one request for a sample data_api.change delivery
// (ADR-20261130140000) to webhook HookID of App.
type TestDelivery struct {
	Account state.Account
	Limits  api.Limits
	App     state.App
	HookID  string
	Request api.DataAPIChangeWebhookTestRequest
	Now     time.Time
}

// QueueTestDelivery queues a signed sample change that matches the webhook's
// rule, retried like a real delivery, so an owner can check the receiver
// before data changes. It returns the delivery and its webhook, or the
// problem to answer.
func QueueTestDelivery(ctx context.Context, store TestDeliveryStore, log *slog.Logger, in TestDelivery) (state.AppWebhookDelivery, state.AppWebhook, *api.Problem) {
	notFound := api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "webhook not found")
	// A malformed id is not found; parsing first keeps the database from
	// answering it with an error that would read as an outage.
	if _, err := uuid.Parse(in.HookID); err != nil {
		return state.AppWebhookDelivery{}, state.AppWebhook{}, notFound
	}
	hook, err := store.AppWebhookByID(ctx, in.HookID)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		log.WarnContext(ctx, "load webhook for data change test", slog.String("err", err.Error()))
		return state.AppWebhookDelivery{}, state.AppWebhook{}, api.ErrCapacity("could not load the webhook")
	}
	if err != nil || hook.AppID != in.App.ID || hook.AccountID != in.Account.ID {
		return state.AppWebhookDelivery{}, state.AppWebhook{}, notFound
	}
	// A disabled webhook never sends, so a queued test would sit pending.
	if !hook.Enabled {
		return state.AppWebhookDelivery{}, hook, api.ErrAppWebhookInvalid("webhook is disabled; enable it to send a test delivery")
	}
	now := in.Now.UTC()
	payload, err := SamplePayload(hook, in.Request, uuid.NewString(), now)
	if err != nil {
		return state.AppWebhookDelivery{}, hook, api.ErrAppWebhookInvalid(err.Error())
	}
	delivery, err := store.RecordAppWebhookDelivery(ctx, state.AppWebhookDelivery{WebhookID: hook.ID, AppID: in.App.ID, AccountID: in.Account.ID,
		Event: state.AppWebhookEventDataAPIChange, Payload: payload, Status: state.AppWebhookDeliveryPending, NextAttemptAt: now, CreatedAt: now,
		AdmissionMaxPending: in.Limits.WebhookOutboxMaxPending, AdmissionMaxBacklogBytes: in.Limits.WebhookOutboxMaxBacklogBytes})
	var full *state.AppWebhookOutboxFullError
	if errors.As(err, &full) {
		return state.AppWebhookDelivery{}, hook, outboxFullProblem(full)
	}
	if err != nil {
		log.WarnContext(ctx, "enqueue data change test delivery", slog.String("err", err.Error()))
		return state.AppWebhookDelivery{}, hook, api.ErrCapacity("could not enqueue the test delivery")
	}
	return delivery, hook, nil
}

func outboxFullProblem(full *state.AppWebhookOutboxFullError) *api.Problem {
	which := api.WebhookBacklogCapCount
	if full.Bytes {
		which = api.WebhookBacklogCapBytes
	}
	return api.ErrWebhookOutboxFull(which, full.Limit, full.Observed)
}
