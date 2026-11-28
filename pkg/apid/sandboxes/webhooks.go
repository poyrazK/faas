package sandboxes

// A session's own webhook (ADR-20261129090000): POST /v1/sandboxes takes
// webhook {url, events, secret}; the session's lifecycle events are posted
// to it, signed and retried as account webhooks are. Its URL passes the
// same checks as an account webhook's, and a secret the request leaves out
// is generated and shown once, in the create response.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// WebhookStore reads a session's own webhook.
type WebhookStore interface {
	SandboxWebhook(ctx context.Context, accountID, id string) (agentstore.SandboxWebhook, error)
}

// Webhooks checks a session webhook's URL (the account webhook checks:
// scheme, length, no credentials, and the egress guard) and seals its
// secret. Nil on the handler makes webhook sandbox_unsupported.
type Webhooks struct {
	CheckTarget func(ctx context.Context, url string) *api.Problem
	SealSecret  func(plaintext string) ([]byte, *api.Problem)
}

// generatedWebhookSecretBytes is the entropy of a generated secret.
const generatedWebhookSecretBytes = 32

// webhook validates req and adds it to the admission. It returns the view
// the create response shows, with a generated secret.
func (h *Handler) webhook(ctx context.Context, req *api.SandboxWebhookRequest, a *agentstore.SandboxAdmission) (*api.SandboxWebhookView, *api.Problem) {
	if req == nil {
		return nil, nil
	}
	if h.Webhooks == nil {
		return nil, api.ErrSandboxUnsupported("webhook", "session webhooks are not available on this platform yet; use an account webhook")
	}
	events, prob := sandboxWebhookEvents(req.Events)
	if prob != nil {
		return nil, prob
	}
	if prob := h.Webhooks.CheckTarget(ctx, req.URL); prob != nil {
		return nil, prob
	}
	secret, generated := req.Secret, false
	if secret == "" {
		raw := make([]byte, generatedWebhookSecretBytes)
		if _, err := rand.Read(raw); err != nil {
			return nil, api.ErrInternal("generate the webhook secret")
		}
		secret, generated = "whsec_"+hex.EncodeToString(raw), true
	}
	sealed, prob := h.Webhooks.SealSecret(secret)
	if prob != nil {
		return nil, prob
	}
	a.Webhook = &agentstore.SandboxWebhook{URL: req.URL, Events: events, SecretSealed: sealed}
	view := &api.SandboxWebhookView{URL: req.URL, Events: events}
	if generated {
		view.Secret = secret
	}
	return view, nil
}

// sandboxWebhookEvents is a request's event filter: every sandbox event
// when empty, else distinct sandbox events.
func sandboxWebhookEvents(events []string) ([]string, *api.Problem) {
	if len(events) == 0 {
		return slices.Clone(api.AllowedSandboxWebhookEvents), nil
	}
	seen := make(map[string]bool, len(events))
	for _, e := range events {
		if !slices.Contains(api.AllowedSandboxWebhookEvents, e) {
			return nil, api.ErrValidation(fmt.Sprintf("webhook.events: %q is not a sandbox event; allowed: %v", e, api.AllowedSandboxWebhookEvents))
		}
		if seen[e] {
			return nil, api.ErrValidation(fmt.Sprintf("webhook.events: %q is listed twice", e))
		}
		seen[e] = true
	}
	return events, nil
}

// webhookView reads a session's own webhook for its view, without the
// secret; nil when it has none or it cannot be read now.
func (h *Handler) webhookView(ctx context.Context, accountID, id string) *api.SandboxWebhookView {
	store, ok := h.Store.(WebhookStore)
	if !ok {
		return nil
	}
	hook, err := store.SandboxWebhook(ctx, accountID, id)
	if err != nil {
		if !errors.Is(err, agentstore.ErrNotFound) && h.Log != nil {
			h.Log.Warn("sandboxes: read session webhook failed", "sandbox_id", id, "err", err)
		}
		return nil
	}
	return &api.SandboxWebhookView{URL: hook.URL, Events: hook.Events}
}
