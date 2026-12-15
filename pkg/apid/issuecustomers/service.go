// Package issuecustomers serves the customers linked to an issue
// (ADR-20261209093623 slice 4): GET, POST and DELETE
// /v1/apps/{slug}/issues/{issue_id}/customers. When the issue resolves,
// the issue.resolved platform event carries the links, so a workflow can
// tell those customers it is fixed.
package issuecustomers

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// Host is what the service needs from apid (ADR-982).
type Host interface {
	// Store is the link store; false when the deployment's store has none.
	Store() (state.IssueCustomerLinkStore, bool)
	// ResolveRef finds the account's tenant by external ref.
	ResolveRef(ctx context.Context, accountID, ref string) (state.PlatformTenant, error)
	// IssueApp loads the path's app for an account whose plan has Issues
	// and platform tenants, writing the problem otherwise.
	IssueApp(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, bool)
	// WriteIssueError maps a store error to the Issues problem shapes.
	WriteIssueError(w http.ResponseWriter, err error)
	// Actor is the account that made the request: a team member acting on
	// a team account, otherwise the account itself.
	Actor(r *http.Request, acct state.Account) string
	Audit(ctx context.Context, action, accountID string, fields map[string]any)
	Log() *slog.Logger
}

// Service serves the issue customer endpoints.
type Service struct{ Host Host }

func (s Service) access(w http.ResponseWriter, r *http.Request, acct state.Account) (state.IssueCustomerLinkStore, state.App, bool) {
	app, ok := s.Host.IssueApp(w, r, acct)
	if !ok {
		return nil, app, false
	}
	store, ok := s.Host.Store()
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("issue customer links are unavailable"))
	}
	return store, app, ok
}

// List is GET /v1/apps/{slug}/issues/{issue_id}/customers.
func (s Service) List(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, app, ok := s.access(w, r, acct)
	if !ok {
		return
	}
	out, err := store.ListIssueCustomerLinks(r.Context(), acct.ID, app.ID, r.PathValue("issue_id"))
	if err != nil {
		s.Host.WriteIssueError(w, err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// Link is POST /v1/apps/{slug}/issues/{issue_id}/customers. Linking a
// linked customer again changes nothing.
func (s Service) Link(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, app, ok := s.access(w, r, acct)
	if !ok {
		return
	}
	var in api.LinkIssueCustomersRequest
	if err := httpkit.DecodeJSON(r, &in); err != nil {
		api.WriteProblem(w, api.ErrValidation("invalid request body"))
		return
	}
	if err := in.Validate(); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	ids := make([]string, 0, len(in.Customers))
	for _, name := range in.Customers {
		id, ok := s.resolve(w, r, acct, name)
		if !ok {
			return
		}
		ids = append(ids, id)
	}
	out, err := store.LinkIssueCustomers(r.Context(), acct.ID, app.ID, r.PathValue("issue_id"), s.Host.Actor(r, acct), ids, in.Affected)
	if errors.Is(err, state.ErrNotFound) && len(ids) > 0 {
		// The issue or a named customer is unknown; say which.
		if _, lerr := store.ListIssueCustomerLinks(r.Context(), acct.ID, app.ID, r.PathValue("issue_id")); lerr == nil {
			httpkit.NotFound(w, "a named customer is not one of the account's tenants")
			return
		}
	}
	if err != nil {
		s.Host.WriteIssueError(w, err)
		return
	}
	if out.Added > 0 {
		s.Host.Audit(r.Context(), "issue.customers_linked", acct.ID, map[string]any{
			"app_id": app.ID, "issue_id": out.IssueID, "added": out.Added, "affected": in.Affected})
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// Unlink is DELETE /v1/apps/{slug}/issues/{issue_id}/customers/{customer}.
func (s Service) Unlink(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, app, ok := s.access(w, r, acct)
	if !ok {
		return
	}
	name := r.PathValue("customer")
	if err := api.ValidateIssueCustomerName(name); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	id, ok := s.resolve(w, r, acct, name)
	if !ok {
		return
	}
	removed, err := store.UnlinkIssueCustomer(r.Context(), acct.ID, app.ID, r.PathValue("issue_id"), id)
	if err != nil {
		s.Host.WriteIssueError(w, err)
		return
	}
	if !removed {
		httpkit.NotFound(w, "that customer is not linked to the issue")
		return
	}
	s.Host.Audit(r.Context(), "issue.customer_unlinked", acct.ID, map[string]any{
		"app_id": app.ID, "issue_id": r.PathValue("issue_id"), "customer_id": id})
	w.WriteHeader(http.StatusNoContent)
}

// resolve turns a tenant UUID or "ref:<external_ref>" into a tenant UUID.
// A UUID is checked by the store, inside the link transaction.
func (s Service) resolve(w http.ResponseWriter, r *http.Request, acct state.Account, name string) (string, bool) {
	ref, isRef := strings.CutPrefix(name, api.IssueCustomerRefPrefix)
	if !isRef {
		return name, true
	}
	tenant, err := s.Host.ResolveRef(r.Context(), acct.ID, ref)
	if errors.Is(err, state.ErrNotFound) || (err == nil && tenant.AccountID != "" && tenant.AccountID != acct.ID) {
		httpkit.NotFound(w, "no customer has the reference "+ref)
		return "", false
	}
	if err != nil {
		s.Host.Log().Error("resolve issue customer ref", "account_id", acct.ID, "err", err)
		api.WriteProblem(w, api.ErrInternal("could not look up the customer"))
		return "", false
	}
	return tenant.ID, true
}
