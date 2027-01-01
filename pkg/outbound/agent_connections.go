package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
	"github.com/onebox-faas/faas/pkg/tenantoauth"
)

// AgentConnections offers agent runs the tools of the MCP servers their
// version's policy names (ADR-20261027090017 amendment 1). outboundd is the
// MCP client: it holds the credential, and a run sees only tool names,
// schemas and results. The zero value is switched off; it still knows which
// names are connections' tools, so a call to one is refused as switched off.
type AgentConnections struct {
	// Grants are what tenants connected at providers. Without them only a
	// seller's own servers can be called.
	Grants ProviderGrants

	handler *Handler
	runs    AgentCapabilityStore

	mu       sync.Mutex
	catalogs map[catalogKey]catalog
}

// ProviderGrants gives a run the access its own tenant connected. The
// errors are tenantoauth's.
type ProviderGrants interface {
	Grant(ctx context.Context, accountID, tenantID, provider string) (tenantoauth.Grant, error)
	Renew(ctx context.Context, accountID, tenantID string, refused tenantoauth.Grant) (tenantoauth.Grant, error)
}

// NewAgentConnections returns connections that call servers through h's
// guarded transport, sealed credentials and shared admission.
func NewAgentConnections(h *Handler, runs AgentCapabilityStore) (*AgentConnections, error) {
	if h == nil || h.Resolver == nil || h.Backend == nil || h.Client == nil || h.CredentialResolver == nil || runs == nil {
		return nil, errors.New("agent connections require a gateway, its credential resolver and an agent store")
	}
	return &AgentConnections{handler: h, runs: runs, catalogs: map[catalogKey]catalog{}}, nil
}

func (a *AgentConnections) enabled() bool { return a != nil && a.handler != nil }

// tools are the policy's connection tools, whatever their mode.
func (a *AgentConnections) tools(policy *api.AgentCapabilityPolicy) []CapabilityTool {
	var out []CapabilityTool
	for _, c := range policy.Connections() {
		for _, t := range c.Tools {
			out = append(out, &connectionTool{connections: a, connection: c, tool: t.Name})
		}
	}
	return out
}

// connectionTool is one listed tool of one connection.
type connectionTool struct {
	connections *AgentConnections
	connection  api.AgentConnection
	tool        string
}

var _ preflightTool = (*connectionTool)(nil)

func (t *connectionTool) Name() string  { return t.connection.ToolName(t.tool) }
func (t *connectionTool) Enabled() bool { return t.connections.enabled() }

// Description and InputSchema stand in until the server's own are read, and
// when they cannot be.
func (t *connectionTool) Description() string {
	return fmt.Sprintf("The %s tool of the %s MCP server.", t.tool, t.connection.Name)
}
func (t *connectionTool) InputSchema() map[string]any                        { return map[string]any{"type": "object"} }
func (t *connectionTool) inputSchemaFor(AgentRunCapabilities) map[string]any { return t.InputSchema() }

func (t *connectionTool) available(ctx context.Context, run AgentRunIdentity, _ AgentRunCapabilities) error {
	if t.connection.Provider != "" {
		_, err := t.connections.grant(ctx, run, t.connection)
		return err
	}
	_, err := t.connections.integration(ctx, run, t.connection)
	return err
}

func (t *connectionTool) validateInput(_ AgentRunCapabilities, raw json.RawMessage) error {
	var arguments map[string]json.RawMessage
	if len(raw) > 0 && json.Unmarshal(raw, &arguments) != nil {
		return fmt.Errorf("%s: arguments must be a JSON object", t.Name())
	}
	return nil
}

func (t *connectionTool) preparationTimeout() time.Duration { return 5 * time.Second }

func (t *connectionTool) Call(ctx context.Context, run AgentRunIdentity, raw json.RawMessage) (string, bool, error) {
	call, err := t.prepare(ctx, run, raw)
	if err != nil {
		return capabilityFailure(t.Name(), err), true, err
	}
	return call.invoke(ctx)
}

