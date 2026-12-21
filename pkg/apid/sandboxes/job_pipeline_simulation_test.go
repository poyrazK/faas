package sandboxes_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type gateSimulationFixture struct {
	*pipelineFixture
	history []agentstore.SandboxPipelineGateSample
	window  int
}

func (s *gateSimulationFixture) SandboxPipelineGateHistory(_ context.Context, owner, run string, window int) ([]agentstore.SandboxPipelineGateSample, error) {
	if owner != account || run != s.stage.RunID {
		return nil, agentstore.ErrNotFound
	}
	s.window = window
	return s.history[:min(len(s.history), window)], nil
}

func TestSandboxPipelineGateSimulation(t *testing.T) {
	f, p := newPipelineFixture(t)
	s := &gateSimulationFixture{pipelineFixture: p}
	f.h.Jobs = s
	prior := comparisonReport(uuid.NewString(), 1000, 100, 100)
	slower := comparisonReport(p.stage.RunID, 1201, 121, 121)
	exact := comparisonReport(uuid.NewString(), 1200, 120, 120)
	exact.Status, exact.Statuses["verify"] = "failed", "failed"
	exact.GateResult = &api.SandboxPipelineGateResult{Mode: "fail", Outcome: "failed", BaselineRunID: prior.RunID}
	exact.Estimate.RegressionGate = &api.SandboxPipelineRegressionGate{Mode: "fail"}
	missing := comparisonReport(uuid.NewString(), 1000, 100, 101)
	missing.Attempts[0].Usage.PeakMB = nil
	s.history = []agentstore.SandboxPipelineGateSample{
		{Current: slower, Baseline: &prior},
		{Current: exact, Baseline: &prior},
		{Current: missing, Baseline: &prior},
		{Current: prior},
	}
	limit := 20
	req := api.SandboxPipelineGateSimulationRequest{
		MaxDurationGrowthPercent: &limit, MaxMemoryGrowthPercent: &limit, MaxArtifactGrowthPercent: &limit,
	}
	got, err := f.client.SimulateSandboxPipelineGate(t.Context(), p.stage.RunID, req)
	if err != nil || got.RunID != p.stage.RunID || got.Window != 20 || s.window != 20 || len(got.Runs) != 4 ||
		got.Evaluated != 3 || got.WouldFail != 1 || got.Passed != 2 || got.NotEvaluated != 1 ||
		got.Violations != (api.SandboxPipelineGateViolations{Duration: 1, Memory: 1, ArtifactSize: 1}) {
		t.Fatalf("simulation %+v, err %v", got, err)
	}
	first := got.Runs[0]
	if first.Outcome != "would_fail" || first.Status != "succeeded" || first.BaselineRunID != prior.RunID ||
		len(first.Checks) != 3 || first.Checks[0].Outcome != "exceeded" || *first.Checks[0].Baseline != 1000 ||
		*first.Checks[0].Current != 1201 || first.Checks[0].MaxGrowthPercent != 20 {
		t.Fatalf("missing evidence %+v", first)
	}
	if got.Runs[1].Status != "failed" || got.Runs[1].Outcome != "passed" || got.Runs[2].Checks[1].Reason != "missing_measurement" ||
		got.Runs[3].Reason != "no_baseline" {
		t.Fatalf("unexpected verdicts %+v", got.Runs)
	}
	zero, window := 0, 3
	req = api.SandboxPipelineGateSimulationRequest{Window: &window, MaxArtifactGrowthPercent: &zero}
	got, err = f.client.SimulateSandboxPipelineGate(t.Context(), p.stage.RunID, req)
	if err != nil || s.window != 3 || got.WouldFail != 3 || got.Evaluated != 3 || got.Violations.ArtifactSize != 3 || got.Violations.Duration != 0 {
		t.Fatalf("zero limit %+v, err %v", got, err)
	}
	if len(f.store.sessions) != 0 || p.plan != nil || p.event != nil || p.locks != 0 || exact.Statuses["verify"] != "failed" ||
		exact.GateResult.Outcome != "failed" || exact.Estimate.RegressionGate.MaxDurationGrowthPercent != nil {
		t.Fatal("simulation changed the recorded run or started work")
	}
}

