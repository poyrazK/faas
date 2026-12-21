package apidserver

import (
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) subscribeAppWebhookToRolloutOutcomes(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	if !supportsComparisonRolloutHistory(app) {
		api.WriteProblem(w, api.ErrValidation("select the production app for the comparison rollout"))
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil || id == uuid.Nil {
		api.WriteProblem(w, api.ErrAppWebhookInvalid("webhook ID must be a valid UUID"))
		return
	}
	store, ok := s.store.(state.RolloutOutcomeSubscriptionStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("Rollout outcome subscriptions are temporarily unavailable."))
		return
	}
	status, err := store.SubscribeAppWebhookToRolloutOutcomes(r.Context(), acct.ID, app.ID, id.String())
	if errors.Is(err, state.ErrNotFound) {
		s.notFound(w, "webhook not found")
		return
	}
	if err != nil {
		writeCustomerInternalProblem(w, r, s.log, "subscribe app webhook to rollout outcomes", "Gregale could not subscribe the app webhook.", "Retry in a moment.", err)
		return
	}
	switch status {
	case "disabled", "unsupported_format", "filter_full":
		api.WriteProblem(w, rolloutOutcomeSubscriptionConflict(status))
		return
	case "subscribed":
		s.audit.Emit(r.Context(), "app.webhook_updated", &acct.ID, map[string]any{
			"webhook_id": id.String(), "app_id": app.ID, "added_event": api.RolloutOutcomeRecordedWebhookEvent,
		})
	}
	writeJSON(w, http.StatusOK, api.RolloutOutcomeSubscription{
		App: app.Slug, AppID: app.ID, WebhookID: id.String(),
		Event: api.RolloutOutcomeRecordedWebhookEvent, Status: status,
	})
}

func rolloutOutcomeSubscriptionConflict(reason string) *api.Problem {
	details := map[string]string{
		"disabled":           "Enable the app webhook before subscribing it.",
		"unsupported_format": "Select a webhook that uses JSON or CloudEvents delivery.",
		"filter_full":        "Select a webhook with room for another event in its filter.",
	}
	return api.NewProblem(http.StatusConflict, api.CodeConflict, "App webhook cannot subscribe to rollout outcomes", details[reason])
}
