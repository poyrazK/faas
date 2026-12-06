package apidserver

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/apid/product"
	"github.com/onebox-faas/faas/pkg/mail"
	"github.com/onebox-faas/faas/pkg/productemail"
)

// Product email has a separate default-off switch. It never inherits the
// platform's log/noop transport or its nested retry/suppression wrappers.
func (s *server) configureProductEmail(getenv func(string) string) error {
	p := &s.productControl
	p.EmailWebhookSecret = getenv("FAAS_PRODUCT_CONTROL_EMAIL_WEBHOOK_SECRET")
	if p.Enabled && !product.ValidEmailWebhookSecret(p.EmailWebhookSecret) {
		return errors.New("invalid Product Control email webhook signing secret")
	}
	p.EmailTransport = nil
	// Grants, recipient evidence and unsubscribe tokens are account values
	// (ADR 20261022111812): sealed to the account recipients, opened with
	// the account identity first.
	p.EmailReady = func() bool {
		_, err := productEmailRecipients()
		return err == nil && len(accountIdentitiesWith(productEmailIdentities())) > 0
	}
	p.EmailSeal = func(id, token string) ([]byte, error) {
		recipients, err := productEmailRecipients()
		if err != nil {
			return nil, errors.New("product email encryption unavailable")
		}
		return productemail.SealTo(recipients, id, token)
	}
	p.EmailOpen = func(id string, sealed []byte) (string, error) {
		return productemail.Open(accountIdentitiesWith(productEmailIdentities()), id, sealed)
	}
	p.EmailOrigin = "https://" + s.platformHost()
	mode := getenv("FAAS_PRODUCT_CONTROL_EMAIL_MODE")
	if !p.Enabled || mode == "" || mode == "disabled" {
		return nil
	}
	var err error
	switch mode {
	case "local":
		p.EmailTransport, err = productemail.NewLocal(getenv("FAAS_PRODUCT_CONTROL_EMAIL_SINK_DIR"))
	case "resend":
		if getenv("FAAS_PRODUCT_CONTROL_EMAIL_SEND_ENABLED") != "1" {
			return errors.New("product email resend requires FAAS_PRODUCT_CONTROL_EMAIL_SEND_ENABLED=1")
		}
		// The shared adapter logs recipient addresses on success. This private
		// stream uses delivery metadata in its ledger instead of address logs.
		p.EmailTransport, err = productemail.NewResend(mail.ResendConfig{APIKey: getenv("FAAS_MAIL_RESEND_API_KEY"), From: getenv("FAAS_MAIL_FROM"), Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	default:
		return errors.New("product email mode must be disabled, local, or resend")
	}
	if err != nil {
		return err
	}
	if platform := strings.TrimSpace(s.platformHost()); platform == "" || platform == domainUnset {
		return errors.New("product email requires the API domain")
	}
	return nil
}

// productEmailRecipients returns who product email values are sealed to:
// apid's own identity's recipient until the account domain is staged, then
// the domain and that recipient, then the domain alone.
func productEmailRecipients() ([]*agekey.Recipient, error) {
	var legacy *agekey.Recipient
	if mfaIdentity != nil {
		if id := mfaIdentity(); id != nil {
			legacy = id.Recipient()
		}
	}
	return accountRecipients(legacy)
}

func productEmailIdentities() []*agekey.Identity {
	if mfaIdentities != nil {
		if ids := mfaIdentities(); len(ids) > 0 {
			return ids
		}
	}
	if mfaIdentity != nil {
		if id := mfaIdentity(); id != nil {
			return []*agekey.Identity{id}
		}
	}
	return nil
}
func (s *server) runProductEmail(ctx context.Context) {
	s.productControl.RunEmail(ctx, func(error) { s.log.Warn("product.email.cycle_failed") })
}