func TestSandboxPipelineGateSimulationUnevaluable(t *testing.T) {
	f, p := newPipelineFixture(t)
	s := &gateSimulationFixture{pipelineFixture: p}
	f.h.Jobs = s
	base := comparisonReport(uuid.NewString(), 1000, 100, 0)
	reasons := []string{"configuration_changed", "incomparable_work", "incomparable_work", "workflow_failed",
		"no_comparable_measurements", "cancelled", "baseline_unavailable", "incomparable_work"}
	for range reasons {
		s.history = append(s.history, agentstore.SandboxPipelineGateSample{
			Current: comparisonReport(uuid.NewString(), 1000, 111, 100), Baseline: &base,
		})
	}
	s.history[0].Current.Signature = "different"
	s.history[1].Current.Attempts[0].Usage.Retries = 1
	s.history[2].Current.Receipts = []agentstore.SandboxPipelineStageReceipt{{SandboxPipelineReceipt: api.SandboxPipelineReceipt{Mode: api.SandboxPipelineReused}}}
	s.history[3].Current.Status, s.history[3].Current.Statuses["verify"] = "failed", "failed"
	s.history[4].Current.Attempts[0].Usage.PeakMB = nil
	s.history[5].Cancelled = true
	s.history[6].Baseline = nil
	s.history[6].Current.GateResult = &api.SandboxPipelineGateResult{BaselineRunID: uuid.NewString(), Outcome: "passed"}
	s.history[7].Current.Estimate.Stages[0].Decision.Skip = true
	zero := 0
	got, err := f.client.SimulateSandboxPipelineGate(t.Context(), p.stage.RunID, api.SandboxPipelineGateSimulationRequest{
		MaxMemoryGrowthPercent: &zero, MaxArtifactGrowthPercent: &zero,
	})
	if err != nil || got.Evaluated != 0 || got.NotEvaluated != len(reasons) || len(got.Runs) != len(reasons) || got.Violations != (api.SandboxPipelineGateViolations{}) {
		t.Fatalf("incomparable work %+v, err %v", got, err)
	}
	for i, reason := range reasons {
		if got.Runs[i].Reason != reason || got.Runs[i].Outcome != "not_evaluated" {
			t.Fatalf("row %d: %+v", i, got.Runs[i])
		}
	}
	if got.Runs[4].Checks[1].Reason != "zero_baseline" {
		t.Fatal("did not preserve skip reason")
	}
}

func TestSandboxPipelineGateSimulationValidation(t *testing.T) {
	f, p := newPipelineFixture(t)
	s := &gateSimulationFixture{pipelineFixture: p}
	f.h.Jobs = s
	const valid = `{"max_duration_growth_percent":10000}`
	for _, tc := range []struct {
		run, query, body string
		want             int
	}{
		{"invalid", "", valid, 400}, {uuid.Nil.String(), "", valid, 400}, {uuid.NewString(), "", valid, 404},
		{p.stage.RunID, "?window=2", valid, 400}, {p.stage.RunID, "", `{}`, 400},
		{p.stage.RunID, "", `{"max_memory_growth_percent":-1}`, 400},
		{p.stage.RunID, "", `{"max_artifact_growth_percent":10001}`, 400},
		{p.stage.RunID, "", `{"max_duration_growth_percent":20,"window":21}`, 400},
		{p.stage.RunID, "", `{"max_duration_growth_percent":20,"window":0}`, 400},
		{p.stage.RunID, "", `{"max_duration_growth_percent":20,"mode":"warn"}`, 400},
		{p.stage.RunID, "", valid + valid, 400}, {p.stage.RunID, "", valid, 200},
	} {
		r := httptest.NewRequest(http.MethodPost, "/simulate-gate"+tc.query, strings.NewReader(tc.body))
		r.SetPathValue("id", tc.run)
		w := httptest.NewRecorder()
		f.h.SimulatePipelineGate(w, r, pro())
		if w.Code != tc.want || tc.want != 200 && s.window != 0 {
			t.Fatalf("%+v: got %d, response %s", tc, w.Code, w.Body.String())
		}
		if w.Code == 200 && !strings.Contains(w.Body.String(), `"runs":[]`) {
			t.Fatalf("expected an empty history: %s", w.Body.String())
		}
	}
}
