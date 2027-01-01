package sandboxes

import (
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// mcpAccess admits a session's MCP servers (ADR-20261231093237). The session
// then acts with credentials the account stored, so its caller needs what
// creating an agent on the same servers needs: the personal account and the
// deploy:write scope. A key for sandboxes alone is refused.
func (h *Handler) mcpAccess(r *http.Request, acct state.Account, in *api.SandboxMCP, a *agentstore.SandboxAdmission) *api.Problem {
	if in == nil {
		return nil
	}
	if !h.MCP {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeSandboxMCPDisabled, "Sandbox MCP servers are off",
			"mcp is not on for this installation yet")
	}
	mcp, problem := api.NormalizeSandboxMCP(in, acct.Plan)
	if problem != nil {
		return problem
	}
	if !a.AppReadAllowed || !middleware.HasScope(r, api.ScopesDeployWriteSurface...) {
		return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Sandbox MCP access denied",
			"mcp lets the session use credentials stored in your account, so it needs your personal account and the deploy:write and apps:read scopes")
	}
	if _, key, _ := middleware.AccountFromContext(r); key != nil {
		a.CLIAppIssuerKeyID = key.ID
	}
	a.MCP = mcp
	return nil
}

// mcpStoreProblem maps the store's refusal of an MCP server, nil for any
// other error.
func mcpStoreProblem(err error) *api.Problem {
	var integration *agentstore.SandboxMCPIntegrationError
	if !errors.As(err, &integration) {
		return nil
	}
	return api.NewProblem(http.StatusNotFound, api.CodeSandboxMCPIntegrationNotFound, "Integration not found",
		"mcp server "+integration.Server+" names integration "+integration.Integration+", which is not an enabled outbound integration of your account with a stored credential that allows POST to the path; AI provider integrations are not MCP servers")
}

// mcpView adds the address to use inside the session.
func mcpView(m *api.SandboxMCP) *api.SandboxMCP {
	if m == nil {
		return nil
	}
	return &api.SandboxMCP{URL: api.SandboxMCPURL, Servers: m.Servers, CallsPerDay: m.CallsPerDay}
}
