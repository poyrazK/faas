package agenttools

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

func cond(argument, op, value string) api.AgentToolCondition {
	return api.AgentToolCondition{Argument: argument, Op: op, Value: json.RawMessage(value)}
}

func refundPolicy(rules ...api.AgentToolRule) *api.AgentCapabilityPolicy {
	for i := range rules {
		rules[i].Tool = "refund"
	}
	return &api.AgentCapabilityPolicy{CallerTools: []api.AgentCallerTool{{Name: "refund", Mode: api.AgentCapabilityApprove}}, Rules: rules}
}

func TestRulesLoosenAndTighten(t *testing.T) {
	policy := refundPolicy(
		api.AgentToolRule{When: []api.AgentToolCondition{cond("amount", "at_most", "100")}, Mode: "allow"},
		api.AgentToolRule{When: []api.AgentToolCondition{cond("amount", "more_than", "1000")}, Mode: "deny", Reason: "ask finance"},
	)
	for _, tc := range []struct {
		name, args string
		tainted    bool
		mode, why  string
	}{
		{"small runs alone", `{"amount":100}`, false, "allow", "rule"},
		{"small in exponent form", `{"amount":1e2}`, false, "allow", "rule"},
		{"between keeps the tool's mode", `{"amount":100.01}`, false, "approve", "policy"},
		{"large is refused", `{"amount":1000.5}`, false, "deny", "rule"},
		{"tainted run still asks", `{"amount":5}`, true, "approve", "taint"},
		{"tainted run is still refused", `{"amount":5000}`, true, "deny", "rule"},
		{"missing", `{}`, false, "approve", "rule"},
		{"no arguments", ``, false, "approve", "rule"},
		{"null", `{"amount":null}`, false, "approve", "rule"},
		{"text", `{"amount":"5"}`, false, "approve", "rule"},
		{"given twice", `{"amount":5,"amount":5000}`, false, "approve", "rule"},
		{"given in two cases", `{"amount":5,"Amount":5000}`, false, "approve", "rule"},
		{"another case only", `{"AMOUNT":5000}`, false, "approve", "rule"},
		{"huge exponent", `{"amount":1e999999999}`, false, "approve", "rule"},
		{"not JSON", `{"amount":5`, false, "approve", "rule"},
		{"two documents", `{"amount":5}{"amount":5000}`, false, "approve", "rule"},
		{"not an object", `[5]`, false, "approve", "rule"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := DecideCall(policy, "refund", json.RawMessage(tc.args), tc.tainted)
			if got.Mode != tc.mode || got.Reason != tc.why {
				t.Fatalf("got %+v, want %s by %s", got, tc.mode, tc.why)
			}
		})
	}
	if d := DecideCall(policy, "refund", json.RawMessage(`{"amount":2000}`), false); d.Detail != "ask finance" {
		t.Errorf("detail %q", d.Detail)
	}
	policy.Unattended = true
	if d := DecideCall(policy, "refund", json.RawMessage(`{}`), false); d.Mode != api.AgentCapabilityDeny {
		t.Errorf("unattended: %+v", d)
	}
}

func TestConditions(t *testing.T) {
	for _, tc := range []struct {
		name        string
		cond        api.AgentToolCondition
		args        string
		allow, deny string // the mode an allow rule and a deny rule lead to
	}{
		{"equals text", cond("env", "equals", `"prod"`), `{"env":"prod"}`, "allow", "deny"},
		{"equals text differs", cond("env", "equals", `"prod"`), `{"env":"dev"}`, "approve", "approve"},
		{"equals bool", cond("force", "equals", `true`), `{"force":true}`, "allow", "deny"},
		{"equals number", cond("n", "equals", `1`), `{"n":1.0}`, "allow", "deny"},
		{"not equals", cond("env", "not_equals", `"dev"`), `{"env":"prod"}`, "allow", "deny"},
		{"in", cond("env", "in", `["dev","stage"]`), `{"env":"stage"}`, "allow", "deny"},
		{"not in", cond("env", "not_in", `["dev","stage"]`), `{"env":"prod"}`, "allow", "deny"},
		{"nested", cond("to.country", "equals", `"US"`), `{"to":{"country":"US"}}`, "allow", "deny"},
		{"starts with", cond("path", "starts_with", `"docs/"`), `{"path":"docs/a"}`, "allow", "deny"},
		{"contains", cond("q", "contains", `"drop"`), `{"q":"a drop b"}`, "allow", "deny"},
		{"list all", cond("to", "ends_with", `"@acme.com"`), `{"to":["a@acme.com","b@acme.com"]}`, "allow", "deny"},
		{"list some", cond("to", "ends_with", `"@acme.com"`), `{"to":["a@acme.com","b@evil.com"]}`, "approve", "deny"},
		{"objects in a list", cond("items.qty", "less_than", `5`), `{"items":[{"qty":1},{"qty":9}]}`, "approve", "deny"},
		{"present", cond("cc", "present", `true`), `{"cc":"x"}`, "allow", "deny"},
		{"absent", cond("cc", "present", `false`), `{"to":"x"}`, "allow", "deny"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for mode, want := range map[string]string{"allow": tc.allow, "deny": tc.deny} {
				policy := refundPolicy(api.AgentToolRule{When: []api.AgentToolCondition{tc.cond}, Mode: mode})
				if got := DecideCall(policy, "refund", json.RawMessage(tc.args), false); got.Mode != want {
					t.Errorf("%s rule: got %+v, want %s", mode, got, want)
				}
			}
		})
	}
}

