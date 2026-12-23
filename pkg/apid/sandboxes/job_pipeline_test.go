package sandboxes_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type pipelineFixture struct {
	*sandboxJobFixtureStore
	daily                  api.SandboxPipelineDailyUsage
	stage                  agentstore.SandboxWorkflowStage
	def                    api.SandboxJobDefinition
	defs                   map[string]api.SandboxJobDefinition
	spec                   api.WorkflowSpec
	plan, prior            *agentstore.SandboxPipelinePlan
	locks                  int
	event                  *state.WorkflowEvent
	failDelivery, finished bool
}

func (s *pipelineFixture) SandboxPipelineDailyUsage(_ context.Context, owner, app, workflow string, p *api.SandboxPipelineUsagePolicy) (api.SandboxPipelineDailyUsage, error) {
	if owner != account || (app != "" && app != s.stage.AppID) {
		return api.SandboxPipelineDailyUsage{}, agentstore.ErrNotFound
	}
	usage := s.daily
	if workflow != "" {
		usage.Workflow = &api.SandboxPipelineDailyBalance{Policy: p}
	}
	return usage, nil
}

func (s *pipelineFixture) SetSandboxPipelineAppPolicy(_ context.Context, owner, app string, p *api.SandboxPipelineUsagePolicy) (api.SandboxPipelineDailyUsage, error) {
	if owner != account || app != s.stage.AppID {
		return api.SandboxPipelineDailyUsage{}, agentstore.ErrNotFound
	}
	s.daily.App.Policy = p
	return s.daily, nil
}

func (s *pipelineFixture) SandboxPipelineCapacity(_ context.Context, owner string) (api.SandboxPipelineCapacity, error) {
	if owner != account {
		return api.SandboxPipelineCapacity{}, agentstore.ErrNotFound
	}
	return api.SandboxPipelineCapacity{ConcurrentLimit: 5, QueueLimit: 100, Pressure: "available"}, nil
}

func (s *pipelineFixture) RetrySandboxWorkflowStage(context.Context, agentstore.SandboxWorkflowStage, agentstore.SandboxJob) (bool, error) {
	return false, nil
}

func (s *pipelineFixture) SandboxPipelineComparisonReports(context.Context, string, string, string) ([]agentstore.SandboxPipelineReport, error) {
	return nil, agentstore.ErrNotFound
}

func (s *pipelineFixture) SettleSandboxPipelineAttempt(context.Context, agentstore.SandboxJob) error {
	return nil
}

