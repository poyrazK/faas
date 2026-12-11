package apidserver

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/issuecustomers"
	"github.com/onebox-faas/faas/pkg/state"
)

// issueCustomersHost adapts *server to issuecustomers.Host (ADR-982,
// ADR-20261209093623 slice 4).
type issueCustomersHost struct{ s *server }

var _ issuecustomers.Host = issueCustomersHost{}

func (h issueCustomersHost) Store() (state.IssueCustomerLinkStore, bool) {
	store, ok := h.s.store.(state.IssueCustomerLinkStore)
	return store, ok
}

func (h issueCustomersHost) ResolveRef(ctx context.Context, accountID, ref string) (state.PlatformTenant, error) {
	resolver, ok := h.s.store.(state.PlatformTenantExternalRefResolver)
	if !ok {
		return state.PlatformTenant{}, state.ErrNotFound
	}
	return resolver.ResolvePlatformTenantExternalRef(ctx, accountID, ref)
}

func (h issueCustomersHost) IssueApp(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, bool) {
	if _, ok := h.s.platformTenantStore(w, acct); !ok {
		return state.App{}, false
	}
	app, ok := h.s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return app, false
	}
	if _, ok := h.s.issueStore(w, acct); !ok {
		return app, false
	}
	return app, true
}

func (h issueCustomersHost) WriteIssueError(w http.ResponseWriter, err error) {
	writeIssueError(w, err)
}

func (h issueCustomersHost) Actor(r *http.Request, acct state.Account) string {
	return actorAccount(r, acct).ID
}

func (h issueCustomersHost) Audit(ctx context.Context, action, accountID string, fields map[string]any) {
	h.s.audit.Emit(ctx, action, &accountID, fields)
}

func (h issueCustomersHost) Log() *slog.Logger { return h.s.log }

func (s *server) registerIssueCustomerRoutes(mux *http.ServeMux) {
	svc := issuecustomers.Service{Host: issueCustomersHost{s}}
	mux.HandleFunc("GET /v1/apps/{slug}/issues/{issue_id}/customers", s.authLimited(s.requireScope(api.ScopesReadSurface...)(svc.List)))
	mux.HandleFunc("POST /v1/apps/{slug}/issues/{issue_id}/customers", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(svc.Link)))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/issues/{issue_id}/customers/{customer}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(svc.Unlink))))
}
