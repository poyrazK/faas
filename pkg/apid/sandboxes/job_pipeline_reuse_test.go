package sandboxes_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxPipelineReuseCheck(t *testing.T) {
	f, s, _ := setupBranchPipeline(t)
	s.spec.Steps[0].Reuse = &api.SandboxPipelineReuse{Enabled: true, TTL: "24h"}
	check := func() (api.SandboxPipelineCheck, error) {
		return f.client.CheckSandboxPipeline(t.Context(), api.SandboxPipelineCheckRequest{AppID: s.stage.AppID, Workflow: s.spec})
	}
	if _, err := check(); err == nil {
		t.Fatal("eligible with mutable network")
	}
	s.def.Spec.Network = &api.SandboxNetwork{Mode: api.SandboxNetworkNone}
	out, err := check()
	if err != nil || len(out.Stages) != 1 || out.Stages[0].ReuseTTLSeconds != 86400 || len(f.store.sessions) > 0 || s.plan != nil {
		t.Fatalf("check %+v %v", out, err)
	}
	s.def.Spec.Cache = []api.SandboxJobCache{{Key: "go", Paths: []string{"cache"}}}
	if _, err := check(); err == nil {
		t.Fatal("eligible with mutable dependency cache")
	}
	s.def.Spec.Cache = nil
	s.def.Spec.Template = ""
	if _, err := check(); err == nil {
		t.Fatal("eligible with unversioned runtime")
	}
}

type sharingFixture struct {
	*pipelineFixture
	allowed     bool
	settlements int
}

func (s *sharingFixture) CancelUnsharedPipelineJob(context.Context, string, string) error {
	s.job.CancelRequested = true
	return nil
}
func (s *sharingFixture) SandboxPipelineSharedInput(_ context.Context, stage agentstore.SandboxWorkflowStage, name string) (bool, error) {
	return s.allowed && name == "compile" && stage.PreviousJobID == s.job.ID, nil
}
func (s *sharingFixture) SandboxPipelineReceiptJob(context.Context, string, string) (string, error) {
	return "", agentstore.ErrNotFound
}
func (s *sharingFixture) SettleSandboxPipelineAttempt(context.Context, agentstore.SandboxJob) error {
	s.settlements++
	return nil
}

