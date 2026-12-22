package sched

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// The orchestrator owns dependency decisions and the workflow journal.
// apid consumes the handoff and performs normal sandbox job admission.
type WorkflowSandboxJobs interface {
	EnqueueSandboxWorkflowStage(context.Context, agentstore.SandboxWorkflowStage) error
}

func (o *WorkflowOrchestrator) WithSandboxJobs(jobs WorkflowSandboxJobs) *WorkflowOrchestrator {
	o.sandboxJobs = jobs
	return o
}

func (o *WorkflowOrchestrator) executeSandboxStep(ctx context.Context, run *state.WorkflowRun, step *state.WorkflowStep, spec api.WorkflowStepSpec, steps map[string]*state.WorkflowStep, all []api.WorkflowStepSpec) (bool, error) {
	fail := func(message string) (bool, error) {
		return o.failWorkflowStepBeforeStart(ctx, run, step, spec, nil, message)
	}
	if o.sandboxJobs == nil || run.PlatformTenantID != "" {
		return fail("sandbox pipelines are unavailable for this workflow")
	}
	if err := api.ValidateSandboxPipeline(api.WorkflowSpec{Steps: all}); err != nil {
		return fail(err.Error())
	}
	stage := agentstore.SandboxWorkflowStage{AppID: run.AppID, Target: *spec.Sandbox,
		SandboxJobStageLink: agentstore.SandboxJobStageLink{RunID: run.ID, StepName: step.StepName, Generation: run.ResumeCount}}
	if step.Status == state.WorkflowStepStatusPending {
		if len(spec.DependsOn) > 0 {
			prior := steps[spec.DependsOn[0]]
			var result api.WorkflowSandboxResult
			if prior == nil || prior.Status != state.WorkflowStepStatusSucceeded || json.Unmarshal(prior.Output, &result) != nil || !result.Success() {
				return fail("the preceding sandbox stage has no successful result")
			}
			stage.PreviousJobID = result.JobID
		}
		if err := o.sandboxJobs.EnqueueSandboxWorkflowStage(ctx, stage); err != nil {
			return false, fmt.Errorf("enqueue sandbox workflow stage: %w", err)
		}
	}
	event, timeout := stage.EventName(), api.WorkflowSandboxTimeout(spec)
	evt, deadline, err := o.store.ParkWorkflowEvent(ctx, run.ID, step.StepName, event, timeout)
	if err != nil {
		return false, err
	}
	if evt == nil && !time.Now().UTC().Before(deadline) {
		var timedOut bool
		evt, timedOut, err = o.store.ResolveWorkflowEventWait(ctx, run.ID, step.StepName, event, timeout, false)
		if err != nil || timedOut {
			return timedOut, err
		}
	}
	if evt == nil {
		return false, nil
	}
	var result api.WorkflowSandboxResult
	if json.Unmarshal(evt.Payload, &result) != nil {
		return fail("invalid sandbox stage result")
	}
	if result.State == api.SandboxJobStepSkipped && result.JobID == "" && result.Decision != nil && result.Decision.Skip && result.ErrorCode == "" {
		return true, o.store.MarkWorkflowStepStatus(ctx, run.ID, step.StepName, state.WorkflowStepStatusSkipped, step.Attempt, evt.Payload, nil)
	}
	status, kind := state.WorkflowStepStatusSucceeded, events.WorkflowStepSucceeded
	var failure *string
	if !result.Success() {
		status, kind = state.WorkflowStepStatusFailed, events.WorkflowStepFailed
		message := "sandbox stage " + step.StepName + " failed"
		if result.ErrorCode != "" {
			message += " (" + result.ErrorCode + ")"
		} else if result.Quality != nil && !result.Quality.Passed {
			message += " (quality gate failed)"
		}
		failure = &message
	}
	if err := o.store.MarkWorkflowStepStatus(ctx, run.ID, step.StepName, status, step.Attempt+1, evt.Payload, failure); err != nil {
		return false, err
	}
	o.emitAudit(ctx, kind, map[string]any{"run_id": run.ID, "app_id": run.AppID, "step_name": step.StepName, "sandbox_job_id": result.JobID, "status": status})
	if failure != nil {
		return true, o.store.MarkWorkflowRunStatus(ctx, run.ID, state.WorkflowRunStatusFailed, nil, failure)
	}
	return true, nil
}
