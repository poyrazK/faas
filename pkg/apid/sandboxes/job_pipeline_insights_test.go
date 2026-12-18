package sandboxes_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxPipelineBudget(t *testing.T) {
	f, s := newPipelineFixture(t)
	s.def.Spec.RAMMB = 1024
	s.def.Spec.Artifacts = []string{"dist"}
	s.spec.Steps = append(s.spec.Steps, api.WorkflowStepSpec{Name: "test-again", DependsOn: []string{"verify"}, Sandbox: s.spec.Steps[0].Sandbox})
	check := func(b api.SandboxPipelineBudget) (api.SandboxPipelineCheck, error) {
		s.spec.Budget = &b
		return f.client.CheckSandboxPipeline(t.Context(), api.SandboxPipelineCheckRequest{AppID: s.stage.AppID, Workflow: s.spec})
	}
	preview, err := check(api.SandboxPipelineBudget{MaxRAMMB: 1024, MaxDurationSeconds: 60, MaxComputeMBSeconds: 61440, MaxArtifactMB: 256})
	if err != nil || preview.Budget == nil || preview.MaxComputeMBSeconds != 61440 || preview.MaxArtifactBytes != 256<<20 || preview.MaxStorageBytes != 256<<20 || preview.MaxCommandSeconds != 60 || preview.PeakRAMMB != 1024 {
		t.Fatalf("budget preview %+v %v", preview, err)
	}
	for name, b := range map[string]api.SandboxPipelineBudget{
		"max_ram_mb":             {MaxRAMMB: 512},
		"max_duration_seconds":   {MaxDurationSeconds: 59},
		"max_compute_mb_seconds": {MaxComputeMBSeconds: 61439},
	} {
		if _, err := check(b); err == nil || !strings.Contains(err.Error(), name) {
			t.Fatalf("expected %s rejection, got %v", name, err)
		}
	}
	if err := f.h.ProcessWorkflowStage(t.Context()); err != nil {
		t.Fatal(err)
	}
	var result api.WorkflowSandboxResult
	if s.event == nil || json.Unmarshal(s.event.Payload, &result) != nil || result.ErrorCode != "sandbox_pipeline_budget_exceeded" || len(f.store.sessions) > 0 || s.plan != nil {
		t.Fatalf("over-budget run allocated resources: %+v", result)
	}
}

type pipelineReportFixture struct {
	*pipelineFixture
	reports []agentstore.SandboxPipelineReport
}

func (s *pipelineReportFixture) SandboxPipelineReports(_ context.Context, owner, run string) ([]agentstore.SandboxPipelineReport, error) {
	if owner != account || run != s.stage.RunID {
		return nil, agentstore.ErrNotFound
	}
	return s.reports, nil
}

func TestSandboxPipelineInsights(t *testing.T) {
	f, p := newPipelineFixture(t)
	s := &pipelineReportFixture{pipelineFixture: p}
	f.h.Jobs = s
	ctx := t.Context()
	build := func(run string, elapsed int64) agentstore.SandboxPipelineReport {
		peak := int64(256)
		return agentstore.SandboxPipelineReport{
			RunID: run, WorkflowName: "ci", Status: "succeeded", Signature: "same",
			Statuses: map[string]string{"test": "succeeded", "report": "skipped"},
			Estimate: api.SandboxPipelineCheck{
				Budget: &api.SandboxPipelineBudget{MaxDurationSeconds: 60, MaxComputeMBSeconds: 61440, MaxArtifactMB: 1},
				Stages: []api.SandboxPipelineStage{
					{Name: "test", RAMMB: 1024, TimeoutSeconds: 60, MaxArtifactBytes: 1 << 20},
					{Name: "report", RAMMB: 512, TimeoutSeconds: 30, Decision: api.SandboxPipelineDecision{Skip: true, Reason: "paths_filtered"}},
				},
			},
			Attempts: []agentstore.SandboxPipelineAttempt{{Name: "test", JobID: uuid.NewString(), Usage: &agentstore.SandboxPipelineMeasurement{
				PeakMB: &peak, MinTimeout: 10, SandboxPipelineUsage: api.SandboxPipelineUsage{
					Attempts: 1, Retries: 1, CommandMS: elapsed, ComputeMBMillis: elapsed * 1024, ProvisioningMS: 1200, ArtifactBytes: 500, Cache: api.SandboxJobCacheInsight{Hits: 2, Misses: 1},
				},
			}}},
		}
	}
	s.reports = append(s.reports, build(s.stage.RunID, 6000))
	for i := 0; i < 5; i++ {
		s.reports = append(s.reports, build(uuid.NewString(), 4000))
	}
	wrong := build(uuid.NewString(), 30000)
	wrong.Signature = "different"
	s.reports = append(s.reports, wrong)
	read := func() api.SandboxPipelineInsights {
		t.Helper()
		result, err := f.client.GetSandboxPipelineInsights(ctx, s.stage.RunID)
		if err != nil || len(result.Stages) != 2 {
			t.Fatalf("insights %+v %v", result, err)
		}
		return result
	}
	out := read()
	if out.ComparableRuns != 5 || out.SlowestStage != "test" || out.SkippedStages != 1 || out.AvoidedMaxComputeMBSeconds != 15360 || out.Usage.ProvisioningMS != 1200 || out.Usage.CommandMS != 6000 || out.Usage.ComputeMBMillis != 6144000 || out.Usage.Cache.Hits != 2 || out.Usage.Retries != 1 || out.Remaining == nil || *out.Remaining.ComputeMBMillis != 54000*1024 || *out.Remaining.ArtifactBytes != (1<<20)-500 {
		t.Fatalf("totals %+v", out)
	}
	advice := out.Stages[0].Recommendations
	if out.CommandMS.Median == nil || *out.CommandMS.Median != 4000 || out.CommandMS.Regression == nil || !*out.CommandMS.Regression || out.Stages[0].CommandMS.Regression == nil || !*out.Stages[0].CommandMS.Regression || advice == nil || advice.RAMMB != 512 || advice.TimeoutSeconds != 10 {
		t.Fatalf("comparison %+v", out)
	}
	active := &s.reports[0]
	active.Status = "running"
	active.Attempts = append(active.Attempts, agentstore.SandboxPipelineAttempt{Name: "test", JobID: uuid.NewString()})
	out = read()
	if out.Usage.Pending != 1 || out.Usage.Attempts != 2 || out.Usage.CommandMS != 6000 || *out.Remaining.DurationMS != 0 || out.CommandMS.Regression != nil || out.Stages[0].Recommendations != nil {
		t.Fatalf("pending resume %+v", out)
	}
	if _, err := f.client.GetSandboxPipelineInsights(ctx, uuid.NewString()); err == nil {
		t.Fatal("read an unrelated run")
	}
}
