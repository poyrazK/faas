package sched_test

// adr: 20261206154100 — Sequential sandbox workflows and stage handoff.

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type pipelineRecorder struct {
	store  *agentstore.Store
	stages []agentstore.SandboxWorkflowStage
}

func (p *pipelineRecorder) EnqueueSandboxWorkflowStage(ctx context.Context, stage agentstore.SandboxWorkflowStage) error {
	if p.store != nil {
		if err := p.store.EnqueueSandboxWorkflowStage(ctx, stage); err != nil {
			return err
		}
		claimed, err := p.store.ClaimSandboxWorkflowStage(ctx)
		if err != nil {
			return err
		}
		stage = claimed
	}
	p.stages = append(p.stages, stage)
	return nil
}

func TestWorkflowSandboxGateAndResume(t *testing.T) {
	t.Run("memory", func(t *testing.T) { testWorkflowSandboxResume(t, state.NewMemStore(), nil) })
	t.Run("postgres", func(t *testing.T) {
		pool := pgtest.OpenMigrated(t)
		if err := db.MigrateUp(t.Context(), pool); err != nil {
			t.Fatal(err)
		}
		testWorkflowSandboxResume(t, state.NewPgStore(pool), agentstore.New(pool))
	})
}

func testWorkflowSandboxResume(t *testing.T, store state.Store, jobs *agentstore.Store) {
	ctx := t.Context()
	resumes := store.(state.WorkflowResumeStore)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	acct, err := store.CreateAccount(ctx, uuid.NewString()+"@example.com", api.PlanPro)
	check(err)
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "pipeline", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 2})
	check(err)
	spec := api.WorkflowSpec{Name: "ci", Steps: []api.WorkflowStepSpec{
		{Name: "test", Sandbox: &api.WorkflowSandboxStep{Definition: "run-tests", Revision: 3}, Changes: &api.SandboxChanges{Include: []string{"backend/**"}}},
		{Name: "build", DependsOn: []string{"test"}, Sandbox: &api.WorkflowSandboxStep{Definition: "production-build"}},
		{Name: "verify", DependsOn: []string{"build"}, Sandbox: &api.WorkflowSandboxStep{Definition: "smoke-test"}},
	}}
	_, err = api.ValidateWorkflowDAG(spec, api.PlanPro)
	check(err)
	defs, err := json.Marshal([]api.WorkflowSpec{spec})
	check(err)
	dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:abc", Status: state.DeployPending, Workflows: defs})
	check(err)
	check(store.MarkDeploymentLive(ctx, dep.ID))
	snapshot, err := json.Marshal(spec)
	check(err)
	run := &state.WorkflowRun{AppID: app.ID, WorkflowName: spec.Name, Input: json.RawMessage("{}"), DefinitionSnapshot: snapshot, ScheduledFor: time.Now().UTC().Add(-time.Second)}
	check(store.CreateWorkflowRun(ctx, run))
	queue := &pipelineRecorder{store: jobs}
	dispatch := func(expected int, status string) {
		t.Helper()
		// Construct a fresh orchestrator to exercise recovery from durable state.
		o := sched.NewWorkflowOrchestrator(store, nil, nil, nil, nil).WithSandboxJobs(queue)
		check(o.DispatchTick(ctx))
		current, err := store.GetWorkflowRun(ctx, run.ID)
		check(err)
		if len(queue.stages) != expected || current.Status != status {
			t.Fatalf("want %d stages and %s, got %+v and %s (%v)", expected, status, queue.stages, current.Status, current.LastError)
		}
	}
	send := func(n int, passed bool) string {
		t.Helper()
		id := uuid.NewString()
		data, err := json.Marshal(api.WorkflowSandboxResult{State: api.SandboxJobSucceeded, JobID: id, Quality: &api.SandboxJobQuality{Passed: passed}})
		check(err)
		check(store.InsertWorkflowEvent(ctx, &state.WorkflowEvent{RunID: run.ID, EventName: queue.stages[n].EventName(), Payload: data}))
		if jobs != nil {
			check(jobs.FinishSandboxWorkflowStage(ctx, queue.stages[n]))
		}
		return id
	}
	dispatch(1, state.WorkflowRunStatusAwaitingEvent)
	// The completion webhook reads the same ordered stage list as insights.
	planned := api.SandboxPipelineCheck{}
	for _, step := range spec.Steps {
		planned.Stages = append(planned.Stages, api.SandboxPipelineStage{Name: step.Name, RAMMB: 1024, TimeoutSeconds: 60})
	}
	if jobs != nil {
		stage := queue.stages[0]
		current, plan, err := jobs.SandboxPipelineContext(ctx, stage)
		check(err)
		if len(current.Steps) != 3 || current.Steps[0].Changes == nil || plan != nil {
			t.Fatal("lost workflow snapshot")
		}
		winner, err := jobs.LockSandboxPipelinePlan(ctx, stage, &agentstore.SandboxPipelinePlan{Signature: "first", Check: planned})
		check(err)
		replay, err := jobs.LockSandboxPipelinePlan(ctx, stage, &agentstore.SandboxPipelinePlan{Signature: "other", Check: planned})
		check(err)
		if winner.Signature != "first" || replay.Signature != "first" {
			t.Fatal("plan was replaced")
		}
	}
	if queue.stages[0].Target.Revision != 3 {
		t.Fatal("lost revision")
	}
	testID := send(0, true)
	dispatch(2, state.WorkflowRunStatusAwaitingEvent)
	if queue.stages[1].PreviousJobID != testID {
		t.Fatal("lost test receipt")
	}
	send(1, false)
	dispatch(2, state.WorkflowRunStatusFailed)
	_, _, _, err = resumes.ResumeWorkflowRun(ctx, state.WorkflowResumeOptions{AppID: app.ID, AccountID: acct.ID, RunID: run.ID})
	check(err)
	dispatch(3, state.WorkflowRunStatusAwaitingEvent)
	retry := queue.stages[2]
	if jobs != nil {
		_, locked, err := jobs.SandboxPipelineContext(ctx, retry)
		check(err)
		if locked == nil || locked.Signature != "first" {
			t.Fatal("resume lost the pipeline plan")
		}
	}
	if retry.StepName != "build" || retry.Generation != 1 || retry.PreviousJobID != testID || retry.Key() == queue.stages[1].Key() {
		t.Fatalf("resume %+v", retry)
	}
	buildID := send(2, true)
	dispatch(4, state.WorkflowRunStatusAwaitingEvent)
	if queue.stages[3].PreviousJobID != buildID {
		t.Fatal("lost build receipt")
	}
	// Expire the parked wait without sleeping for the workflow time limit.
	_, expired, err := store.ResolveWorkflowEventWait(ctx, run.ID, "verify", queue.stages[3].EventName(), time.Nanosecond, false)
	check(err)
	if !expired {
		t.Fatal("stage did not expire")
	}
	_, _, _, err = resumes.ResumeWorkflowRun(ctx, state.WorkflowResumeOptions{AppID: app.ID, AccountID: acct.ID, RunID: run.ID, ExpectedResumeCount: 1})
	check(err)
	steps, err := store.GetWorkflowSteps(ctx, run.ID)
	check(err)
	for _, s := range steps {
		if s.StepName == "verify" && s.StartedAt != nil {
			t.Fatal("resumed wait inherited the expired deadline")
		}
	}
	send(3, true) // Late success for the old generation.
	dispatch(5, state.WorkflowRunStatusAwaitingEvent)
	send(4, true)
	dispatch(5, state.WorkflowRunStatusSucceeded)

	// A filtered first stage closes its descendants without queueing VMs.
	run = &state.WorkflowRun{AppID: app.ID, WorkflowName: spec.Name, Input: json.RawMessage("{}"), DefinitionSnapshot: snapshot, ScheduledFor: time.Now().UTC().Add(-time.Second)}
	check(store.CreateWorkflowRun(ctx, run))
	dispatch(6, state.WorkflowRunStatusAwaitingEvent)
	skipped := queue.stages[5]
	if jobs != nil {
		for i := range planned.Stages {
			planned.Stages[i].Decision.Skip = true
		}
		_, err = jobs.LockSandboxPipelinePlan(ctx, skipped, &agentstore.SandboxPipelinePlan{Signature: "skipped", Check: planned})
		check(err)
	}
	result, err := json.Marshal(api.WorkflowSandboxResult{State: api.SandboxJobStepSkipped, Decision: &api.SandboxPipelineDecision{Skip: true, Reason: "paths_filtered"}})
	check(err)
	check(store.InsertWorkflowEvent(ctx, &state.WorkflowEvent{RunID: run.ID, EventName: skipped.EventName(), Payload: result}))
	if jobs != nil {
		check(jobs.FinishSandboxWorkflowStage(ctx, skipped))
	}
	dispatch(6, state.WorkflowRunStatusSucceeded)
	steps, err = store.GetWorkflowSteps(ctx, run.ID)
	check(err)
	for _, s := range steps {
		if s.Status != state.WorkflowStepStatusSkipped || s.SkipReason == nil || s.Attempt != 0 {
			t.Fatalf("unexpected skip %+v", s)
		}
		if s.StepName == "test" {
			var receipt api.WorkflowSandboxResult
			check(json.Unmarshal(s.Output, &receipt))
			if receipt.Decision == nil || receipt.Decision.Reason != "paths_filtered" {
				t.Fatal("missing comparison evidence")
			}
		} else if *s.SkipReason != state.WorkflowSkipDependencySkipped {
			t.Fatal("lost dependency reason")
		}
	}
	if jobs != nil {
		prior, err := jobs.LastSuccessfulSandboxPipelinePlan(ctx, acct.ID, app.ID, spec.Name)
		check(err)
		if prior == nil || prior.Signature != "first" {
			t.Fatal("filtered run replaced the successful baseline")
		}
		foreign, err := jobs.LastSuccessfulSandboxPipelinePlan(ctx, uuid.NewString(), app.ID, spec.Name)
		check(err)
		if foreign != nil {
			t.Fatal("found another account's plan")
		}
	}

	// A successful final job can fail its workflow's regression policy.
	// Preserve the receipt through the scheduler's normal journal path.
	limit := 20
	spec.Steps = spec.Steps[:1]
	spec.RegressionGate = &api.SandboxPipelineRegressionGate{Mode: "fail", MaxDurationGrowthPercent: &limit}
	snapshot, err = json.Marshal(spec)
	check(err)
	run = &state.WorkflowRun{AppID: app.ID, WorkflowName: spec.Name, Input: json.RawMessage("{}"), DefinitionSnapshot: snapshot, ScheduledFor: time.Now().UTC().Add(-time.Second)}
	check(store.CreateWorkflowRun(ctx, run))
	n := len(queue.stages)
	dispatch(n+1, state.WorkflowRunStatusAwaitingEvent)
	final := queue.stages[n]
	if jobs != nil {
		_, err = jobs.LockSandboxPipelinePlan(ctx, final, &agentstore.SandboxPipelinePlan{
			Signature: "gated", Check: api.SandboxPipelineCheck{RegressionGate: spec.RegressionGate, Stages: []api.SandboxPipelineStage{{Name: final.StepName}}},
		})
		check(err)
	}
	gate := &api.SandboxPipelineGateResult{Outcome: "failed", Mode: "fail", BaselineRunID: uuid.NewString()}
	result, err = json.Marshal(api.WorkflowSandboxResult{JobID: uuid.NewString(), State: api.SandboxJobSucceeded, ErrorCode: "sandbox_pipeline_regression", RegressionGate: gate})
	check(err)
	check(store.InsertWorkflowEvent(ctx, &state.WorkflowEvent{RunID: run.ID, EventName: final.EventName(), Payload: result}))
	if jobs != nil {
		check(jobs.FinishSandboxWorkflowStage(ctx, final))
	}
	dispatch(n+1, state.WorkflowRunStatusFailed)
	steps, err = store.GetWorkflowSteps(ctx, run.ID)
	check(err)
	if len(steps) != 1 || steps[0].Status != state.WorkflowStepStatusFailed {
		t.Fatalf("gate did not fail workflow step: %+v", steps)
	}
	var receipt api.WorkflowSandboxResult
	check(json.Unmarshal(steps[0].Output, &receipt))
	if receipt.RegressionGate == nil || receipt.RegressionGate.BaselineRunID != gate.BaselineRunID || receipt.Success() {
		t.Fatal("lost regression receipt")
	}
	if jobs != nil {
		reports, err := jobs.SandboxPipelineReports(ctx, acct.ID, run.ID)
		check(err)
		if reports[0].GateResult == nil || reports[0].GateResult.Outcome != "failed" {
			t.Fatal("gate outcome not retained")
		}
	}
}
