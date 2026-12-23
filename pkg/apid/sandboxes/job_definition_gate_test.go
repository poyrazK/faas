package sandboxes_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxJobDefinitionGate(t *testing.T) {
	f, s := newRevisionHistory(t)
	// Four successes become three, with a single additional retry. All
	// four changes are exactly 20 despite 0.8 - 0.6 rounding above 0.2.
	for i := range 4 {
		id := strconv.Itoa(i)
		s.history[1] = append(s.history[1], revisionRun("base"+id, 10000, 0))
		s.history[2] = append(s.history[2], revisionRun("current"+id, 12000, 0))
	}
	s.history[1] = append(s.history[1], revisionRun("old-fail", 10000, 7))
	s.history[2][0] = revisionRun("retry", 12000, 7, 0)
	s.history[2][3] = revisionRun("new-fail", 12000, 7)
	s.history[2] = append(s.history[2], revisionRun("fail", 12000, 7))
	cancel := revisionRun("cancel", 90000, 7, 7)
	cancel.State = api.SandboxJobCancelled
	s.history[2] = append(s.history[2], cancel)
	limit := 20
	req := api.SandboxJobDefinitionGateRequest{
		MaxRuntimeGrowthPercent: &limit, MaxComputeGrowthPercent: &limit,
		MaxSuccessRateDropPoints: &limit, MaxRetryRateGrowthPoints: &limit,
	}
	metrics := []string{"median_command_ms", "mean_compute_mb_seconds", "success_rate", "retry_rate"}
	evaluate := func(want, check, mode string, suggest bool) {
		t.Helper()
		s.reads = nil
		got, err := f.client.EvaluateSandboxJobDefinitionGate(t.Context(), "ci", req)
		if err != nil || got.Outcome != want || got.Mode != mode || got.MinRuns != 5 || got.Window != 20 || got.ComparablePairs != 5 ||
			got.Current.Definition.Revision != 2 || got.Current.Cancelled != 1 || got.Baseline == nil || got.Baseline.Definition.Revision != 1 ||
			len(got.Checks) != len(metrics) || !slices.Equal(s.reads, []int{2, 1}) || len(f.store.sessions) != 0 {
			t.Fatalf("got %+v, reads %v, error %v", got, s.reads, err)
		}
		for i, c := range got.Checks {
			unit := "percent"
			if i >= 2 {
				unit = "percentage_points"
			}
			if c.Metric != metrics[i] || c.Unit != unit || c.Limit != limit || c.Observed == nil || *c.Observed != 20 || c.Outcome != check || c.Reason == "" {
				t.Fatalf("expected %s at %s, got %+v", check, metrics[i], c)
			}
		}
		r := got.SuggestedRollback
		if (r != nil) != suggest || r != nil && (r.Revision != 1 || r.ExpectedCurrentRevision != 2) {
			t.Fatalf("rollback suggestion %+v", r)
		}
		data, _ := json.Marshal(got)
		if strings.Contains(string(data), "private-") || strings.Contains(string(data), s.history[1][0].SnapshotSHA) {
			t.Fatal("gate exposed command or source")
		}
	}
	evaluate("passed", "passed", "fail", false)
	limit = 19
	evaluate("failed", "exceeded", "fail", true)
	req.Mode, req.Revision = "warn", 2
	evaluate("warning", "exceeded", "warn", true)
	if len(s.defs) != 2 {
		t.Fatal("evaluating the gate changed saved revisions")
	}
	if _, err := f.client.PutSandboxJobDefinition(t.Context(), "ci", api.CreateSandboxJobRequest{Command: []string{"newer"}}); err != nil {
		t.Fatal(err)
	}
	evaluate("warning", "exceeded", "warn", false)
}

func TestSandboxJobDefinitionGateIndependentLimits(t *testing.T) {
	f, s := newRevisionHistory(t)
	// The same median (1001.5 ms) hides an increase in total compute.
	for i, ms := range []int{1000, 1001, 1002, 1003} {
		id := strconv.Itoa(i)
		s.history[1] = append(s.history[1], revisionRun("base"+id, ms, 0))
		s.history[2] = append(s.history[2], revisionRun("current"+id, ms, 0))
	}
	s.history[2][3] = revisionRun("slow", 2003, 0)
	zero, four, limit := 0, 4, 24
	req := api.SandboxJobDefinitionGateRequest{MinRuns: &four, MaxRuntimeGrowthPercent: &zero, MaxComputeGrowthPercent: &limit}
	got, err := f.client.EvaluateSandboxJobDefinitionGate(t.Context(), "ci", req)
	if err != nil || got.Outcome != "failed" || len(got.Checks) != 2 || got.Checks[0].Outcome != "passed" ||
		got.Checks[1].Outcome != "exceeded" || got.Checks[1].Observed == nil || *got.Checks[1].Observed != 100000.0/4006 {
		t.Fatalf("independent checks %+v %v", got, err)
	}
	// A rollback needs room to append a revision.
	for len(s.defs) < api.SandboxJobDefinitionRevisionsMax {
		def := s.defs[1]
		def.Revision = len(s.defs) + 1
		s.defs = append(s.defs, def)
	}
	s.history[len(s.defs)] = s.history[2]
	req.Baseline = 1
	got, err = f.client.EvaluateSandboxJobDefinitionGate(t.Context(), "ci", req)
	if err != nil || got.Outcome != "failed" || got.SuggestedRollback != nil {
		t.Fatalf("full revision history %+v %v", got, err)
	}
}

