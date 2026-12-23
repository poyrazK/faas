// adr: 20261223120000
package mcpmanagement

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	aiRouteA  = "11111111-1111-4111-8111-111111111111"
	aiRouteB  = "22222222-2222-4222-8222-222222222222"
	aiJudge   = "33333333-3333-4333-8333-333333333333"
	aiCanary  = "44444444-4444-4444-8444-444444444444"
	aiDeploy  = "55555555-5555-4555-8555-555555555555"
	aiPrompt  = "66666666-6666-4666-8666-666666666666"
	aiCompare = "77777777-7777-4777-8777-777777777777"
)

// aiFixture serves the AI evaluation routes for app alpha and records each
// write other than a preview.
type aiFixture struct {
	mu      sync.Mutex
	action  string // the review's recommendation
	writes  []string
	bodies  []map[string]any
	keys    []string
	preview int
}

func newAIFixture(t *testing.T, allowed map[string]string) (*management, *aiFixture) {
	t.Helper()
	f := &aiFixture{action: "suggest_candidate"}
	b := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(b.Close)
	_, m, err := newManagementServer(api.NewClient(b.URL, testToken), Options{APIBase: b.URL, Token: testToken, AllowWrites: true, AllowedApps: allowed, Toolsets: []string{ToolsetAll}})
	if err != nil {
		t.Fatal(err)
	}
	return m, f
}

func (f *aiFixture) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	answer := func(s string) { _, _ = io.WriteString(w, s) }
	rollout := `{"id":"` + aiCanary + `","state":"running","revision":7}`
	const rollouts = "/v1/apps/alpha/ai-rollouts"
	comparisons := "/v1/outbound/ai-routes/" + aiRouteA + "/comparisons"
	if r.Method == http.MethodPost && r.URL.Path != comparisons+"/preview" {
		f.writes, f.bodies, f.keys = append(f.writes, r.URL.Path), append(f.bodies, body), append(f.keys, r.Header.Get("Idempotency-Key"))
	}
	switch path := r.URL.Path; {
	case path == "/v1/account":
		answer(`{"id":"acct-1"}`)
	case path == "/v1/apps/alpha":
		answer(`{"id":"app-one","slug":"alpha"}`)
	case path == comparisons+"/preview":
		f.preview++
		answer(`{"state":"ready","target":2,"quote":"q-1"}`)
	case path == comparisons:
		answer(`{"id":"` + aiCompare + `","state":"pending"}`)
	case path == rollouts && r.Method == http.MethodGet:
		answer(`{"items":[` + rollout + `]}`)
	case path == rollouts, path == rollouts+"/"+aiCanary+"/decision":
		answer(rollout)
	case path == rollouts+"/"+aiCanary:
		answer(`{"rollout":` + rollout + `,"report":{"recommendation":{"action":"` + f.action + `","reasons":[]}}}`)
	case path == "/v1/outbound/ai-routes":
		answer(`{"items":[{"id":"` + aiRouteA + `"}]}`)
	case path == "/v1/account/outbound-integrations", path == "/v1/outbound/integrations":
		answer(`{"items":[{"id":"` + aiJudge + `","name":"llm","origin":"https://secret.example","ai_provider":"openai","enabled":true},{"id":"x","name":"crm"}]}`)
	case path == "/v1/outbound/ai-prompts":
		answer(`{"items":[{"id":"` + aiPrompt + `","name":"reply","live_version":3}]}`)
	default:
		http.NotFound(w, r)
	}
}

func TestAIGatewayListsIDsOnly(t *testing.T) {
	m, _ := newAIFixture(t, nil)
	out, err := m.getAIGateway(t.Context(), aiGatewayArgs{})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(out)
	for _, want := range []string{aiRouteA, aiJudge, aiPrompt} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("missing %s: %s", want, raw)
		}
	}
	if strings.Contains(string(raw), "crm") || strings.Contains(string(raw), "secret.example") {
		t.Errorf("lists more than AI integrations and their IDs: %s", raw)
	}
	limited, _ := newAIFixture(t, map[string]string{"alpha": "app-one"})
	if _, err := limited.getAIGateway(t.Context(), aiGatewayArgs{}); err == nil {
		t.Error("a connection limited to one app read account-wide routes")
	}
}

