package api

import (
	"encoding/json"
	"slices"
)

// Tool rules (ADR-20261228090000): what a version's capability policy says
// about a call from its arguments, and how much of a tool one run may use.

// AgentToolRule changes the mode of the calls to Tool whose arguments meet
// every condition of When. Of the rules that match, the strictest decides; a
// call no rule matches keeps the tool's own mode.
type AgentToolRule struct {
	Tool string               `json:"tool"`
	When []AgentToolCondition `json:"when"`
	Mode string               `json:"mode"`
	// Reason is shown to the agent when the call is refused, and to the
	// person who decides when it waits.
	Reason string `json:"reason,omitempty"`
}

// AgentToolCondition compares one argument. Argument is its name, with dots
// between the names of nested objects. When it is a list, an allow rule needs
// every entry to meet the condition, and any other rule needs one.
type AgentToolCondition struct {
	Argument string          `json:"argument"`
	Op       string          `json:"op"`
	Value    json.RawMessage `json:"value"`
}

// The comparisons of a condition.
const (
	AgentToolOpEquals     = "equals"
	AgentToolOpNotEquals  = "not_equals"
	AgentToolOpIn         = "in"
	AgentToolOpNotIn      = "not_in"
	AgentToolOpLessThan   = "less_than"
	AgentToolOpAtMost     = "at_most"
	AgentToolOpMoreThan   = "more_than"
	AgentToolOpAtLeast    = "at_least"
	AgentToolOpStartsWith = "starts_with"
	AgentToolOpEndsWith   = "ends_with"
	AgentToolOpContains   = "contains"
	// AgentToolOpPresent's value is true or false.
	AgentToolOpPresent = "present"
)

// AgentToolOps are the comparisons, as a refusal lists them.
var AgentToolOps = []string{AgentToolOpEquals, AgentToolOpNotEquals, AgentToolOpIn, AgentToolOpNotIn, AgentToolOpLessThan,
	AgentToolOpAtMost, AgentToolOpMoreThan, AgentToolOpAtLeast, AgentToolOpStartsWith, AgentToolOpEndsWith, AgentToolOpContains,
	AgentToolOpPresent}

// AgentToolLimit bounds what one run may do with Tool: its number of calls,
// the sum of one number argument over them, or both.
type AgentToolLimit struct {
	Tool  string        `json:"tool"`
	Calls int           `json:"calls,omitempty"`
	Sum   *AgentToolSum `json:"sum,omitempty"`
	// Over is what happens to a call past the limit: deny (the default) or
	// approve.
	Over   string `json:"over,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// AgentToolSum adds up a number argument, up to Max.
type AgentToolSum struct {
	Argument string      `json:"argument"`
	Max      json.Number `json:"max"`
}

// EffectiveOver is the mode of a call past the limit.
func (l AgentToolLimit) EffectiveOver() string {
	if l.Over == AgentCapabilityApprove {
		return AgentCapabilityApprove
	}
	return AgentCapabilityDeny
}

// ToolRules are the policy's rules for one tool.
func (p *AgentCapabilityPolicy) ToolRules(tool string) []AgentToolRule {
	var out []AgentToolRule
	if p != nil {
		for _, r := range p.Rules {
			if r.Tool == tool {
				out = append(out, r)
			}
		}
	}
	return out
}

// ToolLimit is the policy's limit for one tool.
func (p *AgentCapabilityPolicy) ToolLimit(tool string) (AgentToolLimit, bool) {
	if p != nil {
		if i := slices.IndexFunc(p.Limits, func(l AgentToolLimit) bool { return l.Tool == tool }); i >= 0 {
			return p.Limits[i], true
		}
	}
	return AgentToolLimit{}, false
}
