// adr: 20261215203446
package toolregistry

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/agentmcp"
	"github.com/onebox-faas/faas/pkg/agentmcp/mcpdb"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/toolconnection"
	"github.com/onebox-faas/faas/pkg/toolgrant"
	"github.com/onebox-faas/faas/pkg/toolpublication"
)

type hostedStore interface {
	state.ToolOAuthConnectionStore
	ManagedRealtimeEndpointByID(context.Context, string) (state.ManagedRealtimeEndpoint, error)
	BeginHostedMCPRenewal(context.Context, mcpdb.BindingParams, string, string) (state.ToolOAuthConnectionClaim, error)
}

// HostedMCP runs inside the private executor. Neither agent code nor an
// arbitrary account Run can obtain a refresh token or dispatch a raw RPC.
type HostedMCP struct {
	e     *PrivateExecutor
	store hostedStore
	pool  *pgxpool.Pool
	q     *mcpdb.Queries
	live  func(context.Context, agentmcp.Thread) bool
}

func (e *PrivateExecutor) HostedMCP(pool *pgxpool.Pool, live func(context.Context, agentmcp.Thread) bool) *HostedMCP {
	store, ok := e.store.(hostedStore)
	if !ok || !e.opts.Enabled || e.opts.HTTP == nil || e.opts.ConnectionRecipients == nil || e.opts.ConnectionIdentities == nil || pool == nil || live == nil {
		return nil
	}
	return &HostedMCP{e: e, store: store, pool: pool, q: mcpdb.New(), live: live}
}

func (h *HostedMCP) connection(ctx context.Context, ref mcpdb.BindingParams, digest string) (api.ToolOAuthConnectionRecord, error) {
	c, err := h.store.GetToolOAuthConnection(ctx, ref.AccountID.String(), ref.ConnectionID.String())
	r := c.Record
	if err != nil || !r.Intent.Guided || r.Generation < 1 || r.AccountID != ref.AccountID.String() || r.ID != ref.ConnectionID.String() ||
		r.BindingSHA256 != digest || connectionAuthority(ctx, h.e.store, c) != nil {
		return r, state.ErrNotFound
	}
	ep, err := h.store.ManagedRealtimeEndpointByID(ctx, ref.EndpointID.String())
	if err != nil || !ep.Enabled || ep.AccountID != r.AccountID || ep.AppID != r.AppID {
		return r, state.ErrNotFound
	}
	u, err := url.Parse(r.Intent.Resource)
	if err != nil || u.RawPath != "" || !api.ValidMCPProbeEndpointPath(u.Path) || u.String() != r.Intent.Resource {
		return r, state.ErrNotFound
	}
	switch toolconnection.View(r, c.LeaseUntil, time.Now()).State {
	case "ready", "refresh_required", "refreshing":
		return r, nil
	default:
		return r, state.ErrToolOAuthReconnect
	}
}

