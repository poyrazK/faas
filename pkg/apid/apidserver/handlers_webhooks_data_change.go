package apidserver

import (
	"errors"
	"log/slog"
	"net/http"
	"slices"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/dataapievents"
	"github.com/onebox-faas/faas/pkg/state"
)

// appWebhookDataChangeProblem checks that data_change rules come with the
// data_api.change event and the event with rules (ADR-20261129210000).
func appWebhookDataChangeProblem(filter []string, dataChange *api.AppWebhookDataChange) *api.Problem {
	if slices.Contains(filter, api.DataAPIChangeWebhookEvent) != (dataChange != nil) {
		return api.ErrAppWebhookInvalid(api.ErrAppWebhookDataChangeCoupling.Error())
	}
	if dataChange != nil {
		if err := dataChange.Validate(); err != nil {
			return api.ErrAppWebhookInvalid(err.Error())
		}
	}
	return nil
}

// updatedAppWebhookDataChange resolves a PATCH's rules against the stored
// webhook: data_change replaces them, and an event filter without
// data_api.change clears them.
func updatedAppWebhookDataChange(existing state.AppWebhook, req api.UpdateAppWebhookRequest, params *state.UpdateAppWebhookParams) *api.Problem {
	filter, dataChange := existing.EventFilter, existing.DataChange
	if req.EventFilter != nil {
		filter = *req.EventFilter
		if !slices.Contains(filter, api.DataAPIChangeWebhookEvent) {
			dataChange = nil
		}
	}
	if req.DataChange != nil {
		dataChange = req.DataChange
	}
	if prob := appWebhookDataChangeProblem(filter, dataChange); prob != nil {
		return prob
	}
	params.DataChange = req.DataChange
	params.ClearDataChange = dataChange == nil && existing.DataChange != nil
	return nil
}

// testAppWebhookDataChange queues a sample data_api.change delivery to one
// webhook (ADR-20261130140000), signed and retried like a real one, so an
// owner can check the receiver before data changes.
func (s *server) testAppWebhookDataChange(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.DataAPIChangeWebhookTestRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.ErrAppWebhookInvalid(err.Error()))
		return
	}
	limits, ok := api.LimitsFor(acct.Plan)
	if !ok || limits.WebhookPerApp == 0 {
		api.WriteProblem(w, api.ErrPlanWebhooksNotAllowed(acct.Plan))
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	// A malformed id is not found; parsing first keeps the database from
	// answering it with an error that would read as an outage.
	if _, err := uuid.Parse(r.PathValue("id")); err != nil {
		s.notFound(w, "webhook not found")
		return
	}
	hook, err := s.store.AppWebhookByID(r.Context(), r.PathValue("id"))
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		s.log.WarnContext(r.Context(), "load webhook for data change test", slog.String("err", err.Error()))
		api.WriteProblem(w, api.ErrCapacity("could not load the webhook"))
		return
	}
	if err != nil || hook.AppID != app.ID || hook.AccountID != acct.ID {
		s.notFound(w, "webhook not found")
		return
	}
	// A disabled webhook never sends, so a queued test would sit pending.
	if !hook.Enabled {
		api.WriteProblem(w, api.ErrAppWebhookInvalid("webhook is disabled; enable it to send a test delivery"))
		return
	}
	id := uuid.NewString()
	now := timeNow().UTC()
	payload, err := dataapievents.SamplePayload(hook, req, id, now)
	if err != nil {
		api.WriteProblem(w, api.ErrAppWebhookInvalid(err.Error()))
		return
	}
	delivery, err := s.store.RecordAppWebhookDelivery(r.Context(), state.AppWebhookDelivery{WebhookID: hook.ID, AppID: app.ID, AccountID: acct.ID,
		Event: state.AppWebhookEventDataAPIChange, Payload: payload, Status: state.AppWebhookDeliveryPending, NextAttemptAt: now, CreatedAt: now,
		AdmissionMaxPending: limits.WebhookOutboxMaxPending, AdmissionMaxBacklogBytes: limits.WebhookOutboxMaxBacklogBytes})
	var full *state.AppWebhookOutboxFullError
	if errors.As(err, &full) {
		api.WriteProblem(w, appWebhookOutboxFullProblem(full))
		return
	}
	if err != nil {
		s.log.WarnContext(r.Context(), "enqueue data change test delivery", slog.String("err", err.Error()))
		api.WriteProblem(w, api.ErrCapacity("could not enqueue the test delivery"))
		return
	}
	writeJSON(w, http.StatusAccepted, api.DeliverAppEventResponse{ID: delivery.ID, WebhookID: hook.ID, Destination: api.RedactURLUserinfo(hook.TargetURL),
		Event: string(delivery.Event), Status: string(delivery.Status), StatusURL: "/v1/apps/" + app.Slug + "/webhooks/" + hook.ID + "/deliveries"})
}
