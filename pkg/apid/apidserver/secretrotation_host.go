package apidserver

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/mailoutbox"
	"github.com/onebox-faas/faas/pkg/apid/secretrotation"
	"github.com/onebox-faas/faas/pkg/internalmail"
	"github.com/onebox-faas/faas/pkg/state"
)

// secretRotationHost adapts *server to secretrotation.Host
// (ADR-20261205144951), reading server fields at call time.
type secretRotationHost struct{ s *server }

var _ secretrotation.Host = secretRotationHost{}

func (h secretRotationHost) Store() state.Store { return h.s.store }

func (h secretRotationHost) EmitAudit(ctx context.Context, kind string, accountID *string, data map[string]any) {
	h.s.audit.Emit(ctx, kind, accountID, data)
}

// registerSecretRotationRoutes mounts the personal and organization rotation
// policy routes. They share the secret groups' owner resolution: a member who
// may manage the organization's secret groups may set its rotation policies.
func (s *server) registerSecretRotationRoutes(mux *http.ServeMux) {
	svc := secretrotation.Service{Host: secretRotationHost{s}}
	read := func(h accountHandler) http.HandlerFunc {
		return s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.secretGroupAccess(h))))
	}
	write := func(h accountHandler) http.HandlerFunc {
		return s.authLimited(s.requireMFA(s.requireScope(api.ScopesSecretsWriteSurface...)(s.secretGroupAccess(h))))
	}
	mux.HandleFunc("GET /v1/secret-rotation-policies", read(svc.List))
	mux.HandleFunc("PUT /v1/secret-rotation-policies", write(svc.Set))
	mux.HandleFunc("DELETE /v1/secret-rotation-policies", write(svc.Delete))
	mux.HandleFunc("GET /v1/orgs/{organization}/secret-rotation-policies", read(svc.List))
	mux.HandleFunc("PUT /v1/orgs/{organization}/secret-rotation-policies", write(svc.Set))
	mux.HandleFunc("DELETE /v1/orgs/{organization}/secret-rotation-policies", write(svc.Delete))
	mux.HandleFunc("GET /v1/secrets/rotation", read(svc.Report))
	mux.HandleFunc("GET /v1/orgs/{organization}/secrets/rotation", read(svc.Report))
	onApp := func(scopes []string, h func(http.ResponseWriter, *http.Request, state.App)) http.HandlerFunc {
		return s.authLimited(s.requireMFA(s.requireScope(scopes...)(func(w http.ResponseWriter, r *http.Request, acct state.Account) {
			if app, ok := s.loadApp(w, r, acct, r.PathValue("slug")); ok {
				h(w, r, app)
			}
		})))
	}
	mux.HandleFunc("GET /v1/apps/{slug}/secrets/rotation", onApp(api.ScopesReadSurface, svc.AppReport))
	mux.HandleFunc("PUT /v1/apps/{slug}/secrets/{key}/rotation", onApp(api.ScopesSecretsWriteSurface, svc.AppSet))
	mux.HandleFunc("DELETE /v1/apps/{slug}/secrets/{key}/rotation", onApp(api.ScopesSecretsWriteSurface, svc.AppDelete))
}

// secretRotationDigestInterval is how often the weekly digest sweep looks
// for owners it has not mailed this week (ADR-20261205144951 §5).
const secretRotationDigestInterval = time.Hour

// runSecretRotationDigest runs the weekly digest sweep while the
// secret_rotation_digest_enabled runtime flag is on.
func (s *server) runSecretRotationDigest(ctx context.Context) {
	if s.store == nil {
		return
	}
	digest := &secretrotation.Digest{Store: s.store, Log: s.log, Notify: s.noticeSecretRotationDue,
		Enabled: func() bool { return s.runtimeBool(runtimeConfigSecretRotationDigest, false) }}
	digest.Run(ctx, secretRotationDigestInterval)
}

// noticeSecretRotationDue queues one recipient's digest in the internal mail
// outbox when it is on, and otherwise mails it through the platform mailer
// (amendment 2026-12-10, account_digest_mail.go).
func (s *server) noticeSecretRotationDue(ctx context.Context, recipient string, notice secretrotation.DigestNotice) error {
	if s.deletionMailOutbox != nil {
		err := s.deletionMailOutbox.NoticeSecretRotationDue(ctx, recipient, mailoutbox.SecretRotationDueNotice{
			OwnerAccountID: notice.OwnerAccountID, WeekStart: notice.WeekStart, Digest: notice.Digest, RecordedAt: notice.RecordedAt})
		if !errors.Is(err, internalmail.ErrDisabled) {
			return err
		}
	}
	return s.mailSecretRotationDigest(ctx, recipient, notice)
}
