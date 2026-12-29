package agentoffers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	connectionstore "github.com/onebox-faas/faas/pkg/state/tenantconnections"
	"github.com/onebox-faas/faas/pkg/tenantoauth"
)

// The accounts an offered agent works on, which its customer connects on the
// hosted page (ADR-20261222164500 amendment 8). A tenant has one connection
// per provider, so the page asks once for what all its agents need there.

// Connections is what the page needs of tenant connections
// (ADR-20261027090017).
type Connections interface {
	Clients(ctx context.Context, accountID string) ([]connectionstore.Client, error)
	// Current are the tenant's connections, one per provider.
	Current(ctx context.Context, accountID, tenantID string) ([]connectionstore.Connection, error)
	Start(ctx context.Context, acct state.Account, in api.StartTenantConnectionRequest) (api.StartedTenantConnection, *api.Problem)
	// End ends what the tenant has at the provider, and returns how many
	// connections that was.
	End(ctx context.Context, accountID, tenantID, provider string) (int, error)
}

// usable reports whether agents can use the connection.
func usable(c connectionstore.Connection) bool { return c.State == "active" || c.State == "refreshing" }

// offerConnections checks an offer's connections and returns them in the one
// form they are stored and compared in.
func offerConnections(list []api.AgentOfferConnection) (string, *api.Problem) {
	if len(list) == 0 {
		return "", nil
	}
	if len(list) > api.AgentOfferConnectionsMax {
		return "", api.ErrValidation(fmt.Sprintf("connections may name at most %d providers", api.AgentOfferConnectionsMax))
	}
	out := make([]api.AgentOfferConnection, 0, len(list))
	for i, c := range list {
		provider, ok := tenantoauth.ByID(c.Provider)
		if !ok {
			return "", api.ErrValidation(fmt.Sprintf("connections[%d].provider must be one of: %s", i, strings.Join(tenantoauth.IDs(), ", ")))
		}
		if slices.ContainsFunc(out, func(o api.AgentOfferConnection) bool { return o.Provider == c.Provider }) {
			return "", api.ErrValidation(fmt.Sprintf("connections names %s twice", c.Provider))
		}
		if err := provider.CheckScopes(c.Scopes); err != nil {
			return "", api.ErrValidation(fmt.Sprintf("connections[%d].scopes: %s", i, err))
		}
		out = append(out, api.AgentOfferConnection{Provider: c.Provider, Scopes: slices.Sorted(slices.Values(c.Scopes))})
	}
	slices.SortFunc(out, func(a, b api.AgentOfferConnection) int { return strings.Compare(a.Provider, b.Provider) })
	raw, err := json.Marshal(out)
	if err != nil {
		return "", api.ErrValidation("connections cannot be stored")
	}
	return string(raw), nil
}

// checkOfferConnections checks an offer's connections against the account:
// customers sign in through its OAuth clients, once per provider for all of
// its agents. deployed holds the offers a deployment sets at once.
func (s *Service) checkOfferConnections(ctx context.Context, store Store, acct state.Account, agent string, want []api.AgentOfferConnection,
	deployed map[string]*api.AgentOfferRequest) ([]api.AgentOfferWarning, *api.Problem) {
	if len(want) == 0 {
		return nil, nil
	}
	connections := s.Host.Connections()
	if connections == nil {
		return nil, api.ErrValidation("connections are not available on this account yet")
	}
	offers, err := store.Offers(ctx, acct.ID)
	if err != nil {
		return nil, s.problem(acct, "agent_offer.connections", err)
	}
	for _, c := range want {
		needs := map[string][]string{c.Provider: c.Scopes}
		for _, o := range offers {
			// A deployment replaces the offers it declares, and drops one an
			// earlier release set.
			block, declared := deployed[o.AgentName]
			if o.AgentName != agent && block == nil && (!declared || o.ManagedVersion == 0) {
				addNeeds(needs, o.OfferSpec)
			}
		}
		for name, block := range deployed {
			if name != agent && block != nil {
				addScopes(needs, block.Connections)
			}
		}
		provider, _ := tenantoauth.ByID(c.Provider)
		if err := provider.CheckScopes(needs[c.Provider]); err != nil {
			return nil, api.ErrValidation(fmt.Sprintf("a customer connects %s once for all your agents, and your other offers ask for access that cannot be combined with this: %s", provider.Name, err))
		}
	}
	clients, err := connections.Clients(ctx, acct.ID)
	if err != nil {
		return nil, s.problem(acct, "agent_offer.connections", err)
	}
	var warnings []api.AgentOfferWarning
	for _, c := range want {
		if !slices.ContainsFunc(clients, func(have connectionstore.Client) bool { return have.Provider == c.Provider }) {
			warnings = append(warnings, api.AgentOfferWarning{Code: api.AgentWarningOAuthClientMissing,
				Message: fmt.Sprintf("customers cannot connect %s, so they cannot start the agent, until you register your OAuth client for it", c.Provider)})
		}
	}
	return warnings, nil
}

