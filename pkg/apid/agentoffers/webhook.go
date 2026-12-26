package agentoffers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// The receiver a customer sets itself (ADR-20261222164500 amendment 9). It is
// a platform-tenant webhook its seller sees and can delete. Its secret is
// made here and shown once.

const webhookSecretPrefix = "whsec_"

func webhookJSON(hook state.CustomerAgentWebhook) api.CustomerAgentWebhook {
	return api.CustomerAgentWebhook{URL: hook.URL, Events: hook.Events, CreatedAt: hook.CreatedAt}
}

// webhooks is the tenant's receiver store; on false it has written the
// problem.
func (s *Service) webhooks(w http.ResponseWriter, r *http.Request, acct state.Account) (customer, state.CustomerAgentWebhookStore, bool) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return c, nil, false
	}
	store := s.Host.Webhooks()
	if store == nil {
		api.WriteProblem(w, api.ErrCapacity("webhooks are unavailable on this control-plane host"))
	}
	return c, store, store != nil
}

func (c customer) webhookFailed(ctx context.Context, operation string, err error) {
	switch {
	case errors.Is(err, state.ErrNotFound):
		api.WriteProblem(c.w, api.NewProblem(http.StatusNotFound, api.CodeAgentWebhookNotFound, "No webhook", "you set no webhook"))
	case errors.Is(err, state.ErrConflict):
		api.WriteProblem(c.w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Address in use", "another webhook about you already goes to this address"))
	default:
		c.fail(ctx, operation, err)
	}
}

// GetSelfWebhook handles GET /v1/platform-tenant-self/agent-webhook.
func (s *Service) GetSelfWebhook(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, store, ok := s.webhooks(w, r, acct)
	if !ok {
		return
	}
	hook, err := store.CustomerAgentWebhook(r.Context(), acct.ID, c.tenantID)
	if err != nil {
		c.webhookFailed(r.Context(), "customer_agent_webhook.get", err)
		return
	}
	c.write(http.StatusOK, webhookJSON(hook))
}

// PutSelfWebhook handles PUT /v1/platform-tenant-self/agent-webhook.
func (s *Service) PutSelfWebhook(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, store, ok := s.webhooks(w, r, acct)
	if !ok {
		return
	}
	var body api.PutCustomerAgentWebhookRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	events, prob := webhookEvents(body.Events)
	if prob == nil {
		prob = s.Host.CheckWebhookURL(r.Context(), body.URL)
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	secret := webhookSecretPrefix + pageSecret()
	sealed, prob := s.Host.SealWebhookSecret(secret)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	hook, err := store.PutCustomerAgentWebhook(r.Context(), acct.ID, c.tenantID, state.CustomerAgentWebhook{URL: body.URL, Events: events}, sealed)
	if err != nil {
		c.webhookFailed(r.Context(), "customer_agent_webhook.put", err)
		return
	}
	s.Host.Audit(r.Context(), "agent_webhook.saved", acct.ID, map[string]any{"webhook_id": hook.ID, "tenant_id": c.tenantID,
		"target_url": api.RedactURLUserinfo(hook.URL), "events": hook.Events, "by": "tenant"})
	out := webhookJSON(hook)
	out.Secret = secret
	c.write(http.StatusOK, out)
}

func webhookEvents(events []string) ([]string, *api.Problem) {
	if len(events) == 0 {
		return api.CustomerAgentWebhookEvents, nil
	}
	out := slices.Compact(slices.Sorted(slices.Values(events)))
	for _, event := range out {
		if !slices.Contains(api.CustomerAgentWebhookEvents, event) {
			return nil, api.ErrValidation(fmt.Sprintf("events may hold %s", strings.Join(api.CustomerAgentWebhookEvents, ", ")))
		}
	}
	return out, nil
}

// DeleteSelfWebhook handles DELETE /v1/platform-tenant-self/agent-webhook.
func (s *Service) DeleteSelfWebhook(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, store, ok := s.webhooks(w, r, acct)
	if !ok {
		return
	}
	if err := store.DeleteCustomerAgentWebhook(r.Context(), acct.ID, c.tenantID); err != nil {
		c.webhookFailed(r.Context(), "customer_agent_webhook.delete", err)
		return
	}
	s.Host.Audit(r.Context(), "agent_webhook.deleted", acct.ID, map[string]any{"tenant_id": c.tenantID, "by": "tenant"})
	w.WriteHeader(http.StatusNoContent)
}