func TestAIComparisonPlansThenRunsOnce(t *testing.T) {
	m, f := newAIFixture(t, nil)
	request := map[string]any{"target": 2, "judge_integration_id": aiJudge, "judge_model": "m", "budget_millicents": 5000, "max_loss_rate": 20, "fixtures": []string{"hello"}}
	plan, err := m.planAIComparison(t.Context(), planAIComparisonArgs{Route: aiRouteA, Request: request, Reason: "cheaper model"})
	if err != nil {
		t.Fatal(err)
	}
	if f.preview != 1 || len(f.writes) != 0 {
		t.Fatalf("planning made %d previews and wrote %v", f.preview, f.writes)
	}
	id := plan.(reviewedPlan).ID
	for range 2 {
		if _, err := m.applyReviewedChange(t.Context(), applyArgs{PlanID: id}); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.writes) != 1 || f.bodies[0]["quote"] != "q-1" || f.keys[0] != "mcp-reviewed-"+id {
		t.Fatalf("writes = %v bodies = %v keys = %v", f.writes, f.bodies, f.keys)
	}
	for name, change := range map[string]map[string]any{
		"own quote":     {"quote": "q-2"},
		"unknown field": {"webhook": "x"},
		"no budget":     {"budget_millicents": 0},
	} {
		bad := map[string]any{}
		for k, v := range request {
			bad[k] = v
		}
		for k, v := range change {
			bad[k] = v
		}
		if _, err := m.planAIComparison(t.Context(), planAIComparisonArgs{Route: aiRouteA, Request: bad, Reason: "x"}); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestAITaskCanaryPlans(t *testing.T) {
	m, f := newAIFixture(t, nil)
	launch := map[string]any{"deployment_id": aiDeploy, "prompt_id": aiPrompt, "prompt_version": 3, "control_route": aiRouteA, "candidate_route": aiRouteB,
		"task_type": "support", "success_rule": "resolved", "enrollment_minutes": 60, "deadline_minutes": 10, "min_completion_percent": 80, "min_quality_percent": 90, "max_p95_ms": 30000}
	apply := func(a planAITaskCanaryArgs) {
		t.Helper()
		before := len(f.writes)
		plan, err := m.planAITaskCanary(t.Context(), a)
		if err != nil {
			t.Fatal(err)
		}
		if len(f.writes) != before {
			t.Fatalf("planning %s wrote %v", a.Op, f.writes)
		}
		if _, err := m.applyReviewedChange(t.Context(), applyArgs{PlanID: plan.(reviewedPlan).ID}); err != nil {
			t.Fatal(err)
		}
	}
	apply(planAITaskCanaryArgs{App: "alpha", Op: "launch", Launch: launch, Reason: "try it"})
	apply(planAITaskCanaryArgs{App: "alpha", Op: "promote", Canary: aiCanary, Reason: "cheaper"})
	apply(planAITaskCanaryArgs{App: "alpha", Op: "stop", Canary: aiCanary, Reason: "done"})
	if len(f.bodies) != 3 || f.bodies[0]["candidate_route"] != aiRouteB || f.bodies[1]["action"] != "promote" || f.bodies[1]["revision"] != 7.0 || f.bodies[2]["action"] != "stop" {
		t.Fatalf("bodies = %v", f.bodies)
	}
	f.action = "inconclusive"
	if _, err := m.planAITaskCanary(t.Context(), planAITaskCanaryArgs{App: "alpha", Op: "promote", Canary: aiCanary, Reason: "x"}); err == nil || !strings.Contains(err.Error(), "does not suggest") {
		t.Errorf("a promotion the review does not suggest: %v", err)
	}
	delete(launch, "success_rule")
	for name, a := range map[string]planAITaskCanaryArgs{
		"incomplete launch": {App: "alpha", Op: "launch", Launch: launch, Reason: "x"},
		"unknown op":        {App: "alpha", Op: "pause", Canary: aiCanary, Reason: "x"},
		"no reason":         {App: "alpha", Op: "stop", Canary: aiCanary},
		"bad canary":        {App: "alpha", Op: "stop", Canary: "../x", Reason: "x"},
	} {
		if _, err := m.planAITaskCanary(t.Context(), a); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
