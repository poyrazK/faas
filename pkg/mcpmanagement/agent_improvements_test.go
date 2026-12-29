package mcpmanagement

// adr: 20261224201600, 20261227160000

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

type agentImprovementAPI struct {
	fix    api.AgentPromptFix
	writes []string
	reads  []string
}

func (f *agentImprovementAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		body, _ := io.ReadAll(r.Body)
		f.writes = append(f.writes, r.Method+" "+r.URL.Path+" "+strings.TrimSpace(string(body)))
	} else if r.URL.Path != "/v1/account" {
		f.reads = append(f.reads, r.URL.RequestURI())
	}
	var out any
	switch r.Method + " " + r.URL.Path {
	case "GET /v1/account":
		out = map[string]any{"id": "acct", "email": "x@example.com"}
	case "GET /v1/agents/triage/failures":
		out = api.AgentRunFailures{Agent: "triage", Groups: []api.AgentRunFailureGroup{{ID: "g1", Runs: 4}}}
	case "GET /v1/agents/triage/failures/g1/explanations":
		out = api.AgentFailureExplanationList{Items: []api.AgentFailureExplanation{{ID: "e1", Answer: &api.AgentFailureAnswer{SuggestedPrompt: "better"}}}}
	case "GET /v1/agents/triage/fixes":
		other := f.fix
		other.ID, other.GroupID = "f2", "g2"
		out = api.AgentPromptFixList{Items: []api.AgentPromptFix{f.fix, other}}
	case "GET /v1/agents/triage/fixes/f1", "POST /v1/agents/triage/fixes/f1/apply", "POST /v1/agents/triage/failures/g1/fixes":
		out = f.fix
	case "POST /v1/agents/triage/failures/g1/explanations":
		out = api.AgentFailureExplanation{ID: "e2"}
	case "GET /v1/agents/triage/memories":
		out = api.AgentRunMemoryList{Items: []api.AgentRunMemory{{ID: "m1", State: api.AgentMemoryPending}}}
	default:
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func newAgentImprovementFixture(t *testing.T) (*management, *agentImprovementAPI) {
	f := &agentImprovementAPI{fix: api.AgentPromptFix{ID: "f1", GroupID: "g1", State: api.AgentPromptFixReady, Prompt: "better"}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	_, m, err := newManagementServer(api.NewClient(srv.URL, testToken), Options{APIBase: srv.URL, Token: testToken, AllowWrites: true, Toolsets: []string{ToolsetAll}})
	if err != nil {
		t.Fatal(err)
	}
	return m, f
}

func TestAgentImprovementReads(t *testing.T) {
	m, f := newAgentImprovementFixture(t)
	if _, err := m.listAgentFailures(t.Context(), agentFailuresArgs{Agent: "triage"}); err != nil {
		t.Fatal(err)
	}
	out, err := m.agentFailure(t.Context(), agentFailureArgs{Agent: "triage", Group: "g1"})
	if err != nil {
		t.Fatal(err)
	}
	if raw, _ := json.Marshal(out); !strings.Contains(string(raw), `"f1"`) || strings.Contains(string(raw), `"f2"`) || !strings.Contains(string(raw), `"e1"`) {
		t.Fatalf("failure = %s", raw)
	}
	if _, err := m.listAgentMemories(t.Context(), agentMemoriesArgs{Agent: "triage", State: "pending", Tenant: "none"}); err != nil {
		t.Fatal(err)
	}
	if got := f.reads[len(f.reads)-1]; !strings.Contains(got, "state=pending") || !strings.Contains(got, "tenant=none") {
		t.Fatalf("memories request %q", got)
	}
	for name, err := range map[string]error{
		"days":   second(m.listAgentFailures(t.Context(), agentFailuresArgs{Agent: "triage", Days: 31})),
		"agent":  second(m.listAgentFailures(t.Context(), agentFailuresArgs{Agent: "../apps"})),
		"group":  second(m.agentFailure(t.Context(), agentFailureArgs{Agent: "triage"})),
		"state":  second(m.listAgentMemories(t.Context(), agentMemoriesArgs{Agent: "triage", State: "all"})),
		"limits": second(m.listAgentMemories(t.Context(), agentMemoriesArgs{Agent: "triage", Limit: 101})),
	} {
		if err == nil {
			t.Errorf("bad %s accepted", name)
		}
	}
	if len(f.writes) != 0 {
		t.Fatalf("reads wrote %v", f.writes)
	}
}

func second(_ any, err error) error { return err }

// Planning spends and changes nothing. One approved plan runs once, however
// often it is retried.
func TestAgentImprovementPlansThenRunsOnce(t *testing.T) {
	for _, tc := range []struct {
		args planAgentImprovementArgs
		want string
	}{
		{planAgentImprovementArgs{Op: "explain", Group: "g1", Integration: "i1"}, `POST /v1/agents/triage/failures/g1/explanations {"integration_id":"i1"}`},
		{planAgentImprovementArgs{Op: "test_prompt", Group: "g1", BudgetMillicents: 5000}, `POST /v1/agents/triage/failures/g1/fixes {"explanation_id":"e1","budget_millicents":5000}`},
		{planAgentImprovementArgs{Op: "apply_prompt", Fix: "f1"}, `POST /v1/agents/triage/fixes/f1/apply`},
	} {
		t.Run(tc.args.Op, func(t *testing.T) {
			m, f := newAgentImprovementFixture(t)
			tc.args.Agent, tc.args.Reason = "triage", "it fails"
			plan, err := m.planAgentImprovement(t.Context(), tc.args)
			if err != nil {
				t.Fatal(err)
			}
			if len(f.writes) != 0 {
				t.Fatalf("planning wrote %v", f.writes)
			}
			saved := plan.(reviewedPlan)
			if raw, _ := json.Marshal(saved.Review); !strings.Contains(string(raw), "better") || saved.Effect == "" {
				t.Fatalf("the plan hides the prompt: %s %q", raw, saved.Effect)
			}
			for range 2 {
				if _, err := m.applyReviewedChange(t.Context(), applyArgs{PlanID: saved.ID}); err != nil {
					t.Fatal(err)
				}
			}
			if len(f.writes) != 1 || !strings.HasPrefix(f.writes[0], tc.want) {
				t.Fatalf("writes %q, want one %q", f.writes, tc.want)
			}
		})
	}
}

func TestAgentImprovementRefusals(t *testing.T) {
	m, f := newAgentImprovementFixture(t)
	for name, a := range map[string]planAgentImprovementArgs{
		"no reason":           {Agent: "triage", Op: "explain", Group: "g1"},
		"unknown op":          {Agent: "triage", Op: "accept_memory", Reason: "x"},
		"no group":            {Agent: "triage", Op: "test_prompt", Reason: "x"},
		"no fix":              {Agent: "triage", Op: "apply_prompt", Reason: "x"},
		"no such explanation": {Agent: "triage", Op: "test_prompt", Group: "g1", Explanation: "e9", Reason: "x"},
		"negative budget":     {Agent: "triage", Op: "test_prompt", Group: "g1", BudgetMillicents: -1, Reason: "x"},
	} {
		if _, err := m.planAgentImprovement(t.Context(), a); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	apply := planAgentImprovementArgs{Agent: "triage", Op: "apply_prompt", Fix: "f1", Reason: "x"}
	f.fix.State = api.AgentPromptFixRejected
	if _, err := m.planAgentImprovement(t.Context(), apply); err == nil {
		t.Error("a rejected prompt was planned")
	}
	f.fix.State = api.AgentPromptFixReady
	plan, err := m.planAgentImprovement(t.Context(), apply)
	if err != nil {
		t.Fatal(err)
	}
	// A connection narrowed after the plan may not apply it either.
	m.opts.Org = "acme"
	if _, err := m.applyReviewedChange(t.Context(), applyArgs{PlanID: plan.(reviewedPlan).ID}); err == nil {
		t.Error("an organization's connection applied a prompt")
	}
	if _, err := m.planAgentImprovement(t.Context(), apply); err == nil {
		t.Error("an organization's connection planned one")
	}
	if len(f.writes) != 0 {
		t.Fatalf("writes %v", f.writes)
	}
}