func (t *connectionTool) prepare(ctx context.Context, run AgentRunIdentity, raw json.RawMessage) (capabilityCall, error) {
	caps, err := t.authorize(ctx, run, raw)
	if err != nil {
		return capabilityCall{}, err
	}
	target, err := t.connections.target(ctx, run, t.connection)
	if err != nil {
		return capabilityCall{}, err
	}
	var image *CapabilityImage
	return capabilityCall{caps: caps,
		invoke: func(ctx context.Context) (string, bool, error) {
			text, picture, isError := t.invoke(ctx, run, target, raw)
			image = picture
			return text, isError, nil
		},
		picture: func() *CapabilityImage { return image },
	}, nil
}

// authorize checks the run again: it may have ended or been tainted while
// the call waited. A call that needs approval by now and has none is
// refused, not sent.
func (t *connectionTool) authorize(ctx context.Context, run AgentRunIdentity, raw json.RawMessage) (AgentRunCapabilities, error) {
	caps, live, err := t.connections.runs.AgentRunCapabilities(ctx, run)
	if err != nil {
		return AgentRunCapabilities{}, err
	}
	if !live {
		return AgentRunCapabilities{}, ErrUnauthorized
	}
	mode := agenttools.DecideCall(caps.Policy, t.Name(), raw, caps.Taint != "").Mode
	switch {
	case mode == api.AgentCapabilityAllow, mode == api.AgentCapabilityApprove && runToolApproval(ctx) != "":
		return caps, nil
	case mode == api.AgentCapabilityApprove:
		return AgentRunCapabilities{}, capabilityRefusal("this run has since read outside content, so the call needs the seller's approval; make it again to ask")
	}
	return AgentRunCapabilities{}, ErrUnauthorized
}

// connectionTarget is a server ready to be called. It holds the credential:
// never log it. A provider's has a grant and no integration.
type connectionTarget struct {
	integration   Integration
	grant         *tenantoauth.Grant
	endpoint      string
	authorization string
}

// credential names what the server was given, for a refusal's text.
func (t connectionTarget) credential() string {
	if t.grant != nil {
		return "the customer's access"
	}
	return "the stored credential"
}

// allows reports whether the session may send a method to the endpoint.
func (t connectionTarget) allows(method, path string) bool {
	if t.grant != nil {
		return method == http.MethodPost || method == http.MethodDelete
	}
	return t.integration.AllowsRequest(method, path)
}

func grantTarget(g tenantoauth.Grant) connectionTarget {
	return connectionTarget{grant: &g, endpoint: g.Provider.MCPURL, authorization: "Bearer " + g.Access}
}

// grant opens what the run's own tenant connected. A run never names the
// tenant: it comes from the run's lease.
func (a *AgentConnections) grant(ctx context.Context, run AgentRunIdentity, c api.AgentConnection) (tenantoauth.Grant, error) {
	if a.Grants == nil || run.AccountID == "" {
		return tenantoauth.Grant{}, errCapabilityConfiguration
	}
	if run.TenantID == "" {
		return tenantoauth.Grant{}, errors.Join(capabilityRefusal("this run is for no customer, so it has no "+c.Provider+" connection"), errCapabilityConfiguration)
	}
	g, err := a.Grants.Grant(ctx, run.AccountID, run.TenantID, c.Provider)
	if errors.Is(err, tenantoauth.ErrNotConnected) {
		return tenantoauth.Grant{}, notConnected(c.Provider)
	}
	return g, err
}

func notConnected(provider string) error {
	return errors.Join(capabilityRefusal("the customer has to connect "+provider+" first, or again; the call was not sent"), errCapabilityConfiguration)
}

// renewed returns a target with a newer token than the one the provider
// answered 401 to.
func (a *AgentConnections) renewed(ctx context.Context, run AgentRunIdentity, refused connectionTarget) (connectionTarget, error) {
	provider := refused.grant.Provider.ID
	g, err := a.Grants.Renew(ctx, run.AccountID, run.TenantID, *refused.grant)
	switch {
	case errors.Is(err, tenantoauth.ErrNotConnected):
		return connectionTarget{}, notConnected(provider)
	case err != nil:
		return connectionTarget{}, capabilityRefusal(provider + " refused the customer's access (HTTP 401) and it could not be renewed; the call was not made. If this goes on, the customer has to connect again")
	}
	return grantTarget(g), nil
}

