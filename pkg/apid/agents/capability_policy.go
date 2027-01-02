package agents

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/agentsearch"
	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
)

// PresetDefaultTools are the tools the presets' default capability policy
// may allow (ADR-20261027090016 §3, amendment 4 rollout step 7; owner
// decision 2026-12-21): read-only web, no data and no sensitive tools.
var PresetDefaultTools = []string{api.AgentCapabilityWebFetch, api.AgentCapabilityBrowse}

// ParsePresetDefaultTools reads FAAS_AGENT_PRESET_DEFAULT_TOOLS: the
// PresetDefaultTools an operator has switched on at outboundd, comma
// separated. Empty means no default.
func ParsePresetDefaultTools(v string) ([]string, error) {
	var out []string
	for _, name := range strings.Split(v, ",") {
		name = strings.TrimSpace(name)
		switch {
		case name == "":
			continue
		case !slices.Contains(PresetDefaultTools, name):
			return nil, fmt.Errorf("FAAS_AGENT_PRESET_DEFAULT_TOOLS: %q is not one of %s", name, strings.Join(PresetDefaultTools, ", "))
		case !slices.Contains(out, name):
			out = append(out, name)
		}
	}
	return out, nil
}

// PresetDefaultPolicy is the default the first version of a preset agent
// gets when it is created without a capability policy: tools, each allowed,
// within AgentPresetDefaultToolCalls. It is stored in the version, so the
// seller sees it and can replace it; capability_policy {} asks for models
// only. Without tools there is no default, so a run is not handed the
// gateway's MCP server before an operator switches a tool on.
func PresetDefaultPolicy(tools []string) *api.AgentCapabilityPolicy {
	if len(tools) == 0 {
		return nil
	}
	p := &api.AgentCapabilityPolicy{Budgets: &api.AgentCapabilityBudgets{ToolCalls: api.AgentPresetDefaultToolCalls}}
	for _, name := range tools {
		p.Tools = append(p.Tools, api.AgentCapabilityTool{Name: name, Mode: api.AgentCapabilityAllow})
	}
	return p
}

