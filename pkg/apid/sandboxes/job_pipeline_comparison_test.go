package sandboxes_test

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type comparisonFixture struct {
	*pipelineFixture
	reports []agentstore.SandboxPipelineReport
	reads   int
}

func (f *comparisonFixture) SandboxPipelineComparisonReports(_ context.Context, owner, run, baseline string) ([]agentstore.SandboxPipelineReport, error) {
	f.reads++
	if owner != account || run != f.stage.RunID || baseline != "" && (len(f.reports) != 2 || baseline != f.reports[1].RunID) {
		return nil, agentstore.ErrNotFound
	}
	return f.reports, nil
}

func comparisonReport(id string, ms, mb, bytes int64) agentstore.SandboxPipelineReport {
	return agentstore.SandboxPipelineReport{
		RunID: id, WorkflowName: "ci", Status: "succeeded", Signature: "same",
		Statuses: map[string]string{"verify": "succeeded"},
		Estimate: api.SandboxPipelineCheck{Stages: []api.SandboxPipelineStage{{Name: "verify", RAMMB: 1024, TimeoutSeconds: 60}}},
		Attempts: []agentstore.SandboxPipelineAttempt{{Name: "verify", JobID: uuid.NewString(), Usage: &agentstore.SandboxPipelineMeasurement{
			PeakMB: &mb, SandboxPipelineUsage: api.SandboxPipelineUsage{Attempts: 1, CommandMS: ms, ComputeMBMillis: ms * 1024, ArtifactBytes: bytes},
		}}},
	}
}

func TestSandboxPipelineComparison(t *testing.T) {
	f, p := newPipelineFixture(t)
	current := comparisonReport(p.stage.RunID, 1800, 250, 900)
	prior := comparisonReport(uuid.NewString(), 1000, 300, 1200)
	current.Signature = "different"
	current.Status = "failed"
	current.Statuses["verify"] = "failed"
	current.Estimate.Stages[0].Definition.Revision = 2
	current.Estimate.Stages[0].CommitSHA = "new"
	current.Attempts[0].Usage.Cache.Misses = 2
	current.Attempts[0].Usage.Retries = 1
	current.Retries = []agentstore.SandboxPipelineRetryRecord{{Name: "verify"}}
	current.Estimate.Stages = append(current.Estimate.Stages, api.SandboxPipelineStage{Name: "new"}, api.SandboxPipelineStage{Name: "lint"})
	prior.Estimate.Stages = append(prior.Estimate.Stages, api.SandboxPipelineStage{Name: "lint"}, api.SandboxPipelineStage{Name: "old"})
	current.Statuses["lint"] = "succeeded"
	prior.Statuses["lint"] = "failed"
	s := &comparisonFixture{pipelineFixture: p, reports: []agentstore.SandboxPipelineReport{current, prior}}
	f.h.Jobs = s
	for _, baseline := range []string{"", prior.RunID} {
		got, err := f.client.CompareSandboxPipelines(t.Context(), p.stage.RunID, baseline)
		if err != nil || got.Baseline.RunID != prior.RunID || !got.ConfigurationChanged || len(got.Stages) != 4 {
			t.Fatalf("comparison %+v %v", got, err)
		}
		for i, want := range []string{"newly_failed", "added", "recovered", "removed"} {
			if got.Stages[i].Change != want {
				t.Fatalf("stage %+v", got.Stages[i])
			}
		}
		if !got.Stages[0].SourceChanged || !got.Stages[0].ConfigurationChanged || got.Stages[1].Delta != nil || got.Stages[3].Current != nil {
			t.Fatal("bad stage difference")
		}
		d := got.Delta
		if d.Usage.CommandMS != 800 || d.Usage.ComputeMBMillis != 819200 || d.Usage.ArtifactBytes != -300 || d.PeakMB == nil || *d.PeakMB != -50 ||
			d.InfrastructureRetries != 1 || d.Usage.Retries != 1 || d.Usage.Cache.Misses != 2 || got.Stages[0].Delta.Usage != d.Usage {
			t.Fatalf("deltas %+v", d)
		}
	}
	for _, b := range []string{"invalid", p.stage.RunID, uuid.NewString()} {
		if _, err := f.client.CompareSandboxPipelines(t.Context(), p.stage.RunID, b); err == nil {
			t.Fatalf("accepted %s", b)
		}
	}
	for _, q := range []string{"", "?baseline=", "?baseline=last_successful&baseline=" + prior.RunID, "?basline=" + prior.RunID} {
		req := httptest.NewRequest(http.MethodGet, "/compare"+q, nil)
		req.SetPathValue("id", p.stage.RunID)
		w := httptest.NewRecorder()
		f.h.ComparePipelines(w, req, pro())
		want := http.StatusBadRequest
		if q == "" {
			want = http.StatusOK
		}
		if w.Code != want {
			t.Fatalf("query %q: got %d, want %d", q, w.Code, want)
		}
	}
	s.reports = s.reports[:1]
	if _, err := f.client.CompareSandboxPipelines(t.Context(), p.stage.RunID, ""); err == nil {
		t.Fatal("invented baseline")
	}
	if len(f.store.sessions) != 0 || p.plan != nil || p.event != nil {
		t.Fatal("comparison started work")
	}
}