// integration resolves the account's integration behind a connection,
// without its credential. errCapabilityConfiguration means the seller has
// to change something; any other error may pass.
func (a *AgentConnections) integration(ctx context.Context, run AgentRunIdentity, c api.AgentConnection) (Integration, error) {
	i, err := a.handler.Resolver.Integration(ctx, c.Integration)
	if errors.Is(err, ErrIntegrationNotFound) || errors.Is(err, ErrIntegrationDisabled) || errors.Is(err, ErrInvalidIntegration) {
		return Integration{}, errCapabilityConfiguration
	}
	if err != nil {
		return Integration{}, err
	}
	if run.AccountID == "" || i.AccountID != run.AccountID || i.ID != c.Integration || accountSuspended(i.AccountStatus) ||
		!i.Enabled || i.AIProvider != "" || i.OwnerKind != IntegrationOwnerCustomer || i.ProviderAuthMode != ProviderAuthManaged ||
		i.CredentialSource != CredentialSourceCustomerSealed || i.Origin == nil || !i.AllowsRequest(http.MethodPost, c.Path) {
		return Integration{}, errCapabilityConfiguration
	}
	return i, nil
}

func (a *AgentConnections) target(ctx context.Context, run AgentRunIdentity, c api.AgentConnection) (connectionTarget, error) {
	if c.Provider != "" {
		g, err := a.grant(ctx, run, c)
		if err != nil {
			return connectionTarget{}, err
		}
		return grantTarget(g), nil
	}
	i, err := a.integration(ctx, run, c)
	if err != nil {
		return connectionTarget{}, err
	}
	authorization, err := a.handler.CredentialResolver.Authorization(ctx, i.ID)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !ValidManagedAuthorization(authorization) {
		return connectionTarget{}, errCapabilityConfiguration
	}
	if err != nil {
		return connectionTarget{}, err
	}
	return connectionTarget{integration: i, endpoint: strings.TrimSuffix(i.Origin.String(), "/") + c.Path, authorization: authorization}, nil
}

// A server's tool list is reused briefly, so a run that lists its tools in a
// loop does not spend the seller's request limits. Every entry is bounded:
// the text comes from the server.
const (
	catalogEntriesMax      = 128
	catalogFailureTTL      = 5 * time.Second
	catalogDescriptionMax  = 4 << 10
	catalogSchemaMax       = 32 << 10
	catalogSchemasTotalMax = 256 << 10
	catalogPagesMax        = 20
)

type catalogKey struct {
	integration, grant, path, tenant, agent, sandbox string
	revision                                         int64
	version                                          int
}

type catalog struct {
	until time.Time
	tools map[string]catalogTool
	err   error
}

type catalogTool struct {
	description string
	schema      json.RawMessage
}

// describe replaces the stand-in descriptions and schemas in list with the
// servers' own. It drops the tools of a connection that is not set up and
// those the server does not have. When a server cannot be read its tools
// stay, because a harness lists tools once per run.
func (a *AgentConnections) describe(ctx context.Context, cr capabilityRun, list []*mcp.Tool) []*mcp.Tool {
	connections := map[string]api.AgentConnection{}
	for _, tool := range list {
		if c, _, ok := cr.caps.Policy.ConnectionTool(tool.Name); ok {
			connections[c.Name] = c
		}
	}
	if len(connections) == 0 {
		return list
	}
	ctx, cancel := context.WithTimeout(ctx, api.TenantConnectionListTimeoutSec*time.Second)
	defer cancel()
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		catalogs = map[string]catalog{}
	)
	for _, name := range slices.Sorted(maps.Keys(connections)) {
		wg.Go(func() {
			got := a.catalog(ctx, cr.run, connections[name])
			mu.Lock()
			defer mu.Unlock()
			catalogs[name] = got
		})
	}
	wg.Wait()
	return slices.DeleteFunc(list, func(tool *mcp.Tool) bool {
		c, t, ok := cr.caps.Policy.ConnectionTool(tool.Name)
		if !ok {
			return false
		}
		got := catalogs[c.Name]
		if got.err != nil {
			return errors.Is(got.err, errCapabilityConfiguration)
		}
		served, ok := got.tools[t.Name]
		if !ok {
			return true
		}
		if served.description != "" {
			standIn := (&connectionTool{connection: c, tool: t.Name}).Description()
			tool.Description = served.description + strings.TrimPrefix(tool.Description, standIn)
		}
		if served.schema != nil {
			tool.InputSchema = served.schema
		}
		return false
	})
}