// Bind requires the owner to supply the binding digest shown by the guided
// connection command. Changing either the inbox or names needs a new ID.
func (h *HostedMCP) Bind(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	if !connectionOwnerAccess(w, r, acct, h.e.store) {
		return
	}
	var body api.AgentMCPOAuthBinding
	id := r.PathValue("id")
	if !toolgrant.ValidID(id) || !toolgrant.ValidID(acct.ID) || httpkit.DecodeJSONSized(r, &body, api.ToolOAuthConnectionIntentMaxBytes) != nil ||
		!toolgrant.ValidID(body.EndpointID) || !toolpublication.ValidID(body.BindingSHA256) || len(body.Tools) == 0 || len(body.Tools) > api.AgentMCPToolsMax {
		api.WriteProblem(w, api.ErrValidation("Provide the connection and endpoint UUIDs, binding_sha256 and between 1 and 32 exact tool names."))
		return
	}
	slices.Sort(body.Tools)
	for i, name := range body.Tools {
		if !api.ValidMCPBillingName(name) || i > 0 && body.Tools[i-1] == name {
			api.WriteProblem(w, api.ErrValidation("Each tool must have a valid, unique MCP name."))
			return
		}
	}
	ref := mcpdb.BindingParams{AccountID: uuid.MustParse(acct.ID), ConnectionID: uuid.MustParse(id), EndpointID: uuid.MustParse(body.EndpointID)}
	if _, err := h.connection(r.Context(), ref, body.BindingSHA256); err != nil {
		connectionRespond(w, nil, err)
		return
	}
	_, err := h.q.Bind(r.Context(), h.pool, mcpdb.BindParams{AccountID: ref.AccountID, ConnectionID: ref.ConnectionID, EndpointID: ref.EndpointID, BindingSha256: body.BindingSHA256, Tools: body.Tools})
	if errors.Is(err, pgx.ErrNoRows) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeValidation, "Connection already bound", "Changing the inbox or tools requires a new OAuth connection."))
		return
	}
	if err == nil && h.e.opts.Audit != nil {
		h.e.opts.Audit(r.Context(), "agent_mcp.bound", acct.ID, map[string]any{"connection_id": id, "endpoint_id": body.EndpointID})
	}
	connectionRespond(w, body, err)
}

func (h *HostedMCP) Invoke(ctx context.Context, t agentmcp.Thread, r agentmcp.Request) (any, error) {
	if !toolgrant.ValidID(t.Account) || !toolgrant.ValidID(t.Endpoint) || !h.live(ctx, t) {
		return nil, state.ErrNotFound
	}
	work, cancel := context.WithTimeout(ctx, api.ToolOAuthRefreshTimeout*2)
	defer cancel()
	ref := mcpdb.BindingParams{AccountID: uuid.MustParse(t.Account), EndpointID: uuid.MustParse(t.Endpoint)}
	switch r.Operation {
	case agentmcp.ListOAuth:
		return h.list(work, ref, r.After)
	case agentmcp.Status:
		return h.receipt(work, t, r.Action)
	case agentmcp.ListActions, agentmcp.Propose:
	default:
		return nil, state.ErrInvalidArgument
	}
	if !toolgrant.ValidID(r.Connection) {
		return nil, state.ErrInvalidArgument
	}
	ref.ConnectionID = uuid.MustParse(r.Connection)
	b, err := h.q.Binding(work, h.pool, ref)
	if err != nil {
		return nil, state.ErrNotFound
	}
	record, err := h.connection(work, ref, b.BindingSha256)
	if err != nil {
		return nil, err
	}
	if r.Operation == agentmcp.ListActions && r.Name == "" {
		return toolNames(b.Tools, r.After)
	}
	if !slices.Contains(b.Tools, r.Name) {
		return nil, state.ErrNotFound
	}
	if r.Operation == agentmcp.Propose {
		return h.propose(work, t, r, ref, record)
	}
	tool, _, err := h.inspect(work, t, ref, record, r.Name, nil)
	if err != nil {
		return nil, err
	}
	return map[string]any{"name": r.Name, "inputSchema": tool.InputSchema, "approval_required": true}, nil
}

func (h *HostedMCP) list(ctx context.Context, ref mcpdb.BindingParams, after string) (any, error) {
	if after != "" && !toolgrant.ValidID(after) {
		return nil, state.ErrInvalidArgument
	}
	if after != "" {
		ref.ConnectionID = uuid.MustParse(after)
	}
	const size = api.AgentMCPConnectionsPage
	rows, err := h.q.ListBindings(ctx, h.pool, mcpdb.ListBindingsParams{AccountID: ref.AccountID, EndpointID: ref.EndpointID, ConnectionID: ref.ConnectionID, Limit: size + 1})
	if err != nil {
		return nil, err
	}
	ids := []string{}
	for _, b := range rows[:min(len(rows), size)] {
		ref.ConnectionID = b.ConnectionID
		if _, err := h.connection(ctx, ref, b.BindingSha256); err == nil {
			ids = append(ids, b.ConnectionID.String())
		}
	}
	out := map[string]any{"connection_ids": ids, "approval_required": true}
	if len(rows) > size {
		out["next_after"] = rows[size-1].ConnectionID.String()
	}
	return out, nil
}

