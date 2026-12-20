package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobTimeoutClient(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.RequestURI() {
		case "GET /v1/sandbox-job-definitions/ci/reliability?headroom_percent=0&revision=2":
			_, _ = w.Write([]byte(`{"steps":[{"name":"test","timeout":{"median_ms":0,"confidence":"sufficient","recommended_timeout_seconds":10}}]}`))
		case "POST /v1/sandbox-job-definitions/ci/simulate-timeouts":
			var req api.SandboxJobTimeoutSimulationRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.TimeoutSeconds == nil || *req.TimeoutSeconds != 0 || req.Revision != 2 ||
				req.Step != "test" || req.Window == nil || *req.Window != 5 || r.Header.Get("Idempotency-Key") != "" {
				t.Errorf("simulation %+v %v", req, err)
			}
			_, _ = w.Write([]byte(`{"step":"test","evaluated":5,"unchanged":5}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	c := api.NewClient(server.URL, "token")
	ctx := t.Context()
	zero, five := 0, 5
	report, err := c.GetSandboxJobReliabilityWithOptions(ctx, "ci", 2, api.SandboxJobReliabilityOptions{HeadroomPercent: &zero})
	if err != nil || len(report.Steps) != 1 || report.Steps[0].Timeout.MedianMS == nil || *report.Steps[0].Timeout.MedianMS != 0 ||
		report.Steps[0].Timeout.RecommendedTimeoutSeconds == nil || *report.Steps[0].Timeout.RecommendedTimeoutSeconds != 10 {
		t.Fatalf("report %+v %v", report, err)
	}
	req := api.SandboxJobTimeoutSimulationRequest{Step: "test", TimeoutSeconds: &zero, Revision: 2, Window: &five}
	sim, err := c.SimulateSandboxJobTimeouts(ctx, "ci", req)
	if err != nil || sim.Step != "test" || sim.Evaluated != 5 || sim.Unchanged != 5 {
		t.Fatalf("simulation %+v %v", sim, err)
	}
	req.TimeoutSeconds = nil
	if _, err = c.SimulateSandboxJobTimeouts(ctx, "ci", req); err == nil {
		t.Fatal("accepted implicit zero")
	}
	bad := 101
	if _, err = c.GetSandboxJobReliabilityWithOptions(ctx, "ci", 2, api.SandboxJobReliabilityOptions{HeadroomPercent: &bad}); err == nil {
		t.Fatal("accepted invalid headroom")
	}
}
