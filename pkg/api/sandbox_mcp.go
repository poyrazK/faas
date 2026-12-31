package api

import (
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/lazyregexp"
	"github.com/onebox-faas/faas/pkg/outbound/routepolicy"
)

// A sandbox session's MCP gateway (ADR-20261231093237): one address inside
// the session that offers the tools its creator picked from the account's own
// MCP servers. The credentials stay outside the session.

const (
	// SandboxMCPURL is the gateway's address inside the session. It is
	// loopback: guest-init relays it to outboundd.
	SandboxMCPURL = "http://127.0.0.1:2774" + AgentCapabilityMCPPath
	// SandboxMCPSandboxHeader tells the account's MCP server which session a
	// call is from. outboundd sets it; a session cannot.
	SandboxMCPSandboxHeader = "Gregale-Sandbox"

	// CodeSandboxMCPDisabled: the gateway is not switched on for sessions of
	// this installation.
	CodeSandboxMCPDisabled = "sandbox_mcp_disabled"
	// CodeSandboxMCPIntegrationNotFound: mcp names an outbound integration
	// that is not an enabled one of the account with a stored credential.
	CodeSandboxMCPIntegrationNotFound = "sandbox_mcp_integration_not_found"
)

// SandboxMCP is what a session may call through the gateway.
type SandboxMCP struct {
	// URL is where a process in the session connects; the platform sets it.
	URL     string             `json:"url,omitempty"`
	Servers []SandboxMCPServer `json:"servers"`
	// CallsPerDay caps the session's tool calls in one UTC day, within the
	// plan's SandboxMCPCallsPerDayMax; 0 is the plan's.
	CallsPerDay int `json:"calls_per_day,omitempty"`
}

// SandboxMCPServer is one of the account's MCP servers. Integration is the
// outbound integration that holds its origin and sealed credential, and Path
// the server's path on it. The session sees each tool as <name>__<tool>, and
// no tool that is not listed.
type SandboxMCPServer struct {
	Name        string   `json:"name"`
	Integration string   `json:"integration"`
	Path        string   `json:"path"`
	Tools       []string `json:"tools"`
}

var (
	sandboxMCPNamePattern = lazyregexp.New(`^[a-z][a-z0-9-]{0,23}$`)
	sandboxMCPToolPattern = lazyregexp.New(`^[A-Za-z0-9_-]{1,64}$`)
)

const sandboxMCPPathMax = 512

// NormalizeSandboxMCP checks a create request's mcp; nil stays nil.
func NormalizeSandboxMCP(in *SandboxMCP, plan Plan) (*SandboxMCP, *Problem) {
	if in == nil {
		return nil, nil
	}
	ceiling := SandboxMCPCallsPerDayMax[plan.PlanIndex()]
	switch {
	case in.URL != "":
		return nil, ErrValidation("mcp.url is set by Gregale; leave it out")
	case len(in.Servers) == 0:
		return nil, ErrValidation("mcp.servers must name at least one MCP server")
	case len(in.Servers) > AgentPolicyConnectionsMax:
		return nil, ErrValidation(fmt.Sprintf("mcp.servers has %d entries; at most %d are allowed", len(in.Servers), AgentPolicyConnectionsMax))
	case in.CallsPerDay < 0:
		return nil, ErrValidation("mcp.calls_per_day must be positive, or omitted for the plan's maximum")
	case ceiling == 0:
		return nil, ErrAgentLimit(plan, "SandboxMCPCallsPerDayMax", 0, 1)
	case in.CallsPerDay > ceiling:
		return nil, ErrAgentLimit(plan, "SandboxMCPCallsPerDayMax", ceiling, in.CallsPerDay)
	}
	out := &SandboxMCP{CallsPerDay: in.CallsPerDay}
	seen := map[string]bool{}
	for i, server := range in.Servers {
		field := fmt.Sprintf("mcp.servers[%d]", i)
		if seen[server.Name] {
			return nil, ErrValidation(fmt.Sprintf("%s: %s is named twice", field, server.Name))
		}
		seen[server.Name] = true
		valid, problem := normalizeSandboxMCPServer(field, server)
		if problem != nil {
			return nil, problem
		}
		out.Servers = append(out.Servers, valid)
	}
	return out, nil
}

func normalizeSandboxMCPServer(field string, in SandboxMCPServer) (SandboxMCPServer, *Problem) {
	id, err := uuid.Parse(in.Integration)
	switch {
	case !sandboxMCPNamePattern.MatchString(in.Name):
		return in, ErrValidation(field + ".name must be 1 to 24 lowercase letters, digits and hyphens, starting with a letter")
	case err != nil:
		return in, ErrValidation(field + ".integration must be the ID of one of the account's outbound integrations")
	case !strings.HasPrefix(in.Path, "/") || len(in.Path) > sandboxMCPPathMax || !routepolicy.CanonicalPath(in.Path):
		return in, ErrValidation(field + ".path must be the MCP server's absolute path, such as /mcp, without a query")
	case len(in.Tools) == 0:
		return in, ErrValidation(field + ".tools must list the tools the session may call")
	case len(in.Tools) > AgentPolicyConnectionToolsMax:
		return in, ErrValidation(fmt.Sprintf("%s.tools has %d entries; at most %d are allowed", field, len(in.Tools), AgentPolicyConnectionToolsMax))
	}
	out := SandboxMCPServer{Name: in.Name, Integration: id.String(), Path: in.Path}
	seen := map[string]bool{}
	for i, tool := range in.Tools {
		name := AgentConnection{Name: in.Name}.ToolName(tool)
		switch {
		case !sandboxMCPToolPattern.MatchString(tool):
			return in, ErrValidation(fmt.Sprintf("%s.tools[%d] must be 1 to 64 letters, digits, underscores and hyphens", field, i))
		case len(name) > AgentConnectionToolNameMax:
			return in, ErrValidation(fmt.Sprintf("%s.tools[%d]: %s is longer than %d characters; use a shorter server name", field, i, name, AgentConnectionToolNameMax))
		case seen[tool]:
			return in, ErrValidation(fmt.Sprintf("%s.tools[%d]: %s is named twice", field, i, tool))
		}
		seen[tool] = true
		out.Tools = append(out.Tools, tool)
	}
	return out, nil
}

// Policy is the gateway policy the session's calls run under. A listed tool
// is allowed outright: nobody waits to approve a session's call, and outside
// content reaches a session in ways the gateway does not see, so its results
// change nothing here.
func (m *SandboxMCP) Policy(plan Plan) *AgentCapabilityPolicy {
	budget := SandboxMCPCallsPerDayMax[plan.PlanIndex()]
	if m.CallsPerDay > 0 {
		budget = min(budget, m.CallsPerDay)
	}
	out := &AgentCapabilityPolicy{Budgets: &AgentCapabilityBudgets{ToolCalls: budget}, Data: &AgentCapabilityData{}}
	for _, server := range m.Servers {
		c := AgentConnection{Name: server.Name, Integration: server.Integration, Path: server.Path, Trusted: true}
		for _, tool := range server.Tools {
			c.Tools = append(c.Tools, AgentConnectionTool{Name: tool, ReadOnly: true, Mode: AgentCapabilityAllow})
		}
		out.Data.Connections = append(out.Data.Connections, c)
	}
	return out
}
