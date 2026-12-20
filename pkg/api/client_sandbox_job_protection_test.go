package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobDefinitionProtectionClient(t *testing.T) {
	const path = "/v1/sandbox-job-definitions/ci/protection"
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.RequestURI() {
		case "PUT " + path:
			var body map[string]json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body) != 3 || string(body["require_draft"]) != "true" || string(body["require_passing_gate"]) != "true" || string(body["max_success_rate_drop_points"]) != "0" {
				t.Errorf("policy %v %v", body, err)
			}
			_ = json.NewEncoder(w).Encode(body)
		case "GET " + path:
			_, _ = w.Write([]byte(`{"require_draft":true,"require_passing_gate":true,"max_success_rate_drop_points":0}`))
		case "POST /v1/sandbox-job-definitions/ci/promote":
			var body map[string]json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body) != 3 || string(body["require_passing_gate"]) != "true" {
				t.Errorf("inherited settings %v %v", body, err)
			}
			_, _ = w.Write([]byte(`{"name":"ci","revision":3}`))
		case "DELETE " + path:
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
	}))
	defer control.Close()
	c := api.NewClient(control.URL, "test")
	ctx := t.Context()
	zero := 0
	p := api.SandboxJobDefinitionProtection{RequireDraft: true, RequirePassingGate: true, MaxSuccessRateDropPoints: &zero}
	if got, err := c.PutSandboxJobDefinitionProtection(ctx, "ci", p); err != nil || !got.RequirePassingGate || !got.RequireDraft {
		t.Fatalf("put %+v %v", got, err)
	}
	if got, err := c.GetSandboxJobDefinitionProtection(ctx, "ci"); err != nil || got.MaxSuccessRateDropPoints == nil || *got.MaxSuccessRateDropPoints != 0 {
		t.Fatalf("get %+v %v", got, err)
	}
	if d, err := c.PromoteSandboxJobDefinition(ctx, "ci", api.SandboxJobDefinitionPromotion{Revision: 3, ExpectedActiveRevision: 2, RequirePassingGate: true}); err != nil || d.Revision != 3 {
		t.Fatalf("promotion %+v %v", d, err)
	}
	if err := c.DeleteSandboxJobDefinitionProtection(ctx, "ci"); err != nil {
		t.Fatal(err)
	}
}

func TestSandboxJobDefinitionProtectionClientValidation(t *testing.T) {
	control := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("invalid input reached server") }))
	defer control.Close()
	ctx := t.Context()
	c := api.NewClient(control.URL, "test")
	zero, high := 0, 101
	for _, p := range []api.SandboxJobDefinitionProtection{
		{},
		{RequirePassingGate: true, MaxComputeGrowthPercent: &zero},
		{RequireDraft: true, ComparisonMode: "matched"},
		{RequireDraft: true, MaxRuntimeGrowthPercent: &zero},
		{RequireDraft: true, RequirePassingGate: true},
		{RequireDraft: true, RequirePassingGate: true, MaxRetryRateGrowthPoints: &high},
		{RequireDraft: true, RequirePassingGate: true, MinRuns: &zero, MaxComputeGrowthPercent: &zero},
	} {
		if _, err := c.PutSandboxJobDefinitionProtection(ctx, "ci", p); err == nil {
			t.Fatalf("accepted %+v", p)
		}
	}
	if _, err := c.GetSandboxJobDefinitionProtection(ctx, "../ci"); err == nil {
		t.Fatal("accepted invalid name for read")
	}
	if err := c.DeleteSandboxJobDefinitionProtection(ctx, "../ci"); err == nil {
		t.Fatal("accepted invalid name for delete")
	}
}
