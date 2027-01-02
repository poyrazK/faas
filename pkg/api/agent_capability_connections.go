package api

import "strings"

// Connections a version's capability policy names (ADR-20261027090017
// amendment 1): MCP servers whose listed tools a run may call through the
// capability gateway, each under the name <connection>__<tool>.

const (
	// AgentConnectionToolSeparator joins a connection's name and a tool's
	// into the name a run sees. A connection's name holds no underscore, so
	// the first separator always ends it.
	AgentConnectionToolSeparator = "__"
	// AgentConnectionToolNameMax bounds the joined name: what harnesses,
	// approvals and decision rows accept.
	AgentConnectionToolNameMax = 64

	// AgentConnectionTenantHeader and AgentConnectionRunHeader tell the
	// seller's own MCP server which customer and run a call is for.
	// outboundd sets them from the run's lease; a run cannot.
	AgentConnectionTenantHeader = "Gregale-Tenant"
	AgentConnectionRunHeader    = "Gregale-Run"
)

// AgentCapabilityData is capability_policy.data.
type AgentCapabilityData struct {
	Connections []AgentConnection `json:"connections,omitempty"`
}

// AgentConnection is one MCP server a version may call. Integration is the
// account's outbound integration that holds the server's origin and sealed
// credential, and Path the server's path on it. Trusted says that nothing
// the server returns was written by an outsider, so its results do not
// taint the run.
type AgentConnection struct {
	Name        string                `json:"name"`
	Provider    string                `json:"provider,omitempty"`
	Integration string                `json:"integration,omitempty"`
	Path        string                `json:"path,omitempty"`
	Trusted     bool                  `json:"trusted,omitempty"`
	Tools       []AgentConnectionTool `json:"tools"`
}

// AgentConnectionTool offers one of the server's tools. ReadOnly is the
// seller's statement that the tool changes nothing; the server's own hint
// is never read. Mode overrides the default.
type AgentConnectionTool struct {
	Name     string `json:"name"`
	ReadOnly bool   `json:"read_only,omitempty"`
	Mode     string `json:"mode,omitempty"`
}

// EffectiveMode is the tool's mode: the one set, or allow for a read-only
// tool and approve for any other.
func (t AgentConnectionTool) EffectiveMode() string {
	switch {
	case t.Mode != "":
		return t.Mode
	case t.ReadOnly:
		return AgentCapabilityAllow
	}
	return AgentCapabilityApprove
}

// ToolName is the name a run calls the connection's tool by.
func (c AgentConnection) ToolName(tool string) string {
	return c.Name + AgentConnectionToolSeparator + tool
}

// Connections are the connections the policy names.
func (p *AgentCapabilityPolicy) Connections() []AgentConnection {
	if p == nil || p.Data == nil {
		return nil
	}
	return p.Data.Connections
}

// ConnectionTool finds the connection tool a run calls by name.
func (p *AgentCapabilityPolicy) ConnectionTool(name string) (AgentConnection, AgentConnectionTool, bool) {
	connection, tool, ok := strings.Cut(name, AgentConnectionToolSeparator)
	if !ok {
		return AgentConnection{}, AgentConnectionTool{}, false
	}
	for _, c := range p.Connections() {
		if c.Name != connection {
			continue
		}
		for _, t := range c.Tools {
			if t.Name == tool {
				return c, t, true
			}
		}
	}
	return AgentConnection{}, AgentConnectionTool{}, false
}

// ListedTools are the names of every tool a run may call under the policy,
// allowed or once approved.
func (p *AgentCapabilityPolicy) ListedTools() []string {
	if p == nil {
		return nil
	}
	var out []string
	for _, t := range p.Tools {
		if p.Lists(t.Name) {
			out = append(out, t.Name)
		}
	}
	for _, c := range p.Connections() {
		for _, t := range c.Tools {
			if name := c.ToolName(t.Name); p.Lists(name) {
				out = append(out, name)
			}
		}
	}
	for _, t := range p.CallerTools {
		if p.Lists(t.Name) {
			out = append(out, t.Name)
		}
	}
	for _, t := range p.CodeTools {
		if p.Lists(t.Name) {
			out = append(out, t.Name)
		}
	}
	return out
}
