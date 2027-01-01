package journeys

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// Tools a customer's own code answers, and rules on what a run may do with
// them (ADR-20261227160000 §2, ADR-20261228090000), against a deployed
// Gregale. The runs make scripted calls, as in TestAgentRunTools, so no model
// is used, and the journey itself answers them by polling.

const refundTool = "refund_order"

type agentToolRulesJourney struct{ agentToolsJourney }

// TestAgentToolRules is a customer whose agent may refund small amounts alone.
func TestAgentToolRules(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &agentToolRulesJourney{agentToolsJourney{tg: tg, name: tg.slug("tool-rules")}}
	j.available(t)
	t.Cleanup(func() { j.deleteAgent(t) })
	s := newStory(t)
	s.step("own_code_answers_a_call", j.ownCodeAnswers)
	s.step("rules_decide_by_amount", j.rulesDecide)
	s.check("sum_limit_refuses", j.sumLimitRefuses)
	s.check("limit_that_asks", j.limitThatAsks)
	s.check("unreadable_argument_asks", j.unreadableArgumentAsks)
}

// startRefunds starts a run that makes one refund per arguments. A platform
// with the feature off refuses the version, which skips the test.
func (j *agentToolRulesJourney) startRefunds(t *testing.T, rules, limits []any, refunds ...map[string]any) string {
	t.Helper()
	policy := map[string]any{"caller_tools": []any{map[string]any{"name": refundTool, "description": "Refunds an order.", "trusted": true, "timeout_sec": 240}}}
	if rules != nil {
		policy["rules"] = rules
	}
	if limits != nil {
		policy["limits"] = limits
	}
	probe := map[string]any{"name": j.name + "-off", "harness": map[string]any{"preset": "codex"}, "prompt_template": "x", "capability_policy": policy}
	r := j.tg.apiCall(http.MethodPost, "/v1/agents", probe, j.key)
	if r.status == http.StatusCreated {
		j.tg.apiCall(http.MethodDelete, "/v1/agents/"+j.name+"-off", nil, j.key)
	} else if strings.Contains(string(r.body), "not available yet") {
		t.Skip(tail(string(r.body), 300))
	} else {
		t.Fatalf("create an agent with the policy: %s", r)
	}
	calls := []map[string]any{}
	for _, args := range refunds {
		calls = append(calls, map[string]any{"name": refundTool, "arguments": args})
	}
	return j.start(t, policy, false, calls...)
}

// answer waits for the run's next open call, checks its amount and answers it.
func (j *agentToolRulesJourney) answer(t *testing.T, run string, amount float64) string {
	t.Helper()
	var call any
	eventually(t, "a call for our own code", agentToolsRunWait, 2*time.Second, func() (bool, string) {
		r := j.tg.apiCall(http.MethodGet, "/v1/agent-runs/"+run+"/tool-calls", nil, j.key)
		if r.status != http.StatusOK {
			return false, r.String()
		}
		for _, item := range asList(jsonBody(t, r)["items"]) {
			if str(item, "state") == "pending" {
				call = item
				return true, ""
			}
		}
		state := j.run(t, run)
		if str(state, "finished_at") != "" {
			t.Fatalf("the run ended before it called %s: %s", refundTool, compact(state))
		}
		return false, compact(state)
	})
	if str(call, "tool") != refundTool || num(call, "arguments.amount") != amount {
		t.Fatalf("waiting call %s, want %s of %v", compact(call), refundTool, amount)
	}
	id := str(call, "id")
	r := j.tg.apiCall(http.MethodPost, "/v1/agent-runs/"+run+"/tool-calls/"+id, map[string]any{"content": "refunded"}, j.key)
	if r.err != nil || r.status/100 != 2 {
		t.Fatalf("answer the call: %s", r)
	}
	return id
}

func (r agentToolsResult) wantRefunded(t *testing.T, i int) {
	t.Helper()
	if c := r.Calls[i]; c.Error || c.Text != "refunded" {
		t.Fatalf("call %d: error=%t %q, want our own answer", i+1, c.Error, tail(c.Text, 600))
	}
}

