package journeys

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// Agent connection limits, as steps of the hosted MCP journey (row 160,
// ADR-20261213183141).
//
// The key's owner sets the budget key's open-sandbox and write-rate limits
// with `gregale mcp connection limits` and returns them to the plan's
// defaults; the agent reads its own limits and may not change them. The
// journey never trips the failure breaker or the write rate: either would
// pause the shared key's writes for the steps after it.

func (j *hostedMCPJourney) limitsSteps(s *story) {
	s.check("limits_set_and_reset", j.limitsSetAndReset)
	s.check("agent_reads_own_limits", j.agentReadsOwnLimits)
	s.check("agent_cannot_set_limits", j.agentCannotSetLimits)
}

// limitsRoute skips on an API without the limits route.
func (j *hostedMCPJourney) limitsRoute(t *testing.T) {
	t.Helper()
	if j.budgetKeyID == "" {
		t.Skip("no budget key")
	}
	r := j.tg.apiCall(http.MethodGet, "/v1/agent-connections/"+j.budgetKeyID+"/limits", nil, j.adminKey(t))
	if r.status == http.StatusNotFound && !strings.Contains(string(r.body), "agent connection") {
		t.Skipf("this Gregale has no agent connection limits yet: %s", r)
	}
}

// limitsSetAndReset: the owner lowers two limits, sees them as the
// agent's own, and --default returns both to the plan's defaults.
func (j *hostedMCPJourney) limitsSetAndReset(t *testing.T) {
	j.limitsRoute(t)
	set := object(t, j.tg.ok(t, time.Minute, "mcp", "connection", "limits", j.budgetKeyID,
		"--sandboxes", "1", "--writes-per-minute", "30").stdout)
	if num(set, "sandboxes.value") != 1 || num(set, "sandboxes.own") != 1 || num(set, "writes_per_minute.value") != 30 {
		t.Fatalf("limits after --sandboxes 1 --writes-per-minute 30 = %s", compact(set))
	}
	reset := object(t, j.tg.ok(t, time.Minute, "mcp", "connection", "limits", j.budgetKeyID, "--default").stdout)
	if field(reset, "sandboxes.own") != nil || field(reset, "writes_per_minute.own") != nil ||
		num(reset, "sandboxes.value") != num(reset, "sandboxes.default") {
		t.Fatalf("limits after --default = %s; want the plan's defaults", compact(reset))
	}
	if field(reset, "pause") != nil {
		t.Fatalf("the budget key is paused: %s", compact(reset))
	}
}

// agentReadsOwnLimits: the agent key reads its own limits through /self.
func (j *hostedMCPJourney) agentReadsOwnLimits(t *testing.T) {
	j.limitsRoute(t)
	got := jsonBody(t, j.tg.apiCall(http.MethodGet, "/v1/agent-connections/self/limits", nil, j.budgetKeyValue))
	if str(got, "key_id") != j.budgetKeyID || num(got, "writes_per_minute.value") <= 0 || num(got, "failure_threshold") <= 0 {
		t.Fatalf("GET /v1/agent-connections/self/limits = %s", compact(got))
	}
}

// agentCannotSetLimits: an agent key may not raise its own limits.
func (j *hostedMCPJourney) agentCannotSetLimits(t *testing.T) {
	j.limitsRoute(t)
	r := j.tg.apiCall(http.MethodPut, "/v1/agent-connections/"+j.budgetKeyID+"/limits",
		map[string]any{"writes_per_minute": 600}, j.budgetKeyValue)
	if r.status != http.StatusForbidden {
		t.Fatalf("agent PUT of its own limits = %s, want 403: %s", r, tail(string(r.body), 300))
	}
}