// addNeeds adds the scopes an offer asks for to those already needed.
func addNeeds(needs map[string][]string, offer agentstore.OfferSpec) {
	list, err := offer.OfferConnections()
	if err != nil {
		return
	}
	addScopes(needs, list)
}

func addScopes(needs map[string][]string, list []api.AgentOfferConnection) {
	for _, c := range list {
		for _, scope := range c.Scopes {
			if !slices.Contains(needs[c.Provider], scope) {
				needs[c.Provider] = append(slices.Clone(needs[c.Provider]), scope)
			}
		}
	}
}

func providerNames(ids []string) string {
	names := make([]string, 0, len(ids))
	for _, id := range ids {
		if p, ok := tenantoauth.ByID(id); ok {
			id = p.Name
		}
		names = append(names, id)
	}
	return strings.Join(names, ", ")
}

// tenantConnections are a tenant's connections by provider.
type tenantConnections map[string]connectionstore.Connection

func (t tenantConnections) covers(need api.AgentOfferConnection) bool {
	c, ok := t[need.Provider]
	return ok && usable(c) && need.CoveredBy(c.Scopes)
}

func (s *Service) connected(ctx context.Context, accountID, tenantID string) (tenantConnections, error) {
	out, connections := tenantConnections{}, s.Host.Connections()
	if connections == nil {
		return out, nil
	}
	list, err := connections.Current(ctx, accountID, tenantID)
	if err != nil {
		return nil, err
	}
	for _, c := range list {
		out[c.Provider] = c
	}
	return out, nil
}

// providerNeed is what the tenant's agents need at one provider.
type providerNeed struct {
	titles, scopes []string
}

// connectionNeeds are the accounts the agents of the tenant's plan work on.
func (c customer) connectionNeeds(ctx context.Context) (map[string]providerNeed, error) {
	agents, err := c.store.CustomerAgents(ctx, c.acct.ID, c.tenantID)
	if err != nil {
		return nil, err
	}
	out, scopes := map[string]providerNeed{}, map[string][]string{}
	for _, a := range agents {
		addNeeds(scopes, a.OfferSpec)
		list, err := a.OfferConnections()
		if err != nil {
			return nil, err
		}
		for _, need := range list {
			have := out[need.Provider]
			have.titles, have.scopes = append(have.titles, a.Title), scopes[need.Provider]
			out[need.Provider] = have
		}
	}
	return out, nil
}

// ListSelfConnections handles GET /v1/customer-agents/self/agent-connections.
func (s *Service) ListSelfConnections(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return
	}
	out := api.CustomerAgentConnectionList{Items: []api.CustomerAgentConnection{}}
	connections := s.Host.Connections()
	if connections == nil {
		c.write(http.StatusOK, out)
		return
	}
	needs, err := c.connectionNeeds(r.Context())
	if err != nil {
		c.fail(r.Context(), "customer_connection.list", err)
		return
	}
	have, err := s.connected(r.Context(), acct.ID, c.tenantID)
	if err != nil {
		c.fail(r.Context(), "customer_connection.list", err)
		return
	}
	clients, err := connections.Clients(r.Context(), acct.ID)
	if err != nil {
		c.fail(r.Context(), "customer_connection.list", err)
		return
	}
	for _, id := range tenantoauth.IDs() {
		need, needed := needs[id]
		current, exists := have[id]
		// A live connection no agent needs is listed so it can be ended.
		if !needed && (!exists || !usable(current)) {
			continue
		}
		canConnect := needed && slices.ContainsFunc(clients, func(client connectionstore.Client) bool {
			return client.Provider == id && (client.TenantID == "" || client.TenantID == c.tenantID)
		})
		out.Items = append(out.Items, customerConnectionJSON(id, need, current, canConnect))
	}
	c.write(http.StatusOK, out)
}