func toolNames(names []string, after string) (map[string]any, error) {
	if after != "" {
		i, ok := slices.BinarySearch(names, after)
		if !ok {
			return nil, state.ErrInvalidArgument
		}
		names = names[i+1:]
	}
	const size = api.AgentMCPConnectionsPage
	out := map[string]any{"tools": names[:min(len(names), size)], "approval_required": true}
	if len(names) > size {
		out["next_after"] = names[size-1]
	}
	return out, nil
}

// Only the dashboard's one-shot claim passes a non-nil dispatch. Discovery
// cannot turn into tools/call based on input or a provider hint.
func (h *HostedMCP) inspect(ctx context.Context, t agentmcp.Thread, ref mcpdb.BindingParams, record api.ToolOAuthConnectionRecord, name string, dispatch *proposal) (agentmcp.Tool, api.ToolInvocationOutcome, error) {
	var tool agentmcp.Tool
	var result api.ToolInvocationOutcome
	release, err := h.e.reserve()
	if err != nil {
		return tool, result, err
	}
	defer release()
	claim, err := h.store.BeginHostedMCPRenewal(ctx, ref, name, record.BindingSHA256)
	if err != nil {
		return tool, result, err
	}
	access, err := h.e.useConnectionClaim(ctx, t.Account, claim)
	if err != nil {
		return tool, result, err
	}
	current, err := h.store.GetToolOAuthConnection(ctx, t.Account, record.ID)
	generation := claim.Connection.Record.Generation
	if claim.Fresh {
		generation++
	}
	if err != nil || current.Record.RevokedAt != nil || current.Record.Generation != generation {
		return tool, result, state.ErrNotFound
	}
	secrets, err := h.e.connectionSensitiveValues(ctx, current)
	if err != nil {
		return tool, result, err
	}
	live := func(ctx context.Context) bool {
		if !h.live(ctx, t) || access.expiresAt == nil || !time.Now().Before(*access.expiresAt) {
			return false
		}
		active, e := h.connection(ctx, ref, record.BindingSHA256)
		return e == nil && active.Generation == current.Record.Generation && active.State == "ready"
	}
	client := agentmcp.NewOAuthClient(h.e.opts.HTTP, record.Intent.Resource, access.token, secrets, live)
	tool, err = client.Inspect(ctx, name)
	if err != nil || dispatch == nil {
		return tool, result, err
	}
	if dispatch.ToolDigest != tool.Digest || !live(ctx) {
		return tool, result, state.ErrConflict
	}
	actionID := uuid.MustParse(dispatch.ID)
	callCtx, cancel, err := h.dispatchContext(ctx, ref.AccountID, actionID, true)
	if err != nil {
		return tool, result, err
	}
	defer cancel()
	finalCheck := func(ctx context.Context) bool {
		allowed, err := h.q.DispatchAllowed(ctx, h.pool, mcpdb.DispatchAllowedParams{
			AccountID: ref.AccountID, ActionID: actionID, ConnectionID: ref.ConnectionID, EndpointID: ref.EndpointID,
			BindingSha256: dispatch.Binding, ToolName: name, Generation: current.Record.Generation,
			ThreadID: t.ThreadID, IssuedAt: pgtype.Timestamptz{Time: t.IssuedAt, Valid: true}, DispatchSeconds: hostedMCPDispatchSeconds,
		})
		return err == nil && allowed
	}
	return tool, client.CallBefore(ctx, callCtx, name, dispatch.Arguments, finalCheck), nil
}
