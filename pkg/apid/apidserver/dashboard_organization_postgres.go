package apidserver

import (
	"errors"
	"net/http"
	"net/url"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/postgresaccess"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/httpsec"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) dashboardOrganizationPostgres(w http.ResponseWriter, r *http.Request) {
	actor, ok := AccountFrom(r.Context())
	if !ok {
		http.NotFound(w, r)
		return
	}
	postgresaccess.Wrap(s.store, s.audit, func() *managedpostgres.Service { return s.managedPostgres },
		s.renderOrganizationPostgresRecovery)(w, r, actor)
}

func (s *server) renderOrganizationPostgresRecovery(w http.ResponseWriter, r *http.Request, owner state.Account) {
	grant, ok := postgresaccess.From(r.Context())
	if !ok {
		http.NotFound(w, r)
		return
	}
	org := grant.Org
	log := s.log.With("org_id", org.ID)
	path := "/dashboard/orgs/" + url.PathEscape(org.Slug) + "/postgres"
	data := dashboard.ManagedPostgresData{
		Available:    s.managedPostgres != nil,
		Organization: &dashboard.ManagedPostgresOrganization{Name: org.Name, Slug: org.Slug},
	}
	if data.Available {
		data.Recovery = s.managedPostgresRecoveryInbox(r, log, owner, org.Slug, path)
	}
	if data.Recovery == nil {
		data.Error = "PostgreSQL recovery evidence is unavailable for this organization."
	}

	if err := s.store.CheckOrgAccess(r.Context()); err != nil {
		if errors.Is(err, state.ErrOrgAccessRevoked) {
			api.WriteProblem(w, api.ErrOrgRoleForbidden("read PostgreSQL recovery after organization access changed"))
		} else {
			api.WriteProblem(w, api.ErrCapacity("could not verify organization access"))
		}
		return
	}
	page := dashboard.Page{
		Title: "PostgreSQL recovery · " + org.Name, Body: "postgres",
		Account: dashboardAccountView(grant.Actor, 0), Data: data,
	}
	if err := dashboard.Render(w, log, httpsec.NonceFromContext(r.Context()), page); err != nil {
		renderProblem(w, log, err)
	}
}