// A condition that cannot be checked does not matter when another one shows
// that the rule does not apply.
func TestRuleThatCannotApplyIsNotAsked(t *testing.T) {
	policy := refundPolicy(api.AgentToolRule{Mode: "deny", When: []api.AgentToolCondition{
		cond("command", "contains", `"rm"`), cond("action", "equals", `"exec"`)}})
	if d := DecideCall(policy, "refund", json.RawMessage(`{"action":"list"}`), false); d.Reason != api.AgentRunApprovalReasonPolicy {
		t.Errorf("got %+v", d)
	}
	if d := DecideCall(policy, "refund", json.RawMessage(`{"action":"exec"}`), false); d.Mode != "approve" || !strings.Contains(d.Detail, "command") {
		t.Errorf("got %+v", d)
	}
}

func TestLimits(t *testing.T) {
	limit := api.AgentToolLimit{Calls: 3, Sum: &api.AgentToolSum{Argument: "amount", Max: "500.5"}}
	for _, tc := range []struct {
		args, amount string
		ok           bool
	}{
		{`{"amount":0.1}`, "0.100000000", true},
		{`{"amount":-5}`, "0", false},
		{`{"amount":"5"}`, "0", false},
		{`{"amount":[1,2]}`, "0", false},
		{`{"amount":1e-20}`, "0", false},
		{`{"amount":1e13}`, "0", false},
		{`{}`, "0", false},
	} {
		if got, ok := LimitAmount(limit, json.RawMessage(tc.args)); got != tc.amount || ok != tc.ok {
			t.Errorf("%s: got %s %v", tc.args, got, ok)
		}
	}
	for _, tc := range []struct {
		calls         int
		total, amount string
		over          bool
	}{{0, "0", "500.5", false}, {0, "0", "500.6", true}, {2, "400", "100.5", false}, {3, "0", "1", true}, {1, "x", "1", true}} {
		if got := OverLimit(limit, tc.calls, tc.total, tc.amount); got != tc.over {
			t.Errorf("%+v: got %v", tc, got)
		}
	}
}

func TestRulesAndLimitsHoldApprovals(t *testing.T) {
	base := func() *api.AgentCapabilityPolicy {
		return &api.AgentCapabilityPolicy{CallerTools: []api.AgentCallerTool{{Name: "lookup", ReadOnly: true}}}
	}
	for name, tc := range map[string]struct {
		change func(*api.AgentCapabilityPolicy)
		want   bool
	}{
		"none":       {func(*api.AgentCapabilityPolicy) {}, false},
		"any rule":   {func(p *api.AgentCapabilityPolicy) { p.Rules = []api.AgentToolRule{{Tool: "lookup", Mode: "deny"}} }, true},
		"call limit": {func(p *api.AgentCapabilityPolicy) { p.Limits = []api.AgentToolLimit{{Tool: "lookup", Calls: 1}} }, false},
		"asks over": {func(p *api.AgentCapabilityPolicy) {
			p.Limits = []api.AgentToolLimit{{Tool: "lookup", Calls: 1, Over: "approve"}}
		}, true},
		"unattended": {func(p *api.AgentCapabilityPolicy) {
			p.Rules, p.Unattended = []api.AgentToolRule{{Tool: "lookup", Mode: "approve"}}, true
		}, false},
	} {
		p := base()
		tc.change(p)
		if got := HoldsApprovals(p); got != tc.want {
			t.Errorf("%s: got %v", name, got)
		}
	}
}

// A long list of values must not make a timeline event too large to store.
func TestRuleDetailIsBounded(t *testing.T) {
	list := `["` + strings.Repeat(strings.Repeat("é", 60)+`","`, 99) + `x"]`
	policy := &api.AgentCapabilityPolicy{CallerTools: []api.AgentCallerTool{{Name: "mail"}},
		Rules: []api.AgentToolRule{{Tool: "mail", Mode: "deny", When: []api.AgentToolCondition{{Argument: "to", Op: "not_in", Value: json.RawMessage(list)}}}}}
	d := DecideCall(policy, "mail", json.RawMessage(`{"to":"a@b.c"}`), false)
	if d.Mode != "deny" || len(d.Detail) > api.AgentToolRuleDetailMaxBytes || !utf8.ValidString(d.Detail) || !strings.HasSuffix(d.Detail, "…") {
		t.Fatalf("mode %s, %d bytes", d.Mode, len(d.Detail))
	}
}
