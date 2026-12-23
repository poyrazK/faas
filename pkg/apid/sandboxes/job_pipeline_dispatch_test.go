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

func TestSandboxDispatchPreflight(t *testing.T) {
	f, s, _ := setupBranchPipeline(t)
	s.spec.Supersession = &api.SandboxPipelineSupersession{Policy: "latest_only", Scope: "branch", DebounceSeconds: 15}
	s.spec.Steps[0].Sandbox.InfrastructureRetries = 2
	check := func() (api.SandboxPipelineCheck, error) {
		return f.client.CheckSandboxPipeline(t.Context(), api.SandboxPipelineCheckRequest{AppID: s.stage.AppID, Workflow: s.spec})
	}
	out, err := check()
	if err != nil || out.Capacity == nil || out.Capacity.Pressure != "available" || out.Capacity.ConcurrentLimit != 5 {
		t.Fatalf("missing preflight capacity: %+v %v", out.Capacity, err)
	}
	if err != nil || out.Supersession == nil || out.Supersession.DebounceSeconds != 15 || len(out.Stages) != 1 || out.Stages[0].InfrastructureRetries != 2 {
		t.Fatalf("policy missing: %+v %v", out, err)
	}
	s.def.Spec.Workflow.Ref = strings.Repeat("a", 40)
	if _, err = check(); err == nil {
		t.Fatal("accepted supersession for a commit")
	}
	s.spec.Steps[0].Changes = nil
	s.def.Spec.Workflow = &api.SandboxJobWorkflowBinding{AppID: s.stage.AppID, SnapshotID: f.request.SnapshotID}
	if _, err = check(); err == nil {
		t.Fatal("accepted supersession without a branch")
	}
	if len(f.store.sessions) != 0 || s.plan != nil {
		t.Fatal("preflight created resources")
	}
}

func TestSandboxJobDiagnostics(t *testing.T) {
	exit := 137
	job := agentstore.SandboxJob{State: api.SandboxJobFailed}
	job.Request.AdmittedRAMMB = 1024
	job.Request.Ref = strings.Repeat("a", 40)
	job.Progress.Failure = &api.SandboxJobFailure{Code: api.SandboxJobFailureCommandExit, Phase: api.SandboxJobPhaseCommand}
	job.Progress.ExitCode = &exit
	job.Progress.Memory = &api.SandboxJobMemoryUsage{Final: true, Samples: 3, ExpectedSamples: 3, PeakPrivateMB: 1000}
	expect := func(category string, eligible bool) {
		t.Helper()
		d := job.View().Diagnostic
		if d == nil || d.Category != category || d.RetryEligible != eligible || d.Recommendation == "" {
			t.Fatalf("expected %s eligible=%v, got %+v", category, eligible, d)
		}
	}
	expect("memory_pressure", false)
	job.Progress.Memory.Final = false
	expect("command", false)
	exit = 1
	job.Progress.Logs.Stderr = []byte("ModuleNotFoundError: private-name")
	expect("missing_dependency", false)
	raw, err := json.Marshal(job.View().Diagnostic)
	if err != nil || strings.Contains(string(raw), "private-name") {
		t.Fatal("log text copied into diagnostic")
	}
	job.Progress.Logs.Stderr = append(job.Progress.Logs.Stderr, make([]byte, api.SandboxJobDiagnosticLogBytes)...)
	expect("command", false)
	job.Progress.Failure.Code = api.SandboxJobFailureTimeBudget
	expect("timeout", false)
	job.Progress.Failure = &api.SandboxJobFailure{Phase: api.SandboxJobPhaseSavingReport, Code: api.CodeCapacity}
	job.Progress.Problem = api.ErrCapacity("unavailable")
	expect("artifact_capture", false)
	job.Progress.ExitCode = nil
	job.Progress.Failure.Phase = api.SandboxJobPhasePreparingSource
	expect("checkout", false)
	job.Progress.Outcome = &api.SandboxJobOutcome{CommandStatus: api.SandboxJobCommandNotStarted}
	expect("checkout", true)
	job.Progress.Failure.Code = api.CodeSourceRefUnavailable
	expect("checkout", false)
	job.Progress.Failure.Code = api.CodeSandboxWorkspaceUnavailable
	expect("workspace", true)
	job.Progress.Failure.Code = api.SandboxJobFailureNodeEvacuated
	expect("infrastructure", true)
	job.Progress.Outcome.CommandStatus = api.SandboxJobCommandUnknown
	expect("infrastructure", false)
	job.Progress.Outcome.CommandStatus = api.SandboxJobCommandNotStarted
	job.Progress.Steps = []api.SandboxJobStepResult{{}}
	expect("infrastructure", false)
	job.Progress.Steps = nil
	job.Request.TemplateBuild = &agentstore.SandboxJobTemplateBuild{SandboxTemplateSpec: agentstore.SandboxTemplateSpec{ReadyCmd: "check"}}
	expect("infrastructure", false)
	job.Request.TemplateBuild = nil
	job.Request.Ref = "main"
	expect("infrastructure", false)
	job.CancelRequested = true
	if job.View().Diagnostic != nil {
		t.Fatal("diagnosed a cancellation")
	}
	job.CancelRequested = false
	job.Progress = agentstore.SandboxJobProgress{Quality: &api.SandboxJobQuality{Passed: false}}
	job.State = api.SandboxJobSucceeded
	expect("quality_gate", false)
	job.Progress.Quality.Passed = true
	if job.View().Diagnostic != nil {
		t.Fatal("diagnosed successful job")
	}
}

