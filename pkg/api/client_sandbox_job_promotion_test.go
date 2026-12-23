package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobDefinitionPromotionClient(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		switch r.Method + " " + r.URL.RequestURI() {
		case "PUT /v1/sandbox-job-definitions/ci/draft":
			if string(body["command"]) != `["test"]` {
				t.Errorf("wrong draft payload %s", body["command"])
			}
			_, _ = w.Write([]byte(`{"name":"ci","revision":7,"draft":true,"previous_active_revision":6,"latest_revision":7}`))
		case "POST /v1/sandbox-job-definitions/ci/promote":
			if r.Header.Get("Idempotency-Key") != "" || string(body["revision"]) != "7" || string(body["expected_active_revision"]) != "6" || string(body["require_passing_gate"]) != "false" || len(body) != 3 {
				t.Errorf("manual promotion %+v", body)
			}
			_, _ = w.Write([]byte(`{"name":"ci","revision":7}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
	}))
	defer server.Close()
	c := api.NewClient(server.URL, "test")
	d, err := c.PutSandboxJobDefinitionDraft(t.Context(), "ci", api.CreateSandboxJobRequest{Command: []string{"test"}})
	if err != nil || !d.Draft || d.PreviousActiveRevision != 6 || d.LatestRevision != 7 {
		t.Fatalf("draft %+v %v", d, err)
	}
	got, err := c.PromoteSandboxJobDefinition(t.Context(), "ci", api.SandboxJobDefinitionPromotion{Revision: d.Revision, ExpectedActiveRevision: d.PreviousActiveRevision})
	if err != nil || got.Draft || got.Revision != 7 {
		t.Fatalf("promotion %+v %v", got, err)
	}
}

func TestSandboxJobDefinitionPromotionPreviewClient(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.RequestURI() != "/v1/sandbox-job-definitions/ci/preview-promotion" || r.Header.Get("Idempotency-Key") != "" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		var body map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body) != 4 || string(body["revision"]) != "7" || string(body["expected_active_revision"]) != "6" || string(body["require_passing_gate"]) != "true" || string(body["max_compute_growth_percent"]) != "0" {
			t.Errorf("preview request %v %v", body, err)
		}
		_, _ = w.Write([]byte(`{"ready":false,"protected":true,"preflight":"passed","gate":"not_evaluated","required_runs":5,"comparable_pairs":3,"blockers":["insufficient_evidence"],"recommendations":["Collect more runs."],"gate_report":{"reason":"too_few_runs"}}`))
	}))
	defer server.Close()
	zero := 0
	req := api.SandboxJobDefinitionPromotion{Revision: 7, ExpectedActiveRevision: 6, RequirePassingGate: true, MaxComputeGrowthPercent: &zero}
	got, err := api.NewClient(server.URL, "test").PreviewSandboxJobDefinitionPromotion(t.Context(), "ci", req)
	if err != nil || got.Ready || !got.Protected || got.Preflight != "passed" || got.Gate != "not_evaluated" || got.RequiredRuns != 5 || got.ComparablePairs != 3 || got.GateReport == nil || got.GateReport.Reason != "too_few_runs" || len(got.Recommendations) != 1 || len(got.Blockers) != 1 || got.Blockers[0] != "insufficient_evidence" {
		t.Fatalf("preview %+v %v", got, err)
	}
}

func TestSandboxJobDefinitionPromotionClientValidation(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("invalid input reached server") }))
	defer s.Close()
	c := api.NewClient(s.URL, "test")
	zero, limit := 0, 101
	for _, req := range []api.SandboxJobDefinitionPromotion{
		{Revision: 3}, {Revision: 257, ExpectedActiveRevision: 2}, {Revision: 2, ExpectedActiveRevision: 2},
		{Revision: 3, ExpectedActiveRevision: 2, ComparisonMode: "matched"},
		{Revision: 3, ExpectedActiveRevision: 2, RequirePassingGate: true, ComparisonMode: "partial", MaxRuntimeGrowthPercent: &zero},
		{Revision: 3, ExpectedActiveRevision: 2, RequirePassingGate: true, ComparisonMode: "invalid"},
		{Revision: 3, ExpectedActiveRevision: 2, MaxRuntimeGrowthPercent: &zero},
		{Revision: 3, ExpectedActiveRevision: 2, RequirePassingGate: true, MaxSuccessRateDropPoints: &limit},
		{Revision: 3, ExpectedActiveRevision: 2, RequirePassingGate: true, MaxComputeGrowthPercent: &zero, MinRuns: &zero},
	} {
		if _, err := c.PromoteSandboxJobDefinition(t.Context(), "ci", req); err == nil {
			t.Fatalf("accepted %+v", req)
		}
		if _, err := c.PreviewSandboxJobDefinitionPromotion(t.Context(), "ci", req); err == nil {
			t.Fatalf("preview accepted %+v", req)
		}
	}
	if _, err := c.PutSandboxJobDefinitionDraft(t.Context(), "../ci", api.CreateSandboxJobRequest{Command: []string{"test"}}); err == nil {
		t.Fatal("accepted invalid name")
	}
	if _, err := c.PutSandboxJobDefinitionDraft(t.Context(), "ci", api.CreateSandboxJobRequest{}); err == nil {
		t.Fatal("accepted empty plan")
	}
}