// ownCodeAnswers: the run waits for our answer and reads it; a second answer
// is refused.
func (j *agentToolRulesJourney) ownCodeAnswers(t *testing.T) {
	run := j.startRefunds(t, nil, nil, map[string]any{"amount": 7})
	id := j.answer(t, run, 7)
	r := j.tg.apiCall(http.MethodPost, "/v1/agent-runs/"+run+"/tool-calls/"+id, map[string]any{"content": "again"}, j.key)
	if r.status != http.StatusConflict || problemCode(r.body) != "agent_run_tool_call_closed" {
		t.Fatalf("a second answer: %s, want 409 agent_run_tool_call_closed", r)
	}
	j.result(t, run, 1).wantRefunded(t, 0)
}

func amountRule(op string, value any, mode, reason string) map[string]any {
	return map[string]any{"tool": refundTool, "mode": mode, "reason": reason,
		"when": []any{map[string]any{"argument": "amount", "op": op, "value": value}}}
}

// rulesDecide: a small refund goes to our code, a larger one waits for a
// person first, and the largest is refused with the rule's reason.
func (j *agentToolRulesJourney) rulesDecide(t *testing.T) {
	run := j.startRefunds(t, []any{amountRule("more_than", 50, "approve", "over 50 needs a person"), amountRule("more_than", 500, "deny", "over 500 is done by hand")},
		nil, map[string]any{"amount": 20}, map[string]any{"amount": 70}, map[string]any{"amount": 900})
	j.answer(t, run, 20)
	held := j.pendingCall(t, run, 1, refundTool, "rule", "70")
	if got := j.approvals(t, run)[0]; !strings.Contains(str(got, "detail"), "over 50 needs a person") {
		t.Fatalf("the approval does not say which rule holds it: %s", compact(got))
	}
	j.mustDecide(t, run, held, "approve", "approved")
	j.answer(t, run, 70)
	got := j.result(t, run, 3)
	got.wantRefunded(t, 0)
	got.wantRefunded(t, 1)
	got.wantRefused(t, 2, "over 500 is done by hand")
}

func sumLimit(over string) []any {
	return []any{map[string]any{"tool": refundTool, "sum": map[string]any{"argument": "amount", "max": 100}, "over": over}}
}

// sumLimitRefuses: 60 fits into 100, another 60 does not, and 40 still does.
func (j *agentToolRulesJourney) sumLimitRefuses(t *testing.T) {
	run := j.startRefunds(t, nil, sumLimit("deny"), map[string]any{"amount": 60}, map[string]any{"amount": 60}, map[string]any{"amount": 40})
	j.answer(t, run, 60)
	j.answer(t, run, 40)
	got := j.result(t, run, 3)
	got.wantRefunded(t, 0)
	got.wantRefused(t, 1, "limit")
	got.wantRefunded(t, 2)
}

// limitThatAsks: past the limit a person decides, and the approved call runs.
func (j *agentToolRulesJourney) limitThatAsks(t *testing.T) {
	run := j.startRefunds(t, nil, sumLimit("approve"), map[string]any{"amount": 150})
	j.mustDecide(t, run, j.pendingCall(t, run, 1, refundTool, "limit", "150"), "approve", "approved")
	j.answer(t, run, 150)
	j.result(t, run, 1).wantRefunded(t, 0)
}

// unreadableArgumentAsks: text where the rule compares a number.
func (j *agentToolRulesJourney) unreadableArgumentAsks(t *testing.T) {
	run := j.startRefunds(t, []any{amountRule("more_than", 500, "deny", "")}, nil, map[string]any{"amount": "nine hundred"})
	j.mustDecide(t, run, j.pendingCall(t, run, 1, refundTool, "rule", "nine hundred"), "deny", "denied")
	j.result(t, run, 1).wantRefused(t, 0, "denied this "+refundTool+" call")
}
