// adr: 20261228090000
package gregalemanifest

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
)

// AgentToolRuleConfig changes the mode of the calls whose arguments meet
// every condition of When.
type AgentToolRuleConfig struct {
	Tool   string                     `yaml:"tool"`
	When   []AgentToolConditionConfig `yaml:"when"`
	Mode   string                     `yaml:"mode"`
	Reason string                     `yaml:"reason,omitempty"`
}

// AgentToolConditionConfig compares one argument of a call.
type AgentToolConditionConfig struct {
	Argument string `yaml:"argument"`
	Op       string `yaml:"op"`
	Value    any    `yaml:"value"`
}

// AgentToolLimitConfig bounds one run's use of a tool.
type AgentToolLimitConfig struct {
	Tool   string              `yaml:"tool"`
	Calls  int                 `yaml:"calls,omitempty"`
	Sum    *AgentToolSumConfig `yaml:"sum,omitempty"`
	Over   string              `yaml:"over,omitempty"`
	Reason string              `yaml:"reason,omitempty"`
}

// AgentToolSumConfig adds up a number argument. Max keeps the text of the
// YAML value, so an amount never passes through a float.
type AgentToolSumConfig struct {
	Argument string `yaml:"argument"`
	Max      string `yaml:"max"`
}

// AgentMemoryConfig names the model that reads a finished run for facts.
// Provider is a key of Models, and may be left out when there is one.
type AgentMemoryConfig struct {
	Provider string `yaml:"provider,omitempty"`
	Model    string `yaml:"model"`
}

// AgentToolRules are the declared rules and limits as a policy holds them.
func (a *AgentConfig) AgentToolRules() ([]api.AgentToolRule, []api.AgentToolLimit, error) {
	var rules []api.AgentToolRule
	for i, r := range a.ToolRules {
		rule := api.AgentToolRule{Tool: r.Tool, Mode: r.Mode, Reason: r.Reason}
		for _, c := range r.When {
			value, err := json.Marshal(c.Value)
			if err != nil || c.Value == nil {
				return nil, nil, fmt.Errorf("tool_rules[%d]: the value of %s must be text, a number, true, false or a list", i, c.Argument)
			}
			rule.When = append(rule.When, api.AgentToolCondition{Argument: c.Argument, Op: c.Op, Value: value})
		}
		rules = append(rules, rule)
	}
	var limits []api.AgentToolLimit
	for i, l := range a.ToolLimits {
		limit := api.AgentToolLimit{Tool: l.Tool, Calls: l.Calls, Over: l.Over, Reason: l.Reason}
		if l.Sum != nil {
			if !json.Valid([]byte(l.Sum.Max)) {
				return nil, nil, fmt.Errorf("tool_limits[%d].sum.max must be a number", i)
			}
			limit.Sum = &api.AgentToolSum{Argument: l.Sum.Argument, Max: json.Number(l.Sum.Max)}
		}
		limits = append(limits, limit)
	}
	return rules, limits, nil
}

// SetToolRules writes rules and limits as the file declares them.
func (a *AgentConfig) SetToolRules(rules []api.AgentToolRule, limits []api.AgentToolLimit) error {
	for _, r := range rules {
		rule := AgentToolRuleConfig{Tool: r.Tool, Mode: r.Mode, Reason: r.Reason}
		for _, c := range r.When {
			condition := AgentToolConditionConfig{Argument: c.Argument, Op: c.Op}
			if err := json.Unmarshal(c.Value, &condition.Value); err != nil {
				return fmt.Errorf("its rule for %s cannot be written to gregale.yaml: %w", r.Tool, err)
			}
			rule.When = append(rule.When, condition)
		}
		a.ToolRules = append(a.ToolRules, rule)
	}
	for _, l := range limits {
		limit := AgentToolLimitConfig{Tool: l.Tool, Calls: l.Calls, Over: l.Over, Reason: l.Reason}
		if l.Sum != nil {
			limit.Sum = &AgentToolSumConfig{Argument: l.Sum.Argument, Max: l.Sum.Max.String()}
		}
		a.ToolLimits = append(a.ToolLimits, limit)
	}
	return nil
}

func (a *AgentConfig) validateToolRules() error {
	rules, limits, err := a.AgentToolRules()
	if err != nil {
		return err
	}
	if err := agenttools.CheckRules(rules, limits, a.usable); err != nil {
		return fmt.Errorf("tool_rules and tool_limits: %w", err)
	}
	return nil
}

func (a *AgentConfig) validateMemory() error {
	m := a.Memory
	switch {
	case m == nil:
		return nil
	case !a.RecordContent:
		return errors.New("memory needs record_content: facts are read from a run's recorded content")
	case m.Model == "" || len(m.Model) > api.AgentMemoryModelMaxBytes || !utf8.ValidString(m.Model):
		return fmt.Errorf("memory.model is required, at most %d bytes", api.AgentMemoryModelMaxBytes)
	case m.Provider == "" && len(a.Models) != 1:
		return errors.New("memory.provider must name one of the providers under models")
	case m.Provider != "" && a.Models[m.Provider] == "":
		return fmt.Errorf("memory.provider %q is not under models", m.Provider)
	}
	return nil
}

// ToolPolicy is the declared capability policy without its web search. A
// connection's integration is a placeholder: the file has only its name.
func (a *AgentConfig) ToolPolicy() *api.AgentCapabilityPolicy {
	policy := &api.AgentCapabilityPolicy{Sensitive: slices.Sorted(slices.Values(a.Sensitive)), TaintMode: a.TaintMode}
	// The catalog's order keeps the version's content independent of the
	// file's key order.
	for _, tool := range append(slices.Clone(api.AgentCapabilityTools), api.AgentCapabilityWebSearch) {
		if mode, ok := a.Tools[tool]; ok {
			policy.Tools = append(policy.Tools, api.AgentCapabilityTool{Name: tool, Mode: mode})
		}
	}
	if a.ToolCalls != 0 {
		policy.Budgets = &api.AgentCapabilityBudgets{ToolCalls: a.ToolCalls}
	}
	if len(a.Connections) > 0 {
		policy.Data = &api.AgentCapabilityData{}
	}
	for _, c := range a.Connections {
		connection := api.AgentConnection{Name: c.Name, Provider: c.Provider, Path: c.Path, Trusted: c.Trusted}
		if c.Integration != "" {
			connection.Integration = uuid.Nil.String()
		}
		for _, t := range c.Tools {
			connection.Tools = append(connection.Tools, api.AgentConnectionTool{Name: t.Name, ReadOnly: t.ReadOnly, Mode: t.Mode})
		}
		policy.Data.Connections = append(policy.Data.Connections, connection)
	}
	// The manifest was validated, so its caller tools and rules decode.
	policy.CallerTools, _ = a.AgentCallerTools()
	policy.Rules, policy.Limits, _ = a.AgentToolRules()
	return policy
}
