// Package agenttests decides whether a test case of an agent passed
// (ADR-20261223120000 §5). apid uses it to gate a release and the CLI to run
// the same cases without deploying.
package agenttests

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/verifycontract"
)

// Policy is the capability policy a case runs with. A tool that acts, or
// that would wait for a person, is refused unless the case allows it, and
// one it allows runs without asking. The same holds for the tools of
// connections; one the run may not use is left out.
func Policy(policy *api.AgentCapabilityPolicy, allow []string) *api.AgentCapabilityPolicy {
	if policy == nil {
		return nil
	}
	out := *policy
	out.Tools, out.Data = nil, connections(policy, allow)
	for _, tool := range policy.Tools {
		switch {
		case tool.Mode == api.AgentCapabilityDeny:
		case slices.Contains(allow, tool.Name):
			tool.Mode = api.AgentCapabilityAllow
		case tool.Mode == api.AgentCapabilityApprove, agenttools.Sensitive(policy, tool.Name):
			tool.Mode = api.AgentCapabilityDeny
		}
		out.Tools = append(out.Tools, tool)
	}
	out.CallerTools = callerTools(policy, allow)
	out.CodeTools = codeTools(policy, allow)
	out.Private = policy.Private.ReadsOnly()
	toolRules(&out, allow)
	return &out
}

// toolRules keeps the rules and limits of the tools a case may use. Nobody
// decides in a test, so a call that would wait is refused. For a tool the
// case allows, a rule that asks and a limit that asks do not apply.
func toolRules(out *api.AgentCapabilityPolicy, allow []string) {
	rules, limits := out.Rules, out.Limits
	out.Rules, out.Limits = nil, nil
	for _, r := range rules {
		if out.Lists(r.Tool) && (r.Mode != api.AgentCapabilityApprove || !slices.Contains(allow, r.Tool)) {
			out.Rules = append(out.Rules, r)
		}
	}
	for _, l := range limits {
		if out.Lists(l.Tool) && (l.EffectiveOver() != api.AgentCapabilityApprove || !slices.Contains(allow, l.Tool)) {
			out.Limits = append(out.Limits, l)
		}
	}
	out.Unattended = len(out.Rules)+len(out.Limits) > 0
}

// usable reports whether a case may use a tool outside the gateway's own: one
// it allows, or a read-only one the policy neither holds for a person nor
// marks sensitive.
func usable(policy *api.AgentCapabilityPolicy, name string, allow []string) bool {
	switch policy.Mode(name) {
	case api.AgentCapabilityDeny:
		return false
	case api.AgentCapabilityAllow:
		return slices.Contains(allow, name) || !agenttools.Sensitive(policy, name)
	}
	return slices.Contains(allow, name)
}

// callerTools keeps the caller tools a case may use.
func callerTools(policy *api.AgentCapabilityPolicy, allow []string) []api.AgentCallerTool {
	var out []api.AgentCallerTool
	for _, tool := range policy.CallerTools {
		if usable(policy, tool.Name, allow) {
			tool.Mode = api.AgentCapabilityAllow
			out = append(out, tool)
		}
	}
	return out
}

// codeTools keeps the agent's own tools a case may use.
func codeTools(policy *api.AgentCapabilityPolicy, allow []string) []api.AgentCodeTool {
	var out []api.AgentCodeTool
	for _, tool := range policy.CodeTools {
		if usable(policy, tool.Name, allow) {
			tool.Mode = api.AgentCapabilityAllow
			out = append(out, tool)
		}
	}
	return out
}

// DevPolicy is the policy of a dev run, which somebody watches: the agent's
// own tools that act run only when the caller allows them, or when their code
// asks a person before each call (ADR-20261226200000 §5).
func DevPolicy(policy *api.AgentCapabilityPolicy, allow []string) *api.AgentCapabilityPolicy {
	if policy == nil {
		return nil
	}
	out := *policy
	out.CodeTools = nil
	for _, tool := range policy.CodeTools {
		if tool.EffectiveMode() == api.AgentCapabilityApprove || usable(policy, tool.Name, allow) {
			out.CodeTools = append(out.CodeTools, tool)
		}
	}
	return &out
}

// connections keeps the connection tools a case may use.
func connections(policy *api.AgentCapabilityPolicy, allow []string) *api.AgentCapabilityData {
	var data api.AgentCapabilityData
	for _, connection := range policy.Connections() {
		var tools []api.AgentConnectionTool
		for _, tool := range connection.Tools {
			if !usable(policy, connection.ToolName(tool.Name), allow) {
				continue
			}
			tool.Mode = api.AgentCapabilityAllow
			tools = append(tools, tool)
		}
		if len(tools) > 0 {
			connection.Tools = tools
			data.Connections = append(data.Connections, connection)
		}
	}
	if len(data.Connections) == 0 {
		return nil
	}
	return &data
}

// Evaluate returns why the result does not meet the expectations; none when
// it does. It never quotes text the agent wrote.
func Evaluate(expect []api.AgentTestExpect, result json.RawMessage) []string {
	if len(expect) == 0 {
		return nil
	}
	if len(bytes.TrimSpace(result)) == 0 {
		return []string{"the run wrote no result.json"}
	}
	document, err := decode(result)
	if err != nil {
		return []string{"result.json is not JSON"}
	}
	var failures []string
	for _, e := range expect {
		if failure := check(e, document); failure != "" {
			failures = append(failures, failure)
		}
	}
	return failures
}

func check(e api.AgentTestExpect, document any) string {
	tokens, err := verifycontract.ParsePointer(e.Pointer)
	if err != nil {
		return err.Error()
	}
	actual, found := verifycontract.ResolvePointer(document, tokens)
	if e.Exists != nil {
		if found != *e.Exists {
			if found {
				return fmt.Sprintf("%q exists", e.Pointer)
			}
			return fmt.Sprintf("%q is missing", e.Pointer)
		}
		return ""
	}
	if !found {
		return fmt.Sprintf("%q is missing", e.Pointer)
	}
	if e.Contains != "" {
		return checkContains(e, actual)
	}
	expected, err := decode(e.Equals)
	if err != nil || !verifycontract.JSONEqual(expected, actual) {
		return fmt.Sprintf("%q %s", e.Pointer, verifycontract.Mismatch(actual))
	}
	return ""
}

// checkContains looks for the text in a string, or for an equal string in an
// array.
func checkContains(e api.AgentTestExpect, actual any) string {
	switch v := actual.(type) {
	case string:
		if strings.Contains(v, e.Contains) {
			return ""
		}
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && s == e.Contains {
				return ""
			}
		}
	default:
		return fmt.Sprintf("%q is neither a string nor an array", e.Pointer)
	}
	return fmt.Sprintf("%q does not contain %q", e.Pointer, e.Contains)
}

func decode(raw json.RawMessage) (any, error) {
	var v any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}
