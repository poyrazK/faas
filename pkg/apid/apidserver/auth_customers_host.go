package apidserver

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/onebox-faas/faas/pkg/apid/authcustomers"
	"github.com/onebox-faas/faas/pkg/state"
)

// authCustomersHost adapts *server to authcustomers.Host (ADR-982,
// ADR-20261209093623 slice 2).
type authCustomersHost struct{ s *server }

var _ authcustomers.Host = authCustomersHost{}

func (h authCustomersHost) Store() (state.AuthCustomerStore, bool) {
	store, ok := h.s.store.(state.AuthCustomerStore)
	return store, ok
}

func (h authCustomersHost) Log() *slog.Logger { return h.s.log }

func (h authCustomersHost) TenantsAllowed(w http.ResponseWriter, acct state.Account) bool {
	_, ok := h.s.platformTenantStore(w, acct)
	return ok
}

func (h authCustomersHost) LoadApp(w http.ResponseWriter, r *http.Request, acct state.Account, slug string) (state.App, bool) {
	return h.s.loadApp(w, r, acct, slug)
}

func (h authCustomersHost) Audit(ctx context.Context, action, accountID string, fields map[string]any) {
	h.s.audit.Emit(ctx, action, &accountID, fields)
}
