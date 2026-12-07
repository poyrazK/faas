package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestTrafficPromoteCarriesEventLossPolicyToTrafficWrite(t *testing.T) {
	const target = "0123456789abcdef0123456789abcdef"
	for _, tc := range []struct {
		name      string
		budget    string
		wantExit  int
		wantState string
	}{
		{"over budget", "0", 5, "failed"},
		{"within budget", "1", 0, "passed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eventTestDirectory(t)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/v1/deployments/"+target:
					_ = json.NewEncoder(w).Encode(api.DeploymentResponse{ID: target, Status: "live"})
				case r.Method == http.MethodPatch && r.URL.Path == "/v1/deployments/"+target+"/traffic":
					var request api.UpdateDeploymentTrafficRequest
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.EventLossPolicy == nil || request.TrafficPercent != 100 {
						t.Errorf("missing guarded traffic request: %+v, %v", request, err)
						http.Error(w, "invalid request", http.StatusBadRequest)
						return
					}
					p := request.EventLossPolicy
					impact := api.EventRoutingImpactResponse{From: p.From, Until: p.Until, CutoffAt: p.Until, ExaminedCount: 3, ActiveMatchCount: 2, ProposedMatchCount: 1, LostEventCount: 1}
					report := &api.EventLossPromotionReport{DeploymentID: target, ActiveSHA256: strings.Repeat("a", 64), ProposedSHA256: strings.Repeat("b", 64), Gate: api.EvaluateEventLossGate(impact, p.MaxEventLoss), History: impact}
					if report.Gate.Status == "failed" {
						problem := api.NewProblem(http.StatusConflict, report.Gate.Code, "Event loss gate blocked promotion", report.Gate.Reason)
						problem.EventLossPromotion = report
						api.WriteProblem(w, problem)
						return
					}
					_ = json.NewEncoder(w).Encode(api.DeploymentResponse{ID: target, Status: "live", TrafficPercent: 100, EventLossPromotion: report})
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(srv.Close)
			t.Setenv("FAAS_API", srv.URL)
			t.Setenv("FAAS_TOKEN", "fp_traffic_test")
			stdout, readStderr, restore := main.SwapIO(t)
			defer restore()
			exit := main.Run([]string{"release", "traffic", "promote", "--release", target, "--max-event-loss", tc.budget,
				"--event-history-from", "2026-10-06T09:00:00Z", "--event-history-until", "2026-10-06T10:00:00Z", "--json"})
			stderr := readStderr()
			if exit != tc.wantExit {
				t.Fatalf("exit=%d stdout=%q stderr=%q", exit, stdout.String(), stderr)
			}
			var report *api.EventLossPromotionReport
			if exit == 0 {
				var receipt struct {
					Deployment api.DeploymentResponse `json:"deployment"`
				}
				if err := json.Unmarshal(stdout.Bytes(), &receipt); err != nil {
					t.Fatalf("decode receipt: %v, %s", err, stdout)
				}
				report = receipt.Deployment.EventLossPromotion
			} else {
				var problem api.Problem
				if err := json.Unmarshal([]byte(stderr), &problem); err != nil {
					t.Fatalf("decode problem: %v, %s", err, stderr)
				}
				report = problem.EventLossPromotion
			}
			if report == nil || report.Gate.Status != tc.wantState {
				t.Fatalf("promotion report = %+v, want %s", report, tc.wantState)
			}
		})
	}
}
