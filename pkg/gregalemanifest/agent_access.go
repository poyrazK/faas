// adr: 20261223120000
package gregalemanifest

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// AgentWebSearchConfig is where the web_search tool looks. Integration names
// an outbound integration of the account that holds the provider's key.
type AgentWebSearchConfig struct {
	AgentSearchProviderConfig `yaml:",inline"`
	Fallback                  *AgentSearchProviderConfig `yaml:"fallback,omitempty"`
	MaxResults                int                        `yaml:"max_results,omitempty"`
	AllowDomains              []string                   `yaml:"allow_domains,omitempty"`
	DenyDomains               []string                   `yaml:"deny_domains,omitempty"`
}

// AgentSearchProviderConfig is one search provider.
type AgentSearchProviderConfig struct {
	Provider    string `yaml:"provider"`
	Integration string `yaml:"integration"`
	Anonymous   bool   `yaml:"anonymous,omitempty"`
}

// AgentConnectionConfig is one MCP server the agent may call: the seller's
// own, through a named outbound integration, or a provider that each customer
// signs in to (ADR-20261027090017).
type AgentConnectionConfig struct {
	Name        string `yaml:"name"`
	Provider    string `yaml:"provider,omitempty"`
	Integration string `yaml:"integration,omitempty"`
	Path        string `yaml:"path,omitempty"`
	Trusted     bool   `yaml:"trusted,omitempty"`
	// Tools are the server's tools the agent may call. No other is offered.
	Tools []AgentConnectionToolConfig `yaml:"tools"`
}

// AgentConnectionToolConfig is one tool. Without a mode, a read-only tool is
// allowed and any other needs an approval.
type AgentConnectionToolConfig struct {
	Name     string `yaml:"name"`
	ReadOnly bool   `yaml:"read_only,omitempty"`
	Mode     string `yaml:"mode,omitempty"`
}

// AgentCallerToolConfig is one tool your own code runs (ADR-20261227160000
// §2). InputSchema is a JSON Schema, written as YAML.
type AgentCallerToolConfig struct {
	Name        string         `yaml:"name"`
	Description string         `yaml:"description"`
	InputSchema map[string]any `yaml:"input_schema,omitempty"`
	ReadOnly    bool           `yaml:"read_only,omitempty"`
	Trusted     bool           `yaml:"trusted,omitempty"`
	Mode        string         `yaml:"mode,omitempty"`
	// Timeout is a Go duration of whole seconds.
	Timeout string `yaml:"timeout,omitempty"`
}

// Tool is the declared tool as a capability policy holds it.
func (c AgentCallerToolConfig) Tool() (api.AgentCallerTool, error) {
	t := api.AgentCallerTool{Name: c.Name, Description: c.Description, ReadOnly: c.ReadOnly, Trusted: c.Trusted, Mode: c.Mode}
	if c.InputSchema != nil {
		raw, err := json.Marshal(c.InputSchema)
		if err != nil {
			return t, fmt.Errorf("caller_tools.%s.input_schema: %w", c.Name, err)
		}
		t.InputSchema = raw
	}
	if c.Timeout != "" {
		d, err := time.ParseDuration(c.Timeout)
		if err != nil || d < time.Second || d%time.Second != 0 {
			return t, fmt.Errorf("caller_tools.%s.timeout must be whole seconds, such as 30s or 5m", c.Name)
		}
		t.TimeoutSec = int(d / time.Second)
	}
	return t, nil
}

// AgentCallerTools are the declared tools, checked as far as the file alone
// shows.
func (a *AgentConfig) AgentCallerTools() ([]api.AgentCallerTool, error) {
	var out []api.AgentCallerTool
	for i, c := range a.CallerTools {
		if c.Name == "" || c.Description == "" {
			return nil, fmt.Errorf("caller_tools[%d] needs a name and a description", i)
		}
		if slices.ContainsFunc(out, func(t api.AgentCallerTool) bool { return t.Name == c.Name }) {
			return nil, fmt.Errorf("caller_tools: %q is declared twice", c.Name)
		}
		tool, err := c.Tool()
		if err != nil {
			return nil, err
		}
		out = append(out, tool)
	}
	return out, nil
}

// validateAccess checks taint_mode, web_search and connections as far as the
// file alone shows; the deploy checks the rest as the API does.
func (a *AgentConfig) validateAccess() error {
	if a.TaintMode != "" && a.TaintMode != api.AgentCapabilityApprove && a.TaintMode != api.AgentCapabilityDeny {
		return fmt.Errorf("taint_mode must be %s (the default) or %s", api.AgentCapabilityApprove, api.AgentCapabilityDeny)
	}
	if err := a.validateWebSearch(); err != nil {
		return err
	}
	if _, err := a.AgentCallerTools(); err != nil {
		return err
	}
	if _, problem := api.NormalizeAgentPrivate(a.Private.Access()); problem != nil {
		return errors.New(strings.ReplaceAll(problem.Detail, "capability_policy.", ""))
	}
	if err := a.validateMemory(); err != nil {
		return err
	}
	if len(a.Connections) > api.AgentPolicyConnectionsMax {
		return fmt.Errorf("connections: %d exceed the limit of %d per agent", len(a.Connections), api.AgentPolicyConnectionsMax)
	}
	seen := map[string]bool{}
	for i, c := range a.Connections {
		switch {
		case c.Name == "":
			return fmt.Errorf("connections[%d].name is required", i)
		case seen[c.Name]:
			return fmt.Errorf("connections: %q is declared twice", c.Name)
		case (c.Provider == "") == (c.Integration == ""):
			return fmt.Errorf("connections.%s: set provider, or the integration of your own MCP server", c.Name)
		case len(c.Tools) == 0:
			return fmt.Errorf("connections.%s.tools must list the tools the agent may call", c.Name)
		}
		seen[c.Name] = true
	}
	return a.validateToolRules()
}

func (a *AgentConfig) validateWebSearch() error {
	mode := a.Tools[api.AgentCapabilityWebSearch]
	used := mode != "" && mode != api.AgentCapabilityDeny
	if a.WebSearch == nil {
		if used {
			return errors.New("tools.web_search needs web_search: the provider and the integration that holds its key")
		}
		return nil
	}
	if !used {
		return errors.New("web_search does nothing unless tools allows or approves web_search")
	}
	for _, p := range []*AgentSearchProviderConfig{&a.WebSearch.AgentSearchProviderConfig, a.WebSearch.Fallback} {
		if p != nil && (p.Provider == "" || p.Integration == "") {
			return errors.New("web_search needs a provider and the name of its integration")
		}
	}
	return nil
}

// usable reports whether the agent may call a tool, of the gateway or of a
// connection, at least once approved.
func (a *AgentConfig) usable(tool string) bool {
	if mode := a.Tools[tool]; mode != "" {
		return mode != api.AgentCapabilityDeny
	}
	for _, c := range a.Connections {
		for _, t := range c.Tools {
			if (api.AgentConnection{Name: c.Name}).ToolName(t.Name) == tool {
				return t.Mode != api.AgentCapabilityDeny
			}
		}
	}
	if slices.ContainsFunc(a.CodeTools, func(t api.AgentCodeTool) bool { return t.Name == tool }) {
		return true
	}
	return slices.ContainsFunc(a.CallerTools, func(t AgentCallerToolConfig) bool {
		return t.Name == tool && t.Mode != api.AgentCapabilityDeny
	})
}