func customerConnectionJSON(id string, need providerNeed, current connectionstore.Connection, canConnect bool) api.CustomerAgentConnection {
	provider, _ := tenantoauth.ByID(id)
	out := api.CustomerAgentConnection{Provider: id, Name: provider.Name, State: api.CustomerConnectionNotConnected,
		Agents: append([]string{}, need.titles...), Allows: provider.Describe(need.scopes), CanConnect: canConnect}
	switch {
	case usable(current) && (api.AgentOfferConnection{Scopes: need.scopes}).CoveredBy(current.Scopes):
		out.State, out.ConnectedAt, out.Allows = api.CustomerConnectionConnected, current.ConnectedAt, provider.Describe(current.Scopes)
	case usable(current):
		out.State, out.ConnectedAt = api.CustomerConnectionMoreAccess, current.ConnectedAt
	case current.ID != "":
		out.State = api.CustomerConnectionReconnect
	}
	return out
}

// StartSelfConnection handles
// POST /v1/customer-agents/self/agent-connections/{provider}: the browser
// goes to the URL, and comes back to the page it left.
func (s *Service) StartSelfConnection(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return
	}
	id := r.PathValue("provider")
	needs, err := c.connectionNeeds(r.Context())
	if err != nil {
		c.fail(r.Context(), "customer_connection.start", err)
		return
	}
	connections, need := s.Host.Connections(), needs[id]
	if connections == nil || len(need.scopes) == 0 {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "none of your agents works on an account at this provider"))
		return
	}
	if !s.pages.connects.allow(c.tenantID, api.AgentCustomerPageConnectsPerMinute) {
		api.WriteProblem(w, api.ErrAgentPageRateLimited(busyRetrySec))
		return
	}
	started, prob := connections.Start(r.Context(), acct, api.StartTenantConnectionRequest{Tenant: c.tenantID, Provider: id,
		Scopes: need.scopes, ReturnURL: s.requestOrigin(r) + PagePath})
	if prob != nil {
		s.Host.Log().Warn("agent offers: a customer could not connect an account", "account_id", acct.ID, "tenant_id", c.tenantID, "provider", id, "code", prob.Code)
		if prob.Status == http.StatusServiceUnavailable {
			api.WriteProblem(w, api.ErrCapacity("accounts cannot be connected now; try again"))
			return
		}
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeAgentUnavailable, "Cannot connect", "this account cannot be connected as things are set up now; contact whoever sells you these agents"))
		return
	}
	c.write(http.StatusCreated, api.StartedCustomerConnection{URL: started.URL, ExpiresAt: started.ExpiresAt})
}

// EndSelfConnection handles
// DELETE /v1/customer-agents/self/agent-connections/{provider}.
func (s *Service) EndSelfConnection(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return
	}
	connections := s.Host.Connections()
	provider, known := tenantoauth.ByID(r.PathValue("provider"))
	if connections == nil || !known {
		httpkit.NotFound(w, "no such connection")
		return
	}
	n, err := connections.End(r.Context(), acct.ID, c.tenantID, provider.ID)
	if err != nil {
		c.fail(r.Context(), "customer_connection.end", err)
		return
	}
	if n > 0 {
		s.Host.Audit(r.Context(), "tenant_connection.revoked", acct.ID, map[string]any{"tenant": c.tenantID, "provider": provider.ID, "by": "tenant"})
	}
	w.WriteHeader(http.StatusNoContent)
}