func (s *pipelineFixture) ClaimSandboxWorkflowStage(context.Context) (agentstore.SandboxWorkflowStage, error) {
	return s.stage, nil
}
func (s *pipelineFixture) FinishSandboxWorkflowStage(_ context.Context, stage agentstore.SandboxWorkflowStage) error {
	if stage.Key() != s.stage.Key() {
		return errors.New("incorrect handoff")
	}
	s.finished = true
	return nil
}
func (s *pipelineFixture) SandboxJobDefinition(_ context.Context, owner, name string, revision int) (api.SandboxJobDefinition, error) {
	def := s.def
	if other, ok := s.defs[name]; ok && (name != def.Name || revision == other.Revision) {
		def = other
	}
	if owner != account || name != def.Name || revision != 0 && revision != def.Revision {
		return api.SandboxJobDefinition{}, agentstore.ErrNotFound
	}
	return def, nil
}
func (s *pipelineFixture) SandboxPipelineContext(context.Context, agentstore.SandboxWorkflowStage) (api.WorkflowSpec, *agentstore.SandboxPipelinePlan, error) {
	return s.spec, s.plan, nil
}
func (s *pipelineFixture) LockSandboxPipelinePlan(_ context.Context, _ agentstore.SandboxWorkflowStage, plan *agentstore.SandboxPipelinePlan) (*agentstore.SandboxPipelinePlan, error) {
	s.locks++
	if s.plan == nil {
		s.plan = plan
	}
	return s.plan, nil
}
func (s *pipelineFixture) LastSuccessfulSandboxPipelinePlan(context.Context, string, string, string) (*agentstore.SandboxPipelinePlan, error) {
	return s.prior, nil
}
func (s *pipelineFixture) InsertWorkflowEvent(_ context.Context, e *state.WorkflowEvent) error {
	s.event = e
	if s.failDelivery {
		return errors.New("lost ack")
	}
	return nil
}
func newPipelineFixture(t *testing.T) (*stepFixture, *pipelineFixture) {
	t.Helper()
	f := newStepFixture(t)
	s := &pipelineFixture{sandboxJobFixtureStore: f.jobs}
	s.stage = agentstore.SandboxWorkflowStage{SandboxJobStageLink: agentstore.SandboxJobStageLink{RunID: uuid.NewString(), StepName: "verify", Generation: 1}, AccountID: account, AppID: uuid.NewString(), Target: api.WorkflowSandboxStep{Definition: "smoke-test", Revision: 2}}
	s.def = api.SandboxJobDefinition{SandboxJobDefinitionRef: api.SandboxJobDefinitionRef{Name: "smoke-test", Revision: 2}, Spec: f.request}
	s.def.Spec.SnapshotID = ""
	s.def.Spec.Workflow = &api.SandboxJobWorkflowBinding{AppID: s.stage.AppID, SnapshotID: f.request.SnapshotID}
	f.h.JobPipelines = true
	f.h.Jobs = s
	f.h.JobWorkflowEvents = s
	s.spec = api.WorkflowSpec{Name: "ci", Steps: []api.WorkflowStepSpec{{Name: s.stage.StepName, Sandbox: &s.stage.Target}}}
	f.h.JobApp = func(context.Context, string) (state.App, error) {
		return state.App{ID: s.stage.AppID, AccountID: account}, nil
	}
	f.h.JobAccount = func(context.Context, string) (state.Account, error) {
		acct := pro()
		acct.Status = state.AccountActive
		return acct, nil
	}
	return f, s
}
func TestSandboxJobPipelineHandoff(t *testing.T) {
	f, s := newPipelineFixture(t)
	s.stage.PreviousJobID = uuid.NewString()
	// The preceding build already prepared the immutable plan.
	s.plan = &agentstore.SandboxPipelinePlan{Check: api.SandboxPipelineCheck{Stages: []api.SandboxPipelineStage{{Name: "verify", Definition: s.def.SandboxJobDefinitionRef, Artifact: "dist", PreviousOutputs: true, TimeoutSeconds: 30, RAMMB: 1024}}}, Pins: map[string]agentstore.SandboxPipelinePin{"verify": {}}}
	binding := s.def.Spec.Workflow
	binding.SnapshotID, binding.Artifact, binding.PreviousOutputs = "", "dist", true
	prior := agentstore.SandboxJob{ID: s.stage.PreviousJobID, State: api.SandboxJobSucceeded, AccountID: account}
	prior.Request.WorkflowStage = &agentstore.SandboxJobStageLink{RunID: s.stage.RunID, StepName: "build"}
	prior.Progress.Artifacts = []api.SandboxJobArtifact{{Path: "other", Archive: api.PersistSandboxWorkspaceResponse{SnapshotID: uuid.NewString()}}, {Path: "dist", Archive: api.PersistSandboxWorkspaceResponse{SnapshotID: f.request.SnapshotID}}}
	prior.Progress.Outputs = api.SandboxJobOutputs{"count": json.RawMessage("17")}
	s.history = []sandboxJobFixtureEntry{{key: "earlier", job: prior}}
	process := func() {
		t.Helper()
		if err := f.h.ProcessWorkflowStage(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	process()
	process()
	if len(f.store.sessions) != 1 || s.finished || s.event != nil || s.job.Request.SnapshotID != f.request.SnapshotID || s.job.Request.Workflow != nil || s.job.Request.Definition.Revision != 2 {
		t.Fatalf("admission %+v %+v", s.job.Request, s.event)
	}
	f.store.sessions[0].State = agentstore.SandboxReady
	done := f.finish(t)
	if done.State != api.SandboxJobSucceeded || done.WorkflowRunID != s.stage.RunID || done.WorkflowStep != "verify" || len(f.inputs) != 1 || f.inputs[0] != `{"count":17}` {
		t.Fatalf("job %s inputs %v", done.State, f.inputs)
	}
	s.job.Progress.Quality = &api.SandboxJobQuality{Passed: false}
	s.failDelivery = true
	if err := f.h.ProcessWorkflowStage(t.Context()); err == nil || s.finished || s.event == nil {
		t.Fatal("lost pending receipt")
	}
	id := s.event.ID
	s.failDelivery = false
	process()
	var receipt api.WorkflowSandboxResult
	if err := json.Unmarshal(s.event.Payload, &receipt); err != nil || !s.finished || s.event.ID != id || s.event.EventName != s.stage.EventName() || receipt.JobID != done.ID || receipt.Success() || receipt.Quality == nil {
		t.Fatalf("gate result %+v %v", receipt, err)
	}
}
func TestSandboxJobPipelineSingleArtifactAndMissingGate(t *testing.T) {
	f, s := newPipelineFixture(t)
	s.def.Spec.Artifact = "dist"
	if err := f.h.ProcessWorkflowStage(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(f.store.sessions) != 1 {
		t.Fatal("no job")
	}
	f.store.sessions[0].State = agentstore.SandboxReady
	done := f.finish(t)
	if done.Archive == nil || done.State != api.SandboxJobSucceeded {
		t.Fatalf("archive %+v", done.Archive)
	}
	// Simulate a retained receipt from a worker that never wrote the
	// verdict for the assertions in the request.
	s.job.Request.Assertions = []api.SandboxJobAssertion{{Field: "count"}}
	if err := f.h.ProcessWorkflowStage(t.Context()); err != nil {
		t.Fatal(err)
	}
	var result api.WorkflowSandboxResult
	if s.event == nil || json.Unmarshal(s.event.Payload, &result) != nil || len(result.Artifacts) != 1 || result.Artifacts[0].Path != "dist" || result.Artifacts[0].Archive.SnapshotID != done.Archive.SnapshotID || result.ErrorCode != "sandbox_quality_unavailable" || result.Success() {
		t.Fatalf("result %+v", result)
	}
}

func TestSandboxJobPipelineRejectionAndCancellation(t *testing.T) {
	for _, reason := range []string{"other app", "no grant", "no previous job", "stopped"} {
		t.Run(reason, func(t *testing.T) {
			f, s := newPipelineFixture(t)
			switch reason {
			case "other app":
				s.stage.AppID = uuid.NewString()
			case "no grant":
				s.def.Spec.Workflow = nil
			case "no previous job":
				s.def.Spec.Workflow.PreviousOutputs = true
			case "stopped":
				s.stage.Stopped = true
			}
			if err := f.h.ProcessWorkflowStage(t.Context()); err != nil {
				t.Fatal(err)
			}
			if !s.finished || len(f.store.sessions) != 0 || (s.event == nil) != s.stage.Stopped {
				t.Fatal("invalid job admission")
			}
		})
	}
	f, s := newPipelineFixture(t)
	if err := f.h.ProcessWorkflowStage(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.stage.Stopped = true
	if err := f.h.ProcessWorkflowStage(t.Context()); err != nil || !s.job.CancelRequested || s.finished {
		t.Fatalf("did not wait for teardown %v", err)
	}
	if done := f.finish(t); done.State != api.SandboxJobCancelled {
		t.Fatal(done.State)
	}
	if err := f.h.ProcessWorkflowStage(t.Context()); err != nil || !s.finished || s.event != nil {
		t.Fatalf("cancel cleanup %v", err)
	}
}
