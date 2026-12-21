// adr: 20261218082208
package secretsync

import (
	"errors"
	"io"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apid/secretgroups"
	core "github.com/onebox-faas/faas/pkg/secretsync"
	"github.com/onebox-faas/faas/pkg/state"
)

// maxWebhookBodyBytes caps a provider webhook body. Doppler's change
// notifications are small; the body is only signed, never read for values.
const maxWebhookBodyBytes = 64 << 10

// issueWebhook generates and stores a fresh signing secret for a Doppler
// sync and returns the webhook to configure. The secret is never returned
// again.
func (s Service) issueWebhook(r *http.Request, sync state.SecretSync) (*api.SecretSyncWebhook, error) {
	secret, err := core.NewWebhookSecret()
	if err != nil {
		return nil, err
	}
	sealed, err := s.Host.SealWebhookSecret(sync.AccountID, secret)
	if err != nil {
		return nil, err
	}
	if err := s.Host.Store().SetSecretSyncWebhookSecret(r.Context(), sync.AccountID, sync.ID, sealed); err != nil {
		return nil, err
	}
	return &api.SecretSyncWebhook{URL: s.Host.WebhookURL(sync.ID), Secret: secret}, nil
}

// RotateWebhook replaces a Doppler sync's webhook signing secret; the old
// secret stops verifying at once. It answers the webhook to configure.
func (s Service) RotateWebhook(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sync, ok := s.load(w, r, acct)
	if !ok {
		return
	}
	if sync.Provider != state.SecretSyncProviderDoppler {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeSecretSyncWebhookUnsupported, "No webhook for this provider",
			"only Doppler calls a webhook on change; this sync runs on its schedule, or now with `gregale env sync run`"))
		return
	}
	webhook, err := s.issueWebhook(r, sync)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not save the webhook secret"))
		return
	}
	s.Host.Audit(r.Context(), "secret.sync.webhook_rotated", &acct.ID, map[string]any{"sync_id": sync.ID, "actor_account_id": secretgroups.ActorID(r, acct)})
	s.writeSyncWith(w, r, http.StatusOK, acct.ID, sync.ID, nil, webhook)
}

// Webhook serves the provider's unauthenticated change notification
// (ADR-20261218082208 §2). A request signed with the sync's secret only
// marks the sync due; the next tick reads the source through the API. An
// unknown sync and a bad signature answer alike, so the route does not
// reveal which syncs exist.
func (s Service) Webhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBodyBytes))
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusRequestEntityTooLarge, api.CodeValidation, "Webhook too large", "the webhook body is over 64 KiB"))
		return
	}
	sync, err := s.Host.Store().GetSecretSyncByID(r.Context(), r.PathValue("id"))
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.ErrCapacity("could not read the secret sync"))
		return
	}
	if err != nil || sync.Provider != state.SecretSyncProviderDoppler || len(sync.WebhookSecretSealed) == 0 || !s.verified(sync, body, r) {
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized, "Webhook not verified",
			"the signature did not match a secret sync's webhook secret"))
		return
	}
	if err := s.Host.Store().MarkSecretSyncDue(r.Context(), sync.AccountID, sync.ID); err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not mark the sync due"))
		return
	}
	httpkit.WriteJSON(w, http.StatusAccepted, map[string]string{"status": "due"})
}

func (s Service) verified(sync state.SecretSync, body []byte, r *http.Request) bool {
	secret, err := s.Host.OpenWebhookSecret(sync.AccountID, sync.WebhookSecretSealed)
	return err == nil && core.VerifyDopplerSignature(secret, body, r.Header.Get("X-Doppler-Signature"))
}
