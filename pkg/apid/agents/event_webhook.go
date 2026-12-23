package agents

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Domain-separate sender keys from signed callback tokens. The URL contains
// only a random resource ID. Neither signing material nor a callback URL is
// stored with the webhook or passed through the model.
func (s *CallbackSigner) webhookKey(id string) string {
	mac := hmac.New(sha256.New, s.key)
	mac.Write([]byte("gregale agent event webhook v1\x00" + id))
	return tokenEncoding.EncodeToString(mac.Sum(nil))
}

func (h *Handler) activeWebhook(ctx context.Context, id string) (agentstore.EventWebhook, CallbackToken, *api.Problem) {
	if !h.callbacksConfigured() || h.EventSubscriptions == nil || !eventUUID(id) {
		return agentstore.EventWebhook{}, CallbackToken{}, errCallbackGone
	}
	hook, err := h.EventSubscriptions.EventWebhook(ctx, id)
	var grant CallbackToken
	if errors.Is(err, agentstore.ErrNotFound) {
		return hook, grant, errCallbackGone
	}
	if err != nil {
		return hook, grant, api.ErrCapacity("webhook storage unavailable")
	}
	if !h.now().Before(hook.ExpiresAt) {
		return hook, grant, errCallbackGone
	}
	o := hook.Owner
	grant = CallbackToken{AccountID: o.AccountID, EndpointID: o.EndpointID, ThreadID: o.ThreadID, IssuedAt: hook.IssuedAt,
		IssuerOrgID: o.IssuerOrg, IssuerAccountID: o.IssuerAccount, IssuerOrgVersion: o.IssuerRevision, Kinds: []string{api.AgentCallbackKindEvent}}
	live, err := h.threadReceives(ctx, grant)
	if err != nil {
		return hook, grant, api.ErrCapacity("could not verify webhook owner")
	}
	if !live {
		return hook, grant, errCallbackGone
	}
	return hook, grant, nil
}

// WebhookKey is an authenticated setup operation, deliberately outside RAP.
func (h *Handler) WebhookKey(w http.ResponseWriter, r *http.Request, caller CallbackCaller) {
	w.Header().Set("Cache-Control", "no-store")
	hook, grant, problem := h.activeWebhook(r.Context(), r.PathValue("id"))
	if problem == nil {
		_, problem = caller.endpoint(r.Context(), h.Inbox, grant.EndpointID)
	}
	if problem == nil {
		problem = h.admit(r.Context(), grant)
	}
	if problem != nil {
		writeCallbackProblem(w, r, problem)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, map[string]string{"webhook_id": hook.ID, "signing_key": h.Callbacks.webhookKey(hook.ID)})
}

// ReceiveWebhook authenticates the exact body before looking up a thread.
// Web Watch signs X-Watch-Signature. External producers use X-Webhook-Signature.
func (h *Handler) ReceiveWebhook(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !h.callbacksConfigured() || h.EventSubscriptions == nil || !eventUUID(id) {
		http.NotFound(w, r)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, api.AgentEventBodyMaxBytes))
	if err != nil {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	mac := hmac.New(sha256.New, []byte(h.Callbacks.webhookKey(id)))
	mac.Write(raw)
	signature := []byte("sha256=" + hex.EncodeToString(mac.Sum(nil)))
	source := "external"
	header := "X-Webhook-Signature"
	if r.Header.Get("X-Watch-Signature") != "" {
		source, header = "web-watch", "X-Watch-Signature"
	}
	if !hmac.Equal(signature, []byte(r.Header.Get(header))) {
		http.NotFound(w, r)
		return
	}
	hook, grant, problem := h.activeWebhook(r.Context(), id)
	if problem == nil && hook.Source != source {
		problem = errCallbackGone
	}
	if problem == nil {
		problem = h.admit(r.Context(), grant)
	}
	if problem == nil {
		problem = h.acceptEvent(r.Context(), hook, grant, raw)
	}
	if problem != nil {
		writeCallbackProblem(w, r, problem)
		return
	}
	// The sender learns nothing about a thread's current filters.
	w.WriteHeader(http.StatusAccepted)
}

func parseWebhookEvent(source string, raw []byte, now time.Time) (agentstore.WebhookEvent, []byte, *api.Problem) {
	var event agentstore.WebhookEvent
	invalid := api.ErrValidation("expected a fresh signed event with id, type and occurred_at")
	if !json.Valid(raw) || !eventArgs(raw, &event) || !ValidCallbackID(event.ID, 128) || !ValidCallbackID(event.Type, 64) ||
		event.OccurredAt.After(now.Add(time.Minute)) || !event.OccurredAt.After(now.Add(-api.AgentEventHistorySeconds*time.Second)) {
		return event, nil, invalid
	}
	if source == "web-watch" {
		if event.Type != "watch.changed" || !eventUUID(event.ID) || !eventUUID(event.WatchID) || len(event.Data) > 0 {
			return event, nil, invalid
		}
	} else if event.WatchID != "" || event.Type == "watch.changed" || len(event.Data) > api.AgentEventDataMaxBytes {
		return event, nil, invalid
	}
	body, err := json.Marshal(event)
	if err != nil || len(body) > api.AgentEventBodyMaxBytes {
		return event, nil, invalid
	}
	return event, body, nil
}

func (h *Handler) acceptEvent(ctx context.Context, hook agentstore.EventWebhook, grant CallbackToken, raw []byte) *api.Problem {
	now := h.now()
	event, body, problem := parseWebhookEvent(hook.Source, raw, now)
	if problem != nil {
		return problem
	}
	sub, err := h.EventSubscriptions.ReserveWebhookEvent(ctx, hook, event, body, now)
	var limit *agentstore.LimitError
	switch {
	case errors.Is(err, agentstore.ErrEventConflict):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Event ID reused", "a retry must carry the original event")
	case errors.As(err, &limit):
		return api.NewProblem(http.StatusTooManyRequests, api.CodeAgentLimit, "Webhook receipt limit", limit.Error())
	case err != nil:
		return api.ErrCapacity("could not persist the event")
	case sub.ID == "":
		return nil
	}
	if problem = h.publishSubscriptionEvent(ctx, grant, sub.ID, sub.ToolCallID, event.ID, body); problem != nil {
		return problem
	}
	if err = h.EventSubscriptions.MarkWebhookDelivered(ctx, hook.ID, event.ID, h.now()); err != nil {
		return api.ErrCapacity("retry the same event to confirm inbox delivery")
	}
	return nil
}
