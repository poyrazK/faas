package agents

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/outbound/routepolicy"
	"github.com/onebox-faas/faas/pkg/tenantoauth"
)

var (
	// A connection's name holds no underscore, so <connection>__<tool>
	// splits one way only.
	connectionNamePattern = regexp.MustCompile(`^[a-z](?:[a-z0-9-]{0,22}[a-z0-9])?$`)
	// What model providers accept in a tool's name.
	connectionToolPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

const connectionPathMax = 1024

// validConnections checks capability_policy.data (ADR-20261027090017
// amendment 1). Whether an integration can serve its connection is checked
// in the version's transaction.
func validConnections(in *api.AgentCapabilityData) (*api.AgentCapabilityData, *api.Problem) {
	if in == nil || len(in.Connections) == 0 {
		return nil, nil
	}
	if len(in.Connections) > api.AgentPolicyConnectionsMax {
		return nil, api.ErrValidation(fmt.Sprintf("capability_policy.data.connections has %d entries; at most %d are allowed",
			len(in.Connections), api.AgentPolicyConnectionsMax))
	}
	out := &api.AgentCapabilityData{}
	seen := map[string]bool{}
	for i, c := range in.Connections {
		field := fmt.Sprintf("capability_policy.data.connections[%d]", i)
		if !connectionNamePattern.MatchString(c.Name) {
			return nil, api.ErrValidation(field + ".name must be 1 to 24 lowercase letters, digits and hyphens, starting with a letter")
		}
		if seen[c.Name] {
			return nil, api.ErrValidation(fmt.Sprintf("%s: %s is named twice", field, c.Name))
		}
		seen[c.Name] = true
		valid, problem := validConnection(field, c)
		if problem != nil {
			return nil, problem
		}
		out.Connections = append(out.Connections, valid)
	}
	return out, nil
}

func validConnection(field string, c api.AgentConnection) (api.AgentConnection, *api.Problem) {
	out, problem := validConnectionServer(field, c)
	if problem != nil {
		return c, problem
	}
	switch {
	case len(c.Tools) == 0:
		return c, api.ErrValidation(field + ".tools must list the tools a run may call")
	case len(c.Tools) > api.AgentPolicyConnectionToolsMax:
		return c, api.ErrValidation(fmt.Sprintf("%s.tools has %d entries; at most %d are allowed", field, len(c.Tools), api.AgentPolicyConnectionToolsMax))
	}
	seen := map[string]bool{}
	for i, t := range c.Tools {
		tool := fmt.Sprintf("%s.tools[%d]", field, i)
		switch {
		case !connectionToolPattern.MatchString(t.Name):
			return c, api.ErrValidation(tool + ".name must be 1 to 64 letters, digits, underscores and hyphens")
		case len(c.ToolName(t.Name)) > api.AgentConnectionToolNameMax:
			return c, api.ErrValidation(fmt.Sprintf("%s: %s is longer than %d characters; use a shorter connection name", tool,
				c.ToolName(t.Name), api.AgentConnectionToolNameMax))
		case seen[t.Name]:
			return c, api.ErrValidation(fmt.Sprintf("%s: %s is named twice", tool, t.Name))
		case t.Mode != "" && t.Mode != api.AgentCapabilityAllow && t.Mode != api.AgentCapabilityApprove && t.Mode != api.AgentCapabilityDeny:
			return c, api.ErrValidation(fmt.Sprintf("%s.mode must be %q, %q or %q", tool,
				api.AgentCapabilityAllow, api.AgentCapabilityApprove, api.AgentCapabilityDeny))
		}
		seen[t.Name] = true
		out.Tools = append(out.Tools, t)
	}
	return out, nil
}

// validConnectionServer checks which server a connection names: a provider,
// reached with what the run's own tenant connected, or the seller's own.
func validConnectionServer(field string, c api.AgentConnection) (api.AgentConnection, *api.Problem) {
	if c.Provider != "" {
		_, known := tenantoauth.ByID(c.Provider)
		switch {
		case !known:
			return c, api.ErrValidation(field + ".provider must be one of: " + strings.Join(tenantoauth.IDs(), ", "))
		case c.Integration != "" || c.Path != "":
			return c, api.ErrValidation(field + " names a provider, so it takes no integration and no path")
		case c.Trusted:
			return c, api.ErrValidation(field + ".trusted is only for your own MCP server; other people write what a provider returns")
		}
		return api.AgentConnection{Name: c.Name, Provider: c.Provider}, nil
	}
	id, err := uuid.Parse(c.Integration)
	switch {
	case err != nil:
		return c, api.ErrValidation(field + ".integration must be the ID of one of the account's outbound integrations")
	case !strings.HasPrefix(c.Path, "/") || len(c.Path) > connectionPathMax || !routepolicy.CanonicalPath(c.Path):
		return c, api.ErrValidation(field + ".path must be the MCP server's absolute path, such as /mcp, without a query")
	}
	return api.AgentConnection{Name: c.Name, Integration: id.String(), Path: c.Path, Trusted: c.Trusted}, nil
}
