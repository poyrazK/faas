// Package authcustomers makes a Gregale Auth app's organizations the
// account's platform tenants (ADR-20261209093623 slice 2). The owner links
// the app; its auth.organization.* events then create, adopt or suspend
// tenants whose external reference is the organization's ID.
package authcustomers

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// Host is what the service needs from apid.
type Host interface {
	// Store is the link store; false when the deployment's store has none.
	Store() (state.AuthCustomerStore, bool)
	// TenantsAllowed writes the problem and reports false when the
	// account's plan has no platform tenants.
	TenantsAllowed(w http.ResponseWriter, acct state.Account) bool
	LoadApp(w http.ResponseWriter, r *http.Request, acct state.Account, slug string) (state.App, bool)
	Audit(ctx context.Context, action string, accountID string, fields map[string]any)
	Log() *slog.Logger
}

// Service serves the link endpoints and applies organization events.
type Service struct{ Host Host }

func (s Service) store(w http.ResponseWriter) (state.AuthCustomerStore, bool) {
	store, ok := s.Host.Store()
	if !ok && w != nil {
		api.WriteProblem(w, api.ErrInternal("auth customer links are unavailable"))
	}
	return store, ok
}

// app resolves the path's app for an account whose plan has tenants.
func (s Service) app(w http.ResponseWriter, r *http.Request, acct state.Account) (state.AuthCustomerStore, state.App, bool) {
	if !s.Host.TenantsAllowed(w, acct) {
		return nil, state.App{}, false
	}
	store, ok := s.store(w)
	if !ok {
		return nil, state.App{}, false
	}
	app, ok := s.Host.LoadApp(w, r, acct, r.PathValue("slug"))
	return store, app, ok
}

// Get is GET /v1/apps/{slug}/auth-customers.
func (s Service) Get(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, app, ok := s.app(w, r, acct)
	if !ok {
		return
	}
	s.respond(w, r, store, acct, app, http.StatusOK)
}

// Link is PUT /v1/apps/{slug}/auth-customers. Linking again changes nothing.
func (s Service) Link(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, app, ok := s.app(w, r, acct)
	if !ok {
		return
	}
	_, created, err := store.LinkAuthCustomers(r.Context(), acct.ID, app.ID)
	if err != nil {
		s.Host.Log().Error("link auth customers", "app_id", app.ID, "err", err)
		api.WriteProblem(w, api.ErrInternal("could not link the app's organizations"))
		return
	}
	if created {
		s.Host.Audit(r.Context(), "auth_customers.linked", acct.ID, map[string]any{"app_id": app.ID})
	}
	s.respond(w, r, store, acct, app, http.StatusOK)
}

// Unlink is DELETE /v1/apps/{slug}/auth-customers. Tenants stay.
func (s Service) Unlink(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, app, ok := s.app(w, r, acct)
	if !ok {
		return
	}
	removed, err := store.UnlinkAuthCustomers(r.Context(), acct.ID, app.ID)
	if err != nil {
		s.Host.Log().Error("unlink auth customers", "app_id", app.ID, "err", err)
		api.WriteProblem(w, api.ErrInternal("could not unlink the app's organizations"))
		return
	}
	if removed {
		s.Host.Audit(r.Context(), "auth_customers.unlinked", acct.ID, map[string]any{"app_id": app.ID})
	}
	s.respond(w, r, store, acct, app, http.StatusOK)
}

func (s Service) respond(w http.ResponseWriter, r *http.Request, store state.AuthCustomerStore, acct state.Account, app state.App, status int) {
	out := api.AuthCustomersResponse{App: app.Slug, Counts: map[string]int64{}, Orgs: []api.AuthCustomerOrgResponse{}}
	link, err := store.GetAuthCustomerLink(r.Context(), acct.ID, app.ID)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.ErrInternal("could not read the app's link"))
		return
	}
	if err == nil {
		out.Linked, out.LinkedAt = true, &link.CreatedAt
		orgs, counts, err := store.ListAuthCustomerOrgs(r.Context(), acct.ID, app.ID, api.AuthCustomerOrgsListed)
		if err != nil {
			api.WriteProblem(w, api.ErrInternal("could not list the app's organizations"))
			return
		}
		out.Counts = counts
		for _, o := range orgs {
			out.Orgs = append(out.Orgs, api.AuthCustomerOrgResponse{OrgID: o.OrgID, Slug: o.Slug, Status: o.Status,
				PlatformTenantID: o.PlatformTenantID, UpdatedAt: o.UpdatedAt})
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	httpkit.WriteJSON(w, status, out)
}

// IsOrganizationEvent reports whether an app event may change tenants.
func IsOrganizationEvent(eventType string) bool {
	return eventType == api.AuthOrganizationCreatedEvent || eventType == api.AuthOrganizationDeletedEvent
}

// ApplyEvent applies an auth.organization.* event an app publishes, before
// the event is accepted. Other events and unlinked apps pass untouched. A
// failure the publisher should retry with the same key returns a 503
// problem; nothing is accepted then, and applying again is idempotent.
func (s Service) ApplyEvent(ctx context.Context, acct state.Account, app state.App, eventType string, data json.RawMessage) *api.Problem {
	if !IsOrganizationEvent(eventType) || acct.Plan.ConsumerKeysPerApp() <= 0 {
		return nil
	}
	store, ok := s.store(nil)
	if !ok {
		return nil
	}
	if _, err := store.GetAuthCustomerLink(ctx, acct.ID, app.ID); errors.Is(err, state.ErrNotFound) {
		return nil
	} else if err != nil {
		return api.ErrCapacity("could not read the app's customer link; retry with the same key")
	}
	var org api.AuthOrganizationEventData
	if err := json.Unmarshal(data, &org); err != nil || uuid.Validate(org.OrgID) != nil || !state.ValidAuthOrgSlug(org.Slug) {
		return api.ErrValidation(eventType + " data must carry org_id (a UUID) and slug (an organization slug)")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	res, err := store.ApplyAuthCustomerOrg(ctx, state.AuthCustomerOrgChange{AccountID: acct.ID, AppID: app.ID,
		OrgID: strings.ToLower(org.OrgID), Slug: org.Slug, Deleted: eventType == api.AuthOrganizationDeletedEvent,
		TenantLimit: acct.Plan.ConsumerKeysPerAccount()})
	switch {
	case errors.Is(err, state.ErrNotFound):
		return nil // unlinked meanwhile
	case err != nil:
		s.Host.Log().Warn("apply auth organization", "app_id", app.ID, "err", err)
		return api.ErrCapacity("could not apply the organization change; retry with the same key")
	}
	s.audit(ctx, acct, app, res)
	return nil
}

func (s Service) audit(ctx context.Context, acct state.Account, app state.App, res state.AuthCustomerOrgResult) {
	fields := map[string]any{"app_id": app.ID, "org_id": res.Org.OrgID, "tenant_id": res.Tenant.ID, "external_ref": res.Tenant.ExternalRef}
	switch {
	case res.Created:
		s.Host.Audit(ctx, "platform_tenant.created", acct.ID, fields)
	case res.Suspended:
		fields["old_status"], fields["status"] = state.PlatformTenantActive, state.PlatformTenantSuspended
		s.Host.Audit(ctx, "platform_tenant.status_changed", acct.ID, fields)
	}
	if res.Org.Status == state.AuthCustomerOrgConflict || res.Org.Status == state.AuthCustomerOrgOverLimit {
		s.Host.Log().Info("auth organization not linked", "app_id", app.ID, "org_id", res.Org.OrgID, "status", res.Org.Status)
	}
}