type dispatchFixture struct {
	*pipelineFixture
	retry bool
}

func (s *dispatchFixture) RetrySandboxWorkflowStage(_ context.Context, _ agentstore.SandboxWorkflowStage, j agentstore.SandboxJob) (bool, error) {
	return s.retry && j.View().Diagnostic != nil && j.View().Diagnostic.RetryEligible, nil
}

func TestSandboxDispatchRetryDelivery(t *testing.T) {
	f, p := newPipelineFixture(t)
	s := &dispatchFixture{pipelineFixture: p, retry: true}
	f.h.Jobs = s
	process := func() {
		t.Helper()
		if err := f.h.ProcessWorkflowStage(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	process()
	s.job.State = api.SandboxJobFailed
	s.job.Progress.Failure = &api.SandboxJobFailure{Code: api.SandboxJobFailureVMLost, Phase: api.SandboxJobPhaseProvisioning}
	s.job.Progress.Outcome = &api.SandboxJobOutcome{CommandStatus: api.SandboxJobCommandNotStarted}
	process()
	if s.event != nil || s.finished {
		t.Fatal("failed attempt closed workflow wait")
	}
	s.retry = false
	process()
	var result api.WorkflowSandboxResult
	if s.event == nil || json.Unmarshal(s.event.Payload, &result) != nil || result.Diagnostic == nil || result.Diagnostic.Category != "infrastructure" || !s.finished {
		t.Fatalf("missing final failure: %+v", result)
	}
}

func TestSandboxDispatchInsights(t *testing.T) {
	f, p := newPipelineFixture(t)
	r := agentstore.SandboxPipelineReport{RunID: p.stage.RunID, Status: "failed", SupersededBy: uuid.NewString(),
		Estimate: api.SandboxPipelineCheck{Stages: []api.SandboxPipelineStage{{Name: "verify", RAMMB: 1024, TimeoutSeconds: 60}, {Name: "build", RAMMB: 512, TimeoutSeconds: 10}}},
		Statuses: map[string]string{"verify": "skipped"}, Attempts: []agentstore.SandboxPipelineAttempt{{Name: "verify", JobID: uuid.NewString()}},
		Retries: []agentstore.SandboxPipelineRetryRecord{{Name: "verify", SandboxPipelineRetry: api.SandboxPipelineRetry{Attempt: 1, JobID: uuid.NewString()}}},
	}
	f.h.Jobs = &pipelineReportFixture{pipelineFixture: p, reports: []agentstore.SandboxPipelineReport{r}}
	out, err := f.client.GetSandboxPipelineInsights(t.Context(), p.stage.RunID)
	if err != nil || out.Capacity == nil || out.Capacity.QueueLimit != 100 || out.Estimate.Capacity != nil {
		t.Fatalf("expected live capacity separate from estimate: %+v", out)
	}
	if err != nil || out.SupersededBy != r.SupersededBy || out.SupersededStages != 1 || out.AvoidedMaxComputeMBSeconds != 5120 ||
		len(out.Stages) != 2 || len(out.Stages[0].InfrastructureRetries) != 1 || out.Stages[1].Decision.Reason != "superseded" {
		t.Fatalf("unexpected dispatch summary %+v %v", out, err)
	}
}
