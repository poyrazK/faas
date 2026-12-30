package sandboxes

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type SandboxWorkflowEvents interface {
	InsertWorkflowEvent(context.Context, *state.WorkflowEvent) error
}

type pipelineCapacityStore interface {
	pipelineDailyStore
	SandboxPipelineCapacity(context.Context, string) (api.SandboxPipelineCapacity, error)
}

type sandboxWorkflowStore interface {
	pipelineCapacityStore
	pipelineComparisonStore
	RetrySandboxWorkflowStage(context.Context, agentstore.SandboxWorkflowStage, agentstore.SandboxJob) (bool, error)
	SettleSandboxPipelineAttempt(context.Context, agentstore.SandboxJob) error
	SandboxPipelineContext(context.Context, agentstore.SandboxWorkflowStage) (api.WorkflowSpec, *agentstore.SandboxPipelinePlan, error)
	LockSandboxPipelinePlan(context.Context, agentstore.SandboxWorkflowStage, *agentstore.SandboxPipelinePlan) (*agentstore.SandboxPipelinePlan, error)
	LastSuccessfulSandboxPipelinePlan(context.Context, string, string, string) (*agentstore.SandboxPipelinePlan, error)
	ClaimSandboxWorkflowStage(context.Context) (agentstore.SandboxWorkflowStage, error)
	FinishSandboxWorkflowStage(context.Context, agentstore.SandboxWorkflowStage) error
	SandboxJobDefinition(context.Context, string, string, int) (api.SandboxJobDefinition, error)
}

var _ sandboxWorkflowStore = (*agentstore.Store)(nil)

type pipelineReuseStore interface {
	CancelUnsharedPipelineJob(context.Context, string, string) error
	SandboxPipelineSharedInput(context.Context, agentstore.SandboxWorkflowStage, string) (bool, error)
	SandboxPipelineReceiptJob(context.Context, string, string) (string, error)
}

var _ pipelineReuseStore = (*agentstore.Store)(nil)

