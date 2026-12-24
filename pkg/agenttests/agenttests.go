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
// one it allows runs without asking. Data sources can act, so none is kept.
func Policy(policy *api.AgentCapabilityPolicy, allow []string) *api.AgentCapabilityPolicy {
	if policy == nil {
		return nil
	}
	out := *policy
	out.Tools, out.Data = nil, nil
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
	return &out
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
