// adr: 20261216175400
package apidserver

import (
	"context"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentconnections"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/dbguest"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

// No organization or database namespace is taken from the tool arguments.
// These tools use only the caller's personal customer database namespace.
func (s *server) agentPostgresAccess(r *http.Request, c agents.CallbackCaller) *agents.PostgresAccess {
	p, ok := httpkit.PrincipalFrom(r)
	if !ok || p.Key == nil || c.AppID != "" || p.Key.AppID != "" || p.Key.AccountID != c.Account.ID ||
		p.Key.PlatformTenantID != "" || p.Key.HostingSiteID != "" || p.Key.ProjectLimited || agentconnections.Kind(*p.Key) == "" {
		return nil
	}
	account, key := c.Account, *p.Key
	has := func(scope string) bool {
		return httpkit.APIKeyCarriesScope(key, api.ScopeAdmin) || httpkit.APIKeyCarriesScope(key, scope)
	}
	if !has(api.ScopeAppsRead) || !has(api.ScopeManagedPostgresRead) {
		return nil
	}
	org, err := s.store.OrgByPersonalAccount(r.Context(), account.ID)
	if err != nil || !org.Personal || org.ID == "" || org.PersonalOwnerAccountID == nil || *org.PersonalOwnerAccountID != account.ID ||
		key.OrgID != "" && key.OrgID != org.ID {
		return nil
	}
	allowed := func(route string) bool { return s.capGate == nil || s.capGate.Allowed(route, flagSubject(r, account)) }
	scoped := func(ctx context.Context) context.Context {
		return managedpostgres.WithOwnership(ctx, org.ID, account.ID)
	}
	a := &agents.PostgresAccess{
		Bindings: func(ctx context.Context, app state.App) ([]agents.PostgresBinding, error) {
			if !allowed("GET /v1/postgres/databases") || !c.Observe(ctx, app, "GET /v1/apps/{slug}/postgres-bindings") {
				return nil, state.ErrNotFound
			}
			return s.agentPostgresBindings(scoped(ctx), account.ID, app)
		},
		Insights: func(ctx context.Context, id string, since time.Duration) (api.ManagedPostgresQueryInsights, error) {
			if !allowed("GET /v1/postgres/databases/{id}/query-insights") {
				return api.ManagedPostgresQueryInsights{}, state.ErrNotFound
			}
			return s.managedPostgres.QueryInsights(scoped(ctx), account.ID, id, since)
		},
		Health: func(ctx context.Context, id, sort string) (api.ManagedPostgresTableHealth, error) {
			if !allowed("GET /v1/postgres/databases/{id}/tables") {
				return api.ManagedPostgresTableHealth{}, state.ErrNotFound
			}
			return s.managedPostgres.TableHealth(scoped(ctx), account.ID, id, dbguest.TableHealthOptions{Sort: sort, Limit: 4})
		},
	}
	if has(api.ScopeDataRead) {
		s.bindPostgresReads(a, account.ID, scoped, allowed)
		if has(api.ScopeManagedPostgresManage) && s.agentAPI.Observations.PostgresMigrations {
			s.bindPostgresMigrations(a, r, account)
		}
	}
	return a
}

func (s *server) agentPostgresBindings(ctx context.Context, account string, app state.App) ([]agents.PostgresBinding, error) {
	fresh, err := s.store.AppByID(ctx, app.ID)
	if err != nil || fresh.ID != app.ID || fresh.Slug != app.Slug || fresh.AccountID != account || fresh.OrgID != app.OrgID ||
		fresh.Status != state.AppActive || fresh.OrgID != "" && fresh.OrgID != managedpostgres.Organization(ctx) {
		return nil, state.ErrNotFound
	}
	rows, err := s.managedPostgresBindings.ListForApp(ctx, account, app.ID, api.DefaultEnvScope)
	if err != nil {
		return nil, err
	}
	var out []agents.PostgresBinding
	for _, row := range rows {
		if row.State != string(managedpostgres.BindingStateReady) || row.Scope != api.DefaultEnvScope || row.RotationPending {
			continue
		}
		b, err := s.managedPostgres.BindingOwnership(ctx, row.BindingID)
		if err != nil {
			return nil, err
		}
		if b.ID != row.BindingID || b.AppID != app.ID || b.AccountID != account || b.DatabaseNamespace() != account ||
			b.Scope != row.Scope || string(b.State) != row.State || string(b.Access) != row.Access || b.EnvironmentKey != row.EnvironmentKey ||
			b.CredentialGeneration != row.CredentialGeneration || b.RotationPreviousGeneration != 0 {
			continue
		}
		// The binding could point at a shared or internal database. Resolve
		// through the customer service in the selected personal organization.
		d, err := s.managedPostgres.Get(ctx, account, b.DatabaseID)
		if err != nil || d.ID != b.DatabaseID || d.AccountID != account || d.Name != row.DatabaseName || d.State != managedpostgres.StateReady ||
			d.OrgID != "" && d.OrgID != managedpostgres.Organization(ctx) {
			continue
		}
		out = append(out, agents.PostgresBinding{ID: d.ID, Name: d.Name, Access: row.Access, BindingID: b.ID, EnvKey: b.EnvironmentKey, Generation: b.CredentialGeneration})
	}
	return out, nil
}

func (s *server) bindPostgresReads(a *agents.PostgresAccess, account string, scoped func(context.Context) context.Context, allowed func(string) bool) {
	a.Schema = func(ctx context.Context, id, relation string) (api.ManagedPostgresQueryResponse, error) {
		if !allowed("GET /v1/postgres/databases/{id}/schema") {
			return api.ManagedPostgresQueryResponse{}, state.ErrNotFound
		}
		return s.agentPostgresQuery(scoped(ctx), account, id, nil, false, relation)
	}
	a.MigrationSchema = func(ctx context.Context, id string) (api.ManagedPostgresQueryResponse, error) {
		if !allowed("GET /v1/postgres/databases/{id}/schema") {
			return api.ManagedPostgresQueryResponse{}, state.ErrNotFound
		}
		return s.agentPostgresQuery(scoped(ctx), account, id, nil, true, "")
	}
	a.Query = func(ctx context.Context, id string, q api.ManagedPostgresQueryRequest) (api.ManagedPostgresQueryResponse, error) {
		if !allowed("POST /v1/postgres/databases/{id}/query") {
			return api.ManagedPostgresQueryResponse{}, state.ErrNotFound
		}
		return s.agentPostgresQuery(scoped(ctx), account, id, &q, false, "")
	}
}

func (s *server) agentPostgresQuery(ctx context.Context, account, id string, q *api.ManagedPostgresQueryRequest, migration bool, relation string) (api.ManagedPostgresQueryResponse, error) {
	d, err := s.managedPostgres.Get(ctx, account, id)
	if err != nil || d.ID != id || d.AccountID != account || d.OrgID != "" && d.OrgID != managedpostgres.Organization(ctx) {
		return api.ManagedPostgresQueryResponse{}, state.ErrNotFound
	}
	var result managedpostgres.ReadOnlyQueryResult
	action, statement := "postgres.schema_read", api.ManagedPostgresSchemaSQL
	switch {
	case migration:
		statement = api.ManagedPostgresMigrationSchemaSQL
		result, err = s.managedPostgres.ReadMigrationSchema(ctx, d)
	case relation != "":
		statement = api.ManagedPostgresRelationSchemaSQL
		result, err = s.managedPostgres.ReadRelationSchema(ctx, d, relation)
	case q == nil:
		result, err = s.managedPostgres.ReadSchema(ctx, d)
	default:
		action, statement = "postgres.query_executed", q.SQL
		result, err = s.managedPostgres.QueryReadOnly(ctx, d, q.SQL, q.MaxRows)
	}
	s.audit.Emit(ctx, action, &account, managedPostgresQueryAudit(d.ID, statement, result, err))
	if err != nil {
		return api.ManagedPostgresQueryResponse{}, err
	}
	return managedPostgresQueryResponse(id, result), nil
}