func TestSandboxPipelineGateDelivery(t *testing.T) {
	for _, tt := range []struct{ name, mode, outcome string }{
		{"exact", "fail", "passed"}, {"time", "fail", "failed"}, {"memory", "warn", "warning"}, {"artifact", "fail", "failed"},
		{"no_history", "fail", "not_evaluated"}, {"changed", "fail", "not_evaluated"}, {"missing_peak", "fail", "not_evaluated"},
		{"mixed", "fail", "failed"}, {"filtered", "fail", "not_evaluated"},
		{"zero_bytes", "fail", "not_evaluated"}, {"retried", "fail", "not_evaluated"}, {"shared", "fail", "not_evaluated"},
		{"incomplete", "fail", "not_evaluated"}, {"command_failed", "fail", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f, p := newPipelineFixture(t)
			s := &comparisonFixture{pipelineFixture: p}
			f.h.Jobs = s
			limit := 20
			policy := &api.SandboxPipelineRegressionGate{Mode: tt.mode, MaxDurationGrowthPercent: &limit}
			p.spec.RegressionGate = policy
			base := comparisonReport(uuid.NewString(), 1000, 100, 100)
			curr := comparisonReport(p.stage.RunID, 1200, 121, 121)
			curr.Status = "running"
			curr.Statuses["verify"] = "awaiting_event"
			curr.Estimate.RegressionGate = policy
			s.reports = []agentstore.SandboxPipelineReport{curr, base}
			switch tt.name {
			case "time":
				curr.Attempts[0].Usage.CommandMS++
			case "memory", "missing_peak":
				policy.MaxDurationGrowthPercent = nil
				policy.MaxMemoryGrowthPercent = &limit
				if tt.name == "missing_peak" {
					curr.Attempts[0].Usage.PeakMB = nil
				}
			case "artifact", "zero_bytes":
				policy.MaxDurationGrowthPercent = nil
				policy.MaxArtifactGrowthPercent = &limit
				if tt.name == "zero_bytes" {
					base.Attempts[0].Usage.ArtifactBytes = 0
				}
			case "no_history":
				s.reports = s.reports[:1]
			case "filtered":
				curr.Estimate.Stages[0].Decision.Skip = true
			case "mixed":
				policy.MaxMemoryGrowthPercent = &limit
				policy.MaxArtifactGrowthPercent = &limit
				for i := range s.reports {
					r := &s.reports[i]
					r.Estimate.Stages = append([]api.SandboxPipelineStage{{Name: "build"}}, r.Estimate.Stages...)
					r.Statuses["build"] = "succeeded"
					r.Attempts = append(r.Attempts, agentstore.SandboxPipelineAttempt{Name: "build", JobID: uuid.NewString(),
						Usage: &agentstore.SandboxPipelineMeasurement{SandboxPipelineUsage: api.SandboxPipelineUsage{Attempts: 1, CommandMS: 500}}})
				}
			case "changed":
				s.reports[1].Signature = "old"
			case "retried":
				s.reports[0].Retries = []agentstore.SandboxPipelineRetryRecord{{Name: "verify"}}
			case "shared":
				s.reports[0].Receipts = []agentstore.SandboxPipelineStageReceipt{{Name: "verify", SandboxPipelineReceipt: api.SandboxPipelineReceipt{Mode: api.SandboxPipelineJoined}}}
			case "incomplete":
				curr.Attempts[0].Usage.MissingTimelines = 1
			}
			process := func() {
				t.Helper()
				if err := f.h.ProcessWorkflowStage(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			process()
			if s.plan == nil || s.plan.Check.RegressionGate == nil || s.reads != 0 {
				t.Fatal("gate not locked or evaluated early")
			}
			s.stage.EvaluateGate = true
			s.job.State = api.SandboxJobSucceeded
			if tt.name == "command_failed" {
				s.job.State = api.SandboxJobFailed
				s.job.Progress.Failure = &api.SandboxJobFailure{Code: api.SandboxJobFailureCommandExit}
			}
			process()
			var result api.WorkflowSandboxResult
			if s.event == nil || json.Unmarshal(s.event.Payload, &result) != nil {
				t.Fatal("missing workflow result")
			}
			if tt.name == "command_failed" {
				if result.RegressionGate != nil || result.ErrorCode != api.SandboxJobFailureCommandExit || s.reads != 0 {
					t.Fatal("masked command failure")
				}
				return
			}
			if result.RegressionGate == nil || result.RegressionGate.Outcome != tt.outcome || result.Success() != (tt.outcome != "failed") || s.job.State != api.SandboxJobSucceeded {
				t.Fatalf("result %+v gate %+v", result, result.RegressionGate)
			}
			if tt.outcome == "failed" && result.ErrorCode != "sandbox_pipeline_regression" {
				t.Fatal("missing failure code")
			}
			if tt.name == "mixed" {
				checks := result.RegressionGate.Checks
				if len(checks) != 3 || checks[0].Outcome != "passed" || *checks[0].Current != 1700 ||
					checks[1].Outcome != "not_evaluated" || checks[1].Reason != "missing_measurement" ||
					checks[2].Outcome != "exceeded" || checks[2].Metric != "artifact_bytes" {
					t.Fatalf("gate checks %+v", checks)
				}
			}
			if tt.name != "no_history" && result.RegressionGate.BaselineRunID != base.RunID {
				t.Fatal("wrong baseline")
			}
		})
	}
}

func TestSandboxGateLargeArtifactEquality(t *testing.T) {
	f, p := newPipelineFixture(t)
	limit := 100
	p.spec.RegressionGate = &api.SandboxPipelineRegressionGate{Mode: "fail", MaxArtifactGrowthPercent: &limit}
	curr := comparisonReport(p.stage.RunID, 1, 1, math.MaxInt64-1)
	curr.Estimate.RegressionGate = p.spec.RegressionGate
	s := &comparisonFixture{pipelineFixture: p, reports: []agentstore.SandboxPipelineReport{curr, comparisonReport(uuid.NewString(), 1, 1, math.MaxInt64/2)}}
	f.h.Jobs = s
	if err := f.h.ProcessWorkflowStage(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.stage.EvaluateGate = true
	s.job.State = api.SandboxJobSucceeded
	if err := f.h.ProcessWorkflowStage(t.Context()); err != nil {
		t.Fatal(err)
	}
	var result api.WorkflowSandboxResult
	if s.event == nil || json.Unmarshal(s.event.Payload, &result) != nil || !result.Success() || result.RegressionGate == nil || result.RegressionGate.Outcome != "passed" {
		t.Fatal("overflowed exact threshold")
	}
}