// validCapabilityPolicy checks a version's capability policy
// (ADR-20261027090016 amendment 1) against the plan. Fields whose rollout
// step has not shipped are refused, not ignored: a seller must never believe
// a rule is enforced that is not. A policy that allows nothing and sets no
// budget is dropped.
func validCapabilityPolicy(in *api.AgentCapabilityPolicy, plan api.Plan, searchEnabled, connectionsEnabled, callerToolsEnabled, privateEnabled bool) (*api.AgentCapabilityPolicy, *api.Problem) {
	if in == nil {
		return nil, nil
	}
	switch {
	case in.TaintMode != "" && in.TaintMode != api.AgentCapabilityApprove && in.TaintMode != api.AgentCapabilityDeny:
		return nil, api.ErrValidation(fmt.Sprintf("capability_policy.taint_mode must be %q (the default) or %q",
			api.AgentCapabilityApprove, api.AgentCapabilityDeny))
	case !searchEnabled && len(in.Web) > 0:
		return nil, api.ErrValidation("capability_policy.web is not available yet; allow web_fetch under tools instead")
	case !connectionsEnabled && in.Data != nil:
		return nil, api.ErrValidation("capability_policy.data is not available yet")
	case !callerToolsEnabled && len(in.CallerTools) > 0:
		return nil, api.ErrValidation("capability_policy.caller_tools is not available yet")
	case !privateEnabled && in.Private != nil:
		return nil, api.ErrValidation("capability_policy.private is not available yet")
	case len(in.Tools) > api.AgentCapabilityPolicyToolsMax:
		return nil, api.ErrValidation(fmt.Sprintf("capability_policy.tools has %d entries; at most %d are allowed",
			len(in.Tools), api.AgentCapabilityPolicyToolsMax))
	}
	known := api.AgentCapabilityTools
	if searchEnabled {
		known = append(slices.Clone(known), api.AgentCapabilityWebSearch)
	}
	out := &api.AgentCapabilityPolicy{TaintMode: in.TaintMode}
	seen := map[string]bool{}
	for i, t := range in.Tools {
		switch {
		case !slices.Contains(known, t.Name):
			return nil, api.ErrValidation(fmt.Sprintf("capability_policy.tools[%d].name must be one of: %s", i,
				strings.Join(known, ", ")))
		case seen[t.Name]:
			return nil, api.ErrValidation(fmt.Sprintf("capability_policy.tools[%d]: %s is named twice", i, t.Name))
		case t.Mode != api.AgentCapabilityAllow && t.Mode != api.AgentCapabilityApprove && t.Mode != api.AgentCapabilityDeny:
			return nil, api.ErrValidation(fmt.Sprintf("capability_policy.tools[%d].mode must be %q, %q or %q", i,
				api.AgentCapabilityAllow, api.AgentCapabilityApprove, api.AgentCapabilityDeny))
		case t.Approver != "" && t.Approver != api.AgentApproverSeller && t.Approver != api.AgentApproverCustomer:
			return nil, api.ErrValidation(fmt.Sprintf("capability_policy.tools[%d].approver must be %q (the default) or %q", i,
				api.AgentApproverSeller, api.AgentApproverCustomer))
		}
		seen[t.Name] = true
		out.Tools = append(out.Tools, api.AgentCapabilityTool{Name: t.Name, Mode: t.Mode, Approver: t.Approver})
	}
	data, problem := validConnections(in.Data)
	if problem != nil {
		return nil, problem
	}
	out.Data = data
	if out.CallerTools, problem = validCallerTools(in.CallerTools); problem != nil {
		return nil, problem
	}
	if out.Private, problem = api.NormalizeAgentPrivate(in.Private); problem != nil {
		return nil, problem
	}
	if out.CodeTools, problem = validCodeTools(in.CodeTools, out); problem != nil {
		return nil, problem
	}
	for i, name := range in.Sensitive {
		switch {
		case !out.Lists(name):
			return nil, api.ErrValidation(fmt.Sprintf("capability_policy.sensitive[%d] must name a tool the policy allows or approves", i))
		case slices.Contains(out.Sensitive, name):
			return nil, api.ErrValidation(fmt.Sprintf("capability_policy.sensitive[%d]: %s is named twice", i, name))
		}
		out.Sensitive = append(out.Sensitive, name)
	}
	if out.Lists(api.AgentCapabilityWebSearch) {
		search, err := agentsearch.Parse(in.Web)
		if err != nil {
			return nil, api.ErrValidation(err.Error())
		}
		out.Web, _ = json.Marshal(agentsearch.Web{Search: search})
	} else if len(in.Web) > 0 {
		return nil, api.ErrValidation("web.search requires web_search in allow or approve mode")
	}
	if b := in.Budgets; b != nil && b.ToolCalls != 0 {
		ceiling := api.AgentToolCallsPerRunMax[plan.PlanIndex()]
		switch {
		case b.ToolCalls < 0:
			return nil, api.ErrValidation("capability_policy.budgets.tool_calls must be positive, or omitted for the plan's maximum")
		case b.ToolCalls > ceiling:
			return nil, api.ErrAgentLimit(plan, "AgentToolCallsPerRunMax", ceiling, b.ToolCalls)
		}
		out.Budgets = &api.AgentCapabilityBudgets{ToolCalls: b.ToolCalls}
	}
	if in.Unattended {
		return nil, api.ErrValidation("capability_policy.unattended is set by Gregale for test runs; leave it out")
	}
	if err := agenttools.CheckRules(in.Rules, in.Limits, out.Lists); err != nil {
		return nil, api.ErrValidation("capability_policy: " + err.Error())
	}
	out.Rules, out.Limits = in.Rules, in.Limits
	if len(out.Tools) == 0 && out.Data == nil && len(out.CallerTools) == 0 && len(out.CodeTools) == 0 && out.Private == nil && out.Budgets == nil {
		return nil, nil
	}
	return out, nil
}

// validCodeTools refuses a tool of the agent's own with the name of a tool
// others run: one of them would decide about the calls of both. The names
// themselves were checked with the agent's definition.
func validCodeTools(tools []api.AgentCodeTool, policy *api.AgentCapabilityPolicy) ([]api.AgentCodeTool, *api.Problem) {
	for _, t := range tools {
		_, _, connection := policy.ConnectionTool(t.Name)
		if _, caller := policy.CallerTool(t.Name); caller || connection {
			return nil, api.ErrValidation(fmt.Sprintf("tools: %s is also a tool of a connection or of caller_tools; rename one of them", t.Name))
		}
	}
	return tools, nil
}
