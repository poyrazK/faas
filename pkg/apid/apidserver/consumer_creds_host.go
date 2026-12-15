package apidserver

import (
	"context"
	"net/http"

	"github.com/onebox-faas/faas/pkg/apid/consumercreds"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// consumerCredsHost adapts *server to consumercreds.Host (ADR-982,
// ADR-20261206150000).
type consumerCredsHost struct{ s *server }

var _ consumercreds.Host = consumerCredsHost{}

func (h consumerCredsHost) Store() state.Store { return h.s.store }

func (h consumerCredsHost) AppRoute(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, bool) {
	return h.s.consumerApp(w, r, acct)
}

func (h consumerCredsHost) Released(acct state.Account) bool {
	return h.s.platformFlagFor(platformflags.MCPConsumerCredentials, platformflags.Subject{AccountID: acct.ID, Plan: string(acct.Plan)})
}

func (h consumerCredsHost) PublicOrigin() string { return "https://" + h.s.platformHost() }

func (h consumerCredsHost) ClientIP(r *http.Request) string { return middleware.ClientIP(r) }

func (h consumerCredsHost) Audit(ctx context.Context, event, accountID string, fields map[string]any) {
	h.s.audit.Emit(ctx, event, &accountID, fields)
}