func (h *Handler) runWorkflowStages(ctx context.Context) {
	ticker := time.NewTicker(jobStepDelay)
	defer ticker.Stop()
	for ctx.Err() == nil {
		step, stop := context.WithTimeout(ctx, (api.SandboxJobPipelineClaimSeconds-5)*time.Second)
		err := h.ProcessWorkflowStage(step)
		stop()
		if err != nil && !errors.Is(err, agentstore.ErrNotFound) && ctx.Err() == nil && h.Log != nil {
			h.Log.WarnContext(ctx, "process sandbox workflow stage", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// ProcessWorkflowStage performs one admission, cancellation or journal delivery.
// The stage remains durable until terminal teardown and journal acknowledgement.
func (h *Handler) ProcessWorkflowStage(ctx context.Context) error {
	store, ok := h.Jobs.(sandboxWorkflowStore)
	if !ok || h.JobWorkflowEvents == nil || !h.JobPipelines {
		return agentstore.ErrNotFound
	}
	stage, err := store.ClaimSandboxWorkflowStage(ctx)
	if err != nil {
		return err
	}
	shared := stage.Receipt != nil && stage.Receipt.Mode != api.SandboxPipelineExecuted
	if shared && stage.Stopped {
		// Only the producer's handoff owns the session and its teardown.
		return store.FinishSandboxWorkflowStage(ctx, stage)
	}
	var job agentstore.SandboxJob
	if shared {
		job, err = h.Jobs.SandboxJob(ctx, stage.AccountID, stage.Receipt.SourceJobID)
	} else {
		job, err = h.Jobs.SandboxJobByKey(ctx, stage.AccountID, stage.Key())
	}
	if err != nil && !errors.Is(err, agentstore.ErrNotFound) {
		return err
	}
	if err == nil {
		if job.Request.WorkflowStage == nil || (!shared && *job.Request.WorkflowStage != stage.SandboxJobStageLink) ||
			(stage.Receipt != nil && (job.ID != stage.Receipt.SourceJobID || job.AccountID != stage.AccountID)) {
			return errors.New("sandbox workflow receipt mismatch")
		}
		if !job.View().Done() {
			if stage.Stopped && !job.CancelRequested {
				if reuse, ok := store.(pipelineReuseStore); ok {
					return reuse.CancelUnsharedPipelineJob(ctx, stage.AccountID, job.ID)
				}
				_, err = h.Jobs.CancelSandboxJob(ctx, stage.AccountID, job.ID)
				return err
			}
			return nil
		}
		if !shared {
			if err := store.SettleSandboxPipelineAttempt(ctx, job); err != nil {
				return err
			}
		}
	}
	if stage.Stopped {
		return store.FinishSandboxWorkflowStage(ctx, stage)
	}
	var result api.WorkflowSandboxResult
	if err == nil {
		scheduled, retryErr := store.RetrySandboxWorkflowStage(ctx, stage, job)
		if scheduled || retryErr != nil {
			return retryErr
		}
		result = workflowJobResult(job)
		result.Receipt = stage.Receipt
		if shared {
			result.Decision = stage.Decision
		} else {
			result.UsageViolations = job.Request.UsageViolations
		}
	} else if stage.JobID != "" {
		result = failedStage("sandbox_receipt_unavailable")
	} else {
		result, err = h.startWorkflowJob(ctx, store, stage)
		if err != nil || result.State == "" {
			return err
		}
	}
	result.InfrastructureRetries = stage.InfrastructureRetry
	if stage.EvaluateGate && result.Success() {
		if err := applyPipelineGate(ctx, store, stage, &result); err != nil {
			return err
		}
	}
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	if !api.WorkflowEventEnvelopeFits(data) {
		result = api.WorkflowSandboxResult{JobID: result.JobID, State: api.SandboxJobFailed, ErrorCode: "sandbox_result_too_large"}
		data, _ = json.Marshal(result)
	}
	event := stage.EventName()
	err = h.JobWorkflowEvents.InsertWorkflowEvent(ctx, &state.WorkflowEvent{
		ID: uuid.NewSHA1(uuid.NameSpaceOID, []byte(event)).String(), RunID: stage.RunID, EventName: event, Payload: data,
	})
	if err != nil && !errors.Is(err, state.ErrWorkflowNotRunning) && !errors.Is(err, state.ErrWorkflowRunNotFound) {
		return err
	}
	return store.FinishSandboxWorkflowStage(ctx, stage)
}

func failedStage(code string) api.WorkflowSandboxResult {
	return api.WorkflowSandboxResult{State: api.SandboxJobFailed, ErrorCode: code}
}

func workflowJobResult(job agentstore.SandboxJob) api.WorkflowSandboxResult {
	v := job.View()
	result := api.WorkflowSandboxResult{JobID: v.ID, State: v.State, Definition: v.Definition, Outputs: v.Outputs, Artifacts: v.Artifacts, Quality: v.Quality}
	result.Decision = job.Request.PipelineDecision
	result.Diagnostic = v.Diagnostic
	// Single-directory jobs retain their original archive field. Normalize
	// it here so both ways of declaring a directory support handoff.
	if len(result.Artifacts) == 0 && v.Archive != nil && job.Request.Artifact != "" {
		result.Artifacts = []api.SandboxJobArtifact{{Path: job.Request.Artifact, Archive: *v.Archive}}
	}
	if v.Failure != nil {
		result.ErrorCode = v.Failure.Code
	} else if job.Request.MissingQuality(v.Quality) {
		result.ErrorCode = "sandbox_quality_unavailable"
	}
	return result
}

func (h *Handler) startWorkflowJob(ctx context.Context, store sandboxWorkflowStore, stage agentstore.SandboxWorkflowStage) (api.WorkflowSandboxResult, error) {
	var pending api.WorkflowSandboxResult
	acct, err := h.JobAccount(ctx, stage.AccountID)
	if err != nil {
		return pending, err
	}
	if acct.ID != stage.AccountID || !acct.MayDeploy() || !h.JobSteps {
		return failedStage("sandbox_admission_denied"), nil
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "/v1/sandbox-jobs", nil)
	if err != nil {
		return pending, err
	}
	spec, plan, err := store.SandboxPipelineContext(ctx, stage)
	if err != nil {
		return pending, err
	}
	if plan == nil {
		// Never resolve moving inputs midway through a run during rollout.
		if len(spec.Steps) == 0 || spec.Steps[0].Name != stage.StepName {
			return failedStage("sandbox_plan_unavailable"), nil
		}
		source, err := h.pipelineSource(ctx, store, stage)
		if errors.Is(err, agentstore.ErrSandboxPipelineSourceGone) {
			return failedStage("sandbox_source_unavailable"), nil
		}
		if err != nil {
			return pending, err
		}
		refuseSecrets, err := h.pipelineSecretsRefused(ctx, stage.AccountID, spec.Name, source)
		if err != nil {
			return pending, err
		}
		planning := r
		if refuseSecrets == "" {
			planning = r.WithContext(allowTriggerSecrets(ctx))
		}
		candidate, err := h.planPipeline(planning, acct, store, stage.AppID, spec, source, refuseSecrets) //nolint:contextcheck // The planner reads ctx from r, which carries the caller's context.
		if err != nil {
			if ctx.Err() != nil {
				return pending, ctx.Err()
			}
			if errors.Is(err, agentstore.ErrSandboxPipelineBudget) {
				return failedStage("sandbox_pipeline_budget_exceeded"), nil
			}
			if prob := api.AsProblem(err); prob != nil {
				return failedStage(stageProblemCode(prob, "sandbox_preflight_failed")), nil //nolint:nilerr // A customer preflight problem fails the stage; it is not a worker error.
			}
			return pending, err
		}
		plan, err = store.LockSandboxPipelinePlan(ctx, stage, candidate)
		if errors.Is(err, agentstore.ErrSandboxPipelineDebouncing) || errors.Is(err, agentstore.ErrWorkflowStageInactive) {
			return pending, nil
		}
		if err != nil {
			return pending, err
		}
	}
	var locked api.SandboxPipelineStage
	var predecessor string
	var upTo []api.SandboxPipelineStage // The stage and those before it.
	for i, item := range plan.Check.Stages {
		if item.Name == stage.StepName {
			locked, upTo = item, plan.Check.Stages[:i+1]
			if i > 0 {
				predecessor = plan.Check.Stages[i-1].Name
			}
			break
		}
	}
	pin, found := plan.Pins[stage.StepName]
	if !found || locked.Name == "" || locked.Definition.Name != stage.Target.Definition || locked.Definition.Revision <= 0 ||
		(stage.Target.Revision != 0 && stage.Target.Revision != locked.Definition.Revision) {
		return failedStage("sandbox_plan_unavailable"), nil
	}
	if locked.Decision.Skip {
		result := api.WorkflowSandboxResult{State: api.SandboxJobStepSkipped, Definition: &locked.Definition, Decision: &locked.Decision}
		// A filter can stop the chain on the same claim that locks the plan.
		// The remaining steps are skipped by the scheduler without a handoff.
		if gate := plan.Check.RegressionGate; gate != nil {
			result.RegressionGate = &api.SandboxPipelineGateResult{Mode: gate.Mode, Outcome: "not_evaluated", Reason: "incomparable_work"}
		}
		return result, nil
	}
	def, err := store.SandboxJobDefinition(ctx, stage.AccountID, locked.Definition.Name, locked.Definition.Revision)
	if errors.Is(err, agentstore.ErrNotFound) {
		return failedStage("sandbox_definition_unavailable"), nil
	}
	if err != nil {
		return pending, err
	}
	binding := def.Spec.Workflow
	if def.SandboxJobDefinitionRef != locked.Definition || binding == nil || binding.AppID != stage.AppID || def.Spec.ValidateDefinition() != nil {
		return failedStage("sandbox_definition_unavailable"), nil //nolint:nilerr // An invalid stored definition fails the stage.
	}
	if len(def.Spec.Secrets) > 0 {
		code, err := h.checkStageSecrets(ctx, store, stage, spec.Name, locked)
		if err != nil {
			return pending, err
		}
		if code != "" {
			return failedStage(code), nil
		}
		r = r.WithContext(allowTriggerSecrets(ctx))
	}
	source := binding.Source()
	if binding.Repository != "" {
		source.SandboxCheckoutRequest = api.SandboxCheckoutRequest{Repository: locked.Repository, InstallationID: pin.InstallationID, Ref: locked.CommitSHA}
		if h.CheckJobCheckout == nil || !canonicalSandboxSHA(locked.CommitSHA) || pin.InstallationID <= 0 {
			return failedStage("sandbox_source_unavailable"), nil
		}
		checked, prob := h.CheckJobCheckout(ctx, acct, source.SandboxCheckoutRequest)
		if prob != nil || checked != source.SandboxCheckoutRequest {
			return failedStage("sandbox_source_unavailable"), nil //nolint:nilerr // A checkout the account can no longer read fails the stage.
		}
	}
	if binding.SnapshotID != "" && (pin.Snapshot == nil || pin.Snapshot.ID != binding.SnapshotID) {
		return failedStage("sandbox_source_unavailable"), nil
	}
	if def.Spec.Template != "" && (pin.TemplateBuild == nil || pin.TemplateID == "" || pin.TemplateBuild.BuildID != locked.TemplateBuildID) {
		return failedStage("sandbox_template_unavailable"), nil
	}
	var outputs api.SandboxJobOutputs
	if binding.Artifact != "" || binding.PreviousOutputs {
		if stage.PreviousJobID == "" {
			return failedStage("sandbox_input_unavailable"), nil
		}
		previous, err := h.Jobs.SandboxJob(ctx, stage.AccountID, stage.PreviousJobID)
		if err != nil && !errors.Is(err, agentstore.ErrNotFound) {
			return pending, err
		}
		link := previous.Request.WorkflowStage
		prior := workflowJobResult(previous)
		if err != nil || link == nil || !prior.Success() {
			return failedStage("sandbox_input_unavailable"), nil //nolint:nilerr // Only ErrNotFound reaches here: a missing previous job fails the stage.
		}
		if link.RunID != stage.RunID || link.Generation > stage.Generation || predecessor != "" && link.StepName != predecessor {
			reuse, ok := store.(pipelineReuseStore)
			if !ok || predecessor == "" {
				return failedStage("sandbox_input_unavailable"), nil
			}
			allowed, err := reuse.SandboxPipelineSharedInput(ctx, stage, predecessor)
			if err != nil {
				return pending, err
			}
			if !allowed {
				return failedStage("sandbox_input_unavailable"), nil
			}
		}
		if binding.Artifact != "" {
			for _, a := range prior.Artifacts {
				if a.Path == binding.Artifact {
					source.SnapshotID = a.Archive.SnapshotID
					break
				}
			}
			if source.SnapshotID == "" {
				return failedStage("sandbox_artifact_unavailable"), nil
			}
		}
		if binding.PreviousOutputs {
			if len(prior.Outputs) == 0 {
				return failedStage("sandbox_outputs_unavailable"), nil
			}
			outputs = prior.Outputs
		}
	}
	req, prob := source.Resolve(def.Spec)
	if prob != nil {
		return failedStage("sandbox_input_invalid"), nil //nolint:nilerr // Inputs that no longer resolve fail the stage.
	}
	req.RAMMB, req.TimeoutSeconds = locked.RAMMB, locked.TimeoutSeconds
	input := agentstore.SandboxJobInput{CreateSandboxJobRequest: req, Definition: &def.SandboxJobDefinitionRef,
		PipelineDecision: &locked.Decision, SourceSnapshot: pin.Snapshot, TemplateID: pin.TemplateID, TemplateBuild: pin.TemplateBuild,
		RequestedRevision: stage.Target.Revision, WorkflowStage: &stage.SandboxJobStageLink, PreviousOutputs: outputs}
	if from := plan.Source; from != nil {
		input.Concurrency = pullRequestConcurrency(input.Concurrency, from.PullRequestRun())
		// The link names the stage's dependency cache. A pull request's own
		// covers every stage, because its files can reach the later ones.
		if from.Number > 0 || req.Ref == from.HeadSHA {
			input.PullRequest = &from.SandboxJobPullRequestLink
		}
		input.GitHubEvent = stageGitHubEvent(from, upTo)
	}
	_, err = h.admitJob(r, acct, stage.Key(), input)
	if err == nil || errors.Is(err, agentstore.ErrWorkflowStageInactive) || errors.Is(err, agentstore.ErrSandboxPipelineWaiting) {
		return pending, nil
	}
	// A lost acknowledgement can hide a successful commit. Recover by key on
	// the next claim instead of emitting a failed stage while its job runs.
	if _, lookup := h.Jobs.SandboxJobByKey(ctx, stage.AccountID, stage.Key()); lookup == nil {
		return pending, nil
	} else if !errors.Is(lookup, agentstore.ErrNotFound) {
		return pending, lookup
	}
	if reuse, ok := store.(pipelineReuseStore); ok && locked.ReuseTTLSeconds > 0 {
		if _, lookup := reuse.SandboxPipelineReceiptJob(ctx, stage.AccountID, stage.EventName()); lookup == nil {
			return pending, nil
		} else if !errors.Is(lookup, agentstore.ErrNotFound) {
			return pending, lookup
		}
	}
	if ctx.Err() != nil {
		return pending, ctx.Err()
	}
	var rejection *agentstore.SandboxPipelineDailyRejection
	if errors.As(err, &rejection) {
		result := failedStage("sandbox_pipeline_daily_limit_exceeded")
		result.UsageViolations = rejection.Violations
		return result, nil
	}
	if errors.Is(err, agentstore.ErrSandboxPipelineBudget) {
		return failedStage("sandbox_pipeline_budget_exceeded"), nil
	}
	return failedStage(stageProblemCode(api.AsProblem(err), "sandbox_admission_failed")), nil
}