func TestSandboxPipelineSharedReceipt(t *testing.T) {
	f, p := newPipelineFixture(t)
	s := &sharingFixture{pipelineFixture: p}
	f.h.Jobs = s
	s.job = agentstore.SandboxJob{ID: uuid.NewString(), AccountID: account, State: api.SandboxJobSucceeded}
	s.job.Request.WorkflowStage = &agentstore.SandboxJobStageLink{RunID: uuid.NewString(), StepName: "other"}
	s.job.Request.Artifact = "dist"
	s.job.Progress.Archive = &api.PersistSandboxWorkspaceResponse{SnapshotID: f.request.SnapshotID}
	s.job.Progress.Quality = &api.SandboxJobQuality{Passed: true}
	s.job.Progress.Outputs = api.SandboxJobOutputs{"passed": []byte("true")}
	s.stage.JobID = s.job.ID
	s.stage.Receipt = &api.SandboxPipelineReceipt{ID: uuid.NewString(), SourceJobID: s.job.ID, Mode: api.SandboxPipelineReused}
	s.stage.Decision = &api.SandboxPipelineDecision{Reason: "paths_matched"}
	process := func() {
		t.Helper()
		if err := f.h.ProcessWorkflowStage(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	process()
	var got api.WorkflowSandboxResult
	if s.event == nil || json.Unmarshal(s.event.Payload, &got) != nil || !got.Success() || got.Receipt == nil || *got.Receipt != *s.stage.Receipt || got.Decision.Reason != "paths_matched" || len(got.Artifacts) != 1 || string(got.Outputs["passed"]) != "true" || got.Quality == nil || !got.Quality.Passed || s.settlements != 0 || len(f.store.sessions) > 0 {
		t.Fatalf("lost or charged a reused result %+v", got)
	}
	// Stopping a subscriber only detaches that workflow.
	s.event = nil
	s.job.State = api.SandboxJobRunning
	s.stage.Receipt.Mode = api.SandboxPipelineJoined
	s.stage.Stopped = true
	s.finished = false
	process()
	if s.job.CancelRequested || !s.finished || s.event != nil {
		t.Fatal("cancelled the shared job")
	}
	// A different workflow's result may feed the next stage only through a
	// receipt belonging to the consumer's own preceding stage.
	s.job.State = api.SandboxJobSucceeded
	s.stage.Stopped = false
	s.stage.Receipt = nil
	s.stage.JobID = ""
	s.stage.PreviousJobID = s.job.ID
	s.plan = &agentstore.SandboxPipelinePlan{Check: api.SandboxPipelineCheck{Stages: []api.SandboxPipelineStage{
		{Name: "compile"}, {Name: "verify", Definition: s.def.SandboxJobDefinitionRef, Artifact: "dist", PreviousOutputs: true, RAMMB: 1024, TimeoutSeconds: 30},
	}}, Pins: map[string]agentstore.SandboxPipelinePin{"verify": {}}}
	binding := s.def.Spec.Workflow
	binding.SnapshotID, binding.Artifact, binding.PreviousOutputs = "", "dist", true
	process()
	if len(f.store.sessions) != 0 || s.event == nil || json.Unmarshal(s.event.Payload, &got) != nil || got.ErrorCode != "sandbox_input_unavailable" {
		t.Fatalf("accepted unbound producer %+v", got)
	}
	s.allowed = true
	s.event = nil
	process()
	if len(f.store.sessions) != 1 || s.event != nil || s.job.Request.SnapshotID != f.request.SnapshotID || string(s.job.Request.PreviousOutputs["passed"]) != "true" {
		t.Fatal("lost downstream inputs")
	}
}

func TestSandboxPipelineReuseInsights(t *testing.T) {
	f, p := newPipelineFixture(t)
	s := &pipelineReportFixture{pipelineFixture: p}
	f.h.Jobs = s
	source := uuid.NewString()
	s.reports = []agentstore.SandboxPipelineReport{{
		RunID: p.stage.RunID, Status: "succeeded", WorkflowName: "ci", Signature: "ci",
		Statuses: map[string]string{"one": "succeeded", "two": "succeeded"},
		Estimate: api.SandboxPipelineCheck{Budget: &api.SandboxPipelineBudget{MaxDurationSeconds: 60}, Stages: []api.SandboxPipelineStage{{Name: "one", RAMMB: 512, TimeoutSeconds: 30}, {Name: "two", RAMMB: 1024, TimeoutSeconds: 30}}},
		Receipts: []agentstore.SandboxPipelineStageReceipt{
			{Name: "one", Delivered: true, SandboxPipelineReceipt: api.SandboxPipelineReceipt{ID: uuid.NewString(), Mode: api.SandboxPipelineJoined, SourceJobID: source}},
			{Name: "two", Delivered: true, SandboxPipelineReceipt: api.SandboxPipelineReceipt{ID: uuid.NewString(), Mode: api.SandboxPipelineReused, SourceJobID: source}},
		},
	}}
	out, err := f.client.GetSandboxPipelineInsights(t.Context(), p.stage.RunID)
	if err != nil || out.JoinedStages != 1 || out.ReusedStages != 1 || out.Usage.Attempts != 0 || out.Usage.ComputeMBMillis != 0 || out.AvoidedMaxComputeMBSeconds != 46080 || *out.Remaining.DurationMS != 60000 || out.Stages[0].LatestJobID != source || out.CommandMS.Current != nil {
		t.Fatalf("usage %+v %v", out, err)
	}
}
