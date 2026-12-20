package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobDefinitionGateClient(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.RequestURI() != "/v1/sandbox-job-definitions/ci/evaluate-gate" || r.Header.Get("Idempotency-Key") != "" {
			t.Errorf("unexpected gate request %s %s", r.Method, r.URL)
		}
		var body map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body) != 3 || string(body["max_success_rate_drop_points"]) != "0" ||
			string(body["revision"]) != "6" || string(body["baseline"]) != "3" {
			t.Errorf("gate request %v %v", body, err)
		}
		_, _ = w.Write([]byte(`{"outcome":"failed","checks":[{"metric":"success_rate","observed":12.5,"outcome":"exceeded"}],"suggested_rollback":{"revision":3,"expected_current_revision":6}}`))
	}))
	defer server.Close()
	zero := 0
	got, err := api.NewClient(server.URL, "test").EvaluateSandboxJobDefinitionGate(t.Context(), "ci", api.SandboxJobDefinitionGateRequest{
		Revision: 6, Baseline: 3, MaxSuccessRateDropPoints: &zero,
	})
	if err != nil || got.Outcome != "failed" || len(got.Checks) != 1 || got.Checks[0].Observed == nil || *got.Checks[0].Observed != 12.5 ||
		got.SuggestedRollback == nil || got.SuggestedRollback.Revision != 3 || got.SuggestedRollback.ExpectedCurrentRevision != 6 {
		t.Fatalf("gate response %+v %v", got, err)
	}
}

func TestSandboxJobDefinitionGateClientValidation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("invalid request reached server")
	}))
	defer server.Close()
	client := api.NewClient(server.URL, "test")
	neg, zero, overWindow, overGrowth, overRate := -1, 0, api.SandboxJobHistoryWindow+1, api.SandboxPipelineGrowthPercentMax+1, 101
	for _, req := range []api.SandboxJobDefinitionGateRequest{
		{}, {Revision: -1, MaxRuntimeGrowthPercent: &zero}, {Baseline: 257, MaxRuntimeGrowthPercent: &zero},
		{Revision: 1, Baseline: 1, MaxRuntimeGrowthPercent: &zero}, {Mode: "skip", MaxRuntimeGrowthPercent: &zero},
		{MinRuns: &zero, MaxRuntimeGrowthPercent: &zero}, {MinRuns: &overWindow, MaxRuntimeGrowthPercent: &zero},
		{ComparisonMode: "partial", MaxRuntimeGrowthPercent: &zero},
		{MaxRuntimeGrowthPercent: &neg}, {MaxComputeGrowthPercent: &overGrowth},
		{MaxSuccessRateDropPoints: &neg}, {MaxRetryRateGrowthPoints: &overRate},
	} {
		if _, err := client.EvaluateSandboxJobDefinitionGate(t.Context(), "ci", req); err == nil {
			t.Fatalf("accepted invalid request %+v", req)
		}
	}
	if _, err := client.EvaluateSandboxJobDefinitionGate(t.Context(), "../ci", api.SandboxJobDefinitionGateRequest{MaxRuntimeGrowthPercent: &zero}); err == nil {
		t.Fatal("accepted malformed name")
	}
}