func TestSandboxJobDefinitionGateEvidence(t *testing.T) {
	f, s := newRevisionHistory(t)
	zero, one := 0, 1
	req := api.SandboxJobDefinitionGateRequest{Revision: 1, MaxRuntimeGrowthPercent: &zero, MaxSuccessRateDropPoints: &zero}
	evaluate := func(outcome, reason string) api.SandboxJobDefinitionGateResult {
		t.Helper()
		got, err := f.client.EvaluateSandboxJobDefinitionGate(t.Context(), "ci", req)
		if err != nil || got.Outcome != outcome || got.Reason != reason || len(got.Checks) != 2 {
			t.Fatalf("want %s %s, got %+v %v", outcome, reason, got, err)
		}
		if outcome == "not_evaluated" && (got.SuggestedRollback != nil || got.Checks[0].Observed != nil || got.Checks[0].Reason != reason) {
			t.Fatalf("unexpected evidence %+v", got)
		}
		return got
	}
	if got := evaluate("not_evaluated", "no_baseline"); got.Baseline != nil || !slices.Equal(s.reads, []int{1}) {
		t.Fatalf("first revision %+v reads %v", got, s.reads)
	}
	req.Revision = 2
	evaluate("not_evaluated", "too_few_runs")
	s.history[1] = []agentstore.SandboxJobReliabilityRun{revisionRun("old", 10000, 0)}
	s.history[2] = []agentstore.SandboxJobReliabilityRun{revisionRun("new", 5000, 0)}
	evaluate("not_evaluated", "too_few_runs")
	req.MinRuns = &one
	if got := evaluate("passed", ""); got.Checks[0].Observed == nil || *got.Checks[0].Observed != -50 || got.Checks[1].Observed == nil || *got.Checks[1].Observed != 0 {
		t.Fatalf("improvement %+v", got)
	}
	s.history[2][0].SnapshotSHA = strings.Repeat("b", 64)
	evaluate("not_evaluated", "incomparable_work")
	s.history[2][0] = revisionRun("new", 5000, 0)
	s.history[2][0].ExtraInputs = true
	evaluate("not_evaluated", "incomparable_work")
	s.history[2][0].ExtraInputs = false
	s.history[2] = append(s.history[2], revisionRun("extra", 5000, 0))
	if got := evaluate("not_evaluated", "incomparable_work"); got.ComparablePairs != 1 {
		t.Fatalf("partial match %+v", got)
	}
	s.history[2] = s.history[2][:1]
	s.history[1][0] = revisionRun("zero", 0, 0)
	evaluate("not_evaluated", "zero_baseline")
	s.history[1][0].Progress.Timeline = nil
	if got := evaluate("not_evaluated", "missing_measurement"); got.Checks[1].Outcome != "passed" {
		t.Fatalf("expected a rate check despite missing timing %+v", got)
	}
	s.history[2][0] = revisionRun("failed", 5000, 1)
	if got := evaluate("failed", "limit_exceeded"); got.Checks[0].Reason != "missing_measurement" || got.Checks[1].Outcome != "exceeded" {
		t.Fatalf("missing timing hid rate breach %+v", got)
	}
	s.history[1][0] = revisionRun("failed", 1000, 1)
	if got := evaluate("failed", "limit_exceeded"); got.SuggestedRollback != nil {
		t.Fatal("suggested rollback to an unsuccessful baseline")
	}
}

func TestSandboxJobDefinitionGateValidation(t *testing.T) {
	f, s := newRevisionHistory(t)
	for _, tc := range []struct {
		body, query string
		status      int
	}{
		{`{}`, "", 400},
		{`{"max_runtime_growth_percent":0}`, "?revision=2", 400},
		{`{"max_runtime_growth_percent":0,"extra":1}`, "", 400},
		{`{"max_compute_growth_percent":0,"comparison_mode":"partial"}`, "", 400},
		{`{"max_compute_growth_percent":-1}`, "", 400},
		{`{"max_success_rate_drop_points":101}`, "", 400},
		{`{"max_retry_rate_growth_points":0,"min_runs":0}`, "", 400},
		{`{"max_runtime_growth_percent":0,"baseline":2}`, "", 400},
		{`{"max_runtime_growth_percent":0,"baseline":3}`, "", 404},
		{`{"max_runtime_growth_percent":0,"revision":3}`, "", 404},
	} {
		r := httptest.NewRequest(http.MethodPost, "/evaluate-gate"+tc.query, strings.NewReader(tc.body))
		r.SetPathValue("name", "ci")
		w := httptest.NewRecorder()
		f.h.EvaluateJobDefinitionGate(w, r, pro())
		if w.Code != tc.status || len(s.reads) != 0 {
			t.Fatalf("%s %s gave %d %s, reads %v", tc.body, tc.query, w.Code, w.Body, s.reads)
		}
	}
	zero := 0
	s.fail = 1
	if _, err := f.client.EvaluateSandboxJobDefinitionGate(t.Context(), "ci", api.SandboxJobDefinitionGateRequest{MaxComputeGrowthPercent: &zero}); err == nil || strings.Contains(err.Error(), "private storage error") {
		t.Fatalf("failed history read %v", err)
	}
}