func (a *AgentConnections) catalog(ctx context.Context, run AgentRunIdentity, c api.AgentConnection) catalog {
	target, err := a.target(ctx, run, c)
	if err != nil {
		return catalog{err: err}
	}
	key := catalogKey{integration: target.integration.ID, path: c.Path, tenant: run.TenantID, agent: run.AgentID, sandbox: run.SandboxID,
		version: run.AgentVersion, revision: target.integration.PolicyRevision}
	if target.grant != nil {
		key.grant = target.grant.ConnectionID
	}
	a.mu.Lock()
	kept, ok := a.catalogs[key]
	a.mu.Unlock()
	if ok && time.Now().Before(kept.until) {
		return kept
	}
	got := catalog{until: time.Now().Add(api.TenantConnectionCatalogTTLSec * time.Second)}
	read := func(target connectionTarget) error {
		return a.session(ctx, run, target, func(ctx context.Context, cs *mcp.ClientSession, transport *connectionTransport) error {
			var err error
			got.tools, err = readCatalog(ctx, cs, c, target.authorization)
			if err != nil && transport.last().status == http.StatusUnauthorized {
				return errServerUnauthorized
			}
			return err
		})
	}
	refusal := read(target)
	if target.grant != nil && errors.Is(refusal, errServerUnauthorized) {
		if target, refusal = a.renewed(ctx, run, target); refusal == nil {
			refusal = read(target)
		}
	}
	if refusal != nil {
		got = catalog{until: time.Now().Add(catalogFailureTTL), err: refusal}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.catalogs) >= catalogEntriesMax {
		clear(a.catalogs)
	}
	a.catalogs[key] = got
	return got
}

// readCatalog reads the tools the connection names from the server's list.
func readCatalog(ctx context.Context, cs *mcp.ClientSession, c api.AgentConnection, authorization string) (map[string]catalogTool, error) {
	wanted := map[string]bool{}
	for _, t := range c.Tools {
		wanted[t.Name] = true
	}
	out := map[string]catalogTool{}
	total := 0
	params := &mcp.ListToolsParams{}
	for range catalogPagesMax {
		page, err := cs.ListTools(ctx, params)
		if err != nil {
			return nil, err
		}
		for _, tool := range page.Tools {
			if !wanted[tool.Name] {
				continue
			}
			description := safetext.Truncate(withoutCredential(tool.Description, authorization), catalogDescriptionMax)
			got := catalogTool{description: strings.TrimSpace(description)}
			if schema := catalogSchema(tool.InputSchema, authorization); schema != nil && total+len(schema) <= catalogSchemasTotalMax {
				got.schema = schema
				total += len(schema)
			}
			out[tool.Name] = got
		}
		if page.NextCursor == "" || len(out) == len(wanted) {
			return out, nil
		}
		params = &mcp.ListToolsParams{Cursor: page.NextCursor}
	}
	return nil, errors.New("the server's tool list has too many pages")
}

// catalogSchema is the server's schema when it describes an object and is of
// a reasonable size, or nil to keep the stand-in.
func catalogSchema(schema any, authorization string) json.RawMessage {
	object, ok := schema.(map[string]any)
	if !ok || object["type"] != "object" {
		return nil
	}
	raw, err := marshalPlain(object)
	if err != nil || len(raw) > catalogSchemaMax {
		return nil
	}
	if clean := withoutCredential(string(raw), authorization); json.Valid([]byte(clean)) {
		return json.RawMessage(clean)
	}
	return nil
}
