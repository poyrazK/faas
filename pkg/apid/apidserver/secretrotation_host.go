package apidserver

import (
	"context"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/secretrotation"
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
	mux.HandleFunc("GET /v1/apps/{slug}/secrets/rotation", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(
		func(w http.ResponseWriter, r *http.Request, acct state.Account) {
			if app, ok := s.loadApp(w, r, acct, r.PathValue("slug")); ok {
				svc.AppReport(w, r, app)
			}
		}))))
}
