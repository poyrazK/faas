package mcpmanagement

// Sharing sandbox tools and watching their use (ADR-20261218142233
// amendment 3): the owner's call history, and grants to other accounts and
// orgs. A grant lets others spend the owner's money, so apid asks a person
// first under the billing approval category; the tools here only relay it.

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
)

type listSandboxToolCallsArgs struct {
	Name   string `json:"name" jsonschema:"One of this account's own tools"`
	Caller string `json:"caller,omitempty" jsonschema:"Only this grantee's calls: the email or org slug its grant names, or me for this account's own"`
	State  string `json:"state,omitempty" jsonschema:"Only calls in this state: queued, running, succeeded or failed"`
	Limit  int    `json:"limit,omitempty" jsonschema:"Calls per page, 1 to 200; default 50"`
	Cursor string `json:"cursor,omitempty" jsonschema:"next_cursor of the page before"`
}

type sandboxToolOwnArgs struct {
	Name string `json:"name" jsonschema:"One of this account's own tools"`
}

type grantSandboxToolArgs struct {
	Name            string `json:"name" jsonschema:"One of this account's own tools"`
	Grantee         string `json:"grantee" jsonschema:"Who may call it: an account's email or an org's slug"`
	CallsPerDay     int    `json:"calls_per_day" jsonschema:"The most calls a day the grantee may make; this account pays for their sandbox time"`
	MinVersion      int    `json:"min_version,omitempty" jsonschema:"First version the grantee may call; default 1"`
	MaxVersion      int    `json:"max_version,omitempty" jsonschema:"Last version the grantee may call; default every later one"`
	ExpiresInDays   int    `json:"expires_in_days,omitempty" jsonschema:"How long the grant lasts, 1 to 365; default 30"`
	PriceMillicents *int64 `json:"price_millicents,omitempty" jsonschema:"What this grantee pays per succeeded call in USD millicents (100000 is one dollar), instead of the version's price; 0 is free"`
}

type revokeSandboxToolGrantArgs struct {
	Name    string `json:"name" jsonschema:"One of this account's own tools"`
	GrantID string `json:"grant_id" jsonschema:"Grant ID, from gregale_list_sandbox_tool_grants"`
}

func registerSandboxToolSharing(s *mcp.Server, m *management) {
	register(s, m, listSandboxToolCallsTool, "List the calls of one of this account's sandbox tools over the last 7 days, newest first: who made each, its state, error code, duration and charge. The first page has the totals. Read one call's result with gregale_get_sandbox_tool_call.", m.listSandboxToolCalls)
	register(s, m, listSandboxToolGrantsTool, "List who may call one of this account's sandbox tools: each live grant's grantee, versions, daily call cap, price and expiry.", m.listSandboxToolGrants)
	if !m.sandboxWrites() {
		return
	}
	registerTool(s, m, grantSandboxToolTool, "Let another account or org call one of this account's sandbox tools. This account pays for the calls' sandbox time, so a person approves first unless the connection turned billing approvals off: on approval_required follow recovery, then repeat this call unchanged. Granting the same grantee again replaces its grant.", false, m.grantSandboxTool)
	registerTool(s, m, revokeSandboxToolGrantTool, "Revoke one grant of a sandbox tool, so its grantee can no longer call it. Calls already queued still run.", false, m.revokeSandboxToolGrant)
}

// validateOwnSandboxTool refuses OWNER.NAME: only a tool's owner sees its
// history and grants.
func validateOwnSandboxTool(name string) error {
	if !api.ValidSandboxToolName(name) {
		return invalid("invalid_argument", "name must be one of this account's own tools, not OWNER.NAME")
	}
	return nil
}

func (m *management) listSandboxToolCalls(ctx context.Context, a listSandboxToolCallsArgs) (any, error) {
	if err := validateOwnSandboxTool(a.Name); err != nil {
		return nil, err
	}
	return m.client.ListSandboxToolCalls(ctx, a.Name, api.ListSandboxToolCallsQuery{Caller: a.Caller, State: a.State,
		Limit: a.Limit, Cursor: a.Cursor})
}

func (m *management) listSandboxToolGrants(ctx context.Context, a sandboxToolOwnArgs) (any, error) {
	if err := validateOwnSandboxTool(a.Name); err != nil {
		return nil, err
	}
	return m.client.ListSandboxToolGrants(ctx, a.Name)
}

func (m *management) grantSandboxTool(ctx context.Context, a grantSandboxToolArgs) (any, error) {
	if err := validateOwnSandboxTool(a.Name); err != nil {
		return nil, err
	}
	g, err := m.client.GrantSandboxTool(ctx, a.Name, api.GrantSandboxToolRequest{Grantee: a.Grantee, MinVersion: a.MinVersion,
		MaxVersion: a.MaxVersion, CallsPerDay: a.CallsPerDay, ExpiresInDays: a.ExpiresInDays, PriceMillicents: a.PriceMillicents})
	if err != nil {
		return nil, err
	}
	return map[string]any{"grant": g, "next": "The grantee calls the tool as OWNER." + a.Name +
		", where OWNER is this account's personal org slug; its sandbox tool list shows the full name."}, nil
}

func (m *management) revokeSandboxToolGrant(ctx context.Context, a revokeSandboxToolGrantArgs) (any, error) {
	if err := validateOwnSandboxTool(a.Name); err != nil {
		return nil, err
	}
	if err := validateSegment(a.GrantID, "grant_id"); err != nil {
		return nil, err
	}
	if err := m.client.RevokeSandboxToolGrant(ctx, a.Name, a.GrantID); err != nil {
		return nil, err
	}
	return map[string]any{"revoked": true, "grant_id": a.GrantID}, nil
}
