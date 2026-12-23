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

func (s *server) tenantConnectionRoute(serve func(*tenantconnections.Handler, http.ResponseWriter, *http.Request, state.Account)) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		if s.tenantConnections == nil {
			httpkit.NoSuchRoute(w)
			return
		}
		serve(s.tenantConnections, w, r, acct)
	}
}

// tenantConnectionPage serves a page to a customer's browser, which has no
// key. Each address gets a few links and sign-ins that are not valid.
func (s *server) tenantConnectionPage(serve func(*tenantconnections.Handler, http.ResponseWriter, *http.Request)) http.Handler {
	h := http.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.tenantConnections == nil {
			http.NotFound(w, r)
			return
		}
		serve(s.tenantConnections, w, r)
	}))
	h = middleware.RequestID(h)
	h = middleware.Recovery(s.log)(h)
	return middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{
		CountStatuses: []int{http.StatusTooManyRequests, http.StatusForbidden, http.StatusGone},
		Log:           s.log,
	}, s.connectPageLimiter)(h)
}
