package apidserver

import (
	"context"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apid/tenantconnections"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	tenantconnectionstore "github.com/onebox-faas/faas/pkg/state/tenantconnections"
)

// configureTenantConnections wires ADR-20261027090017's OAuth clients and
// sign-in. apid seals to outboundd's recipients and opens neither.
func (s *server) configureTenantConnections(pool *pgxpool.Pool) {
	if pool == nil {
		return
	}
	s.tenantConnections = &tenantconnections.Handler{
		Store: tenantconnectionstore.New(pool), Origin: s.agentAPI.CallbackBaseURL, Recipients: outboundCredentialRecipients, Log: s.log,
		Audit: func(ctx context.Context, action, accountID string, fields map[string]any) {
			s.audit.Emit(ctx, action, &accountID, fields)
		},
	}
}

type tenantConnectionHandler = func(*tenantconnections.Handler, http.ResponseWriter, *http.Request, state.Account)

func (s *server) tenantConnectionsOn() bool {
	return s.tenantConnections != nil && s.agentAPI != nil && s.agentAPI.ConnectionsEnabled
}

func (s *server) tenantConnectionRoute(serve tenantConnectionHandler) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		if !s.tenantConnectionsOn() {
			httpkit.NoSuchRoute(w)
			return
		}
		serve(s.tenantConnections, w, r, acct)
	}
}

// tenantConnectionEndRoute serves what a seller needs to end a customer's
// connection. It works while connections are switched off: the access still
// exists at the provider.
func (s *server) tenantConnectionEndRoute(serve tenantConnectionHandler) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		if s.tenantConnections == nil {
			httpkit.NoSuchRoute(w)
			return
		}
		serve(s.tenantConnections, w, r, acct)
	}
}

// tenantConnectionPage serves a page to a customer's browser, which has no
// key. The pages answer 410 to a well-formed link or answer that matches no
// sign-in, and only those count toward limiter.
func (s *server) tenantConnectionPage(limiter *middleware.Limiter, serve func(*tenantconnections.Handler, http.ResponseWriter, *http.Request)) http.Handler {
	h := http.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.tenantConnectionsOn() {
			http.NotFound(w, r)
			return
		}
		serve(s.tenantConnections, w, r)
	}))
	h = middleware.RequestID(h)
	h = middleware.Recovery(s.log)(h)
	return middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{
		CountStatuses: []int{http.StatusGone},
		OnLimited:     tenantconnections.TooMany,
		Log:           s.log,
	}, limiter)(h)
}
