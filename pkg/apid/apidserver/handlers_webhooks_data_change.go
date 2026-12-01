package apidserver

import (
	"errors"
	"io"
	"net/http"
	"slices"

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
// webhook (ADR-20261130140000); dataapievents.QueueTestDelivery owns it.
func (s *server) testAppWebhookDataChange(w http.ResponseWriter, r *http.Request, acct state.Account) {
	// The body is optional: table and op default to the webhook's first rule.
	var req api.DataAPIChangeWebhookTestRequest
	if err := decodeJSON(r, &req); err != nil && !errors.Is(err, io.EOF) {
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
	delivery, hook, prob := dataapievents.QueueTestDelivery(r.Context(), s.store, s.log, dataapievents.TestDelivery{
		Account: acct, Limits: limits, App: app, HookID: r.PathValue("id"), Request: req, Now: timeNow()})
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	writeJSON(w, http.StatusAccepted, api.DeliverAppEventResponse{ID: delivery.ID, WebhookID: hook.ID, Destination: api.RedactURLUserinfo(hook.TargetURL),
		Event: string(delivery.Event), Status: string(delivery.Status), StatusURL: "/v1/apps/" + app.Slug + "/webhooks/" + hook.ID + "/deliveries"})
}
