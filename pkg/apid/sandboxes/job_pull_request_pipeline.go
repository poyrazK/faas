package sandboxes

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/workflowstart"
)

// JobWorkflowRuns starts and cancels workflow runs.
type JobWorkflowRuns interface {
	workflowstart.Store
	CancelWorkflowRun(ctx context.Context, id, reason string) (*state.WorkflowRun, error)
}

// pullRequestPipelineStore is the durable side of triggers that run a pipeline
// (ADR-20261223224611 amendment 5).
type pullRequestPipelineStore interface {
	FindSandboxJobPullRequestWorkflow(context.Context, agentstore.SandboxJobPullRequestRun) (string, error)
	StartSandboxJobPullRequestWorkflow(context.Context, agentstore.SandboxJobPullRequestRun, string) error
	SandboxPipelineProgress(context.Context, string, string) (agentstore.SandboxPipelineProgress, error)
}

// pipelineSourceStore finds the commit a pipeline was started for.
type pipelineSourceStore interface {
	SandboxPipelineSource(context.Context, string, string) (*agentstore.SandboxPipelineSource, error)
}

var (
	_ pullRequestPipelineStore = (*agentstore.Store)(nil)
	_ pipelineSourceStore      = (*agentstore.Store)(nil)
)

// checkTriggerWorkflow refuses a trigger whose pipeline could never start. The
// workflow itself may be published later, so its name is not looked up.
func (h *Handler) checkTriggerWorkflow(ctx context.Context, acct state.Account, def api.SandboxJobDefinition, trigger api.SandboxJobTrigger) *api.Problem {
	if h.JobWorkflows == nil || !h.JobPipelines || !h.JobSteps {
		return api.ErrSandboxUnsupported("workflow", "sandbox pipelines are unavailable on this control plane")
	}
	if !acct.Plan.WorkflowsAllowed() {
		return api.ErrPlanWorkflowsNotAllowed(acct.Plan)
	}
	if prob := def.Spec.ValidateTriggerWorkflow(trigger.Repository); prob != nil {
		return prob
	}
	_, prob := h.pipelineApp(ctx, acct, def)
	return prob
}

// pipelineApp returns the app of a definition's workflow binding.
func (h *Handler) pipelineApp(ctx context.Context, acct state.Account, def api.SandboxJobDefinition) (state.App, *api.Problem) {
	missing := api.ErrValidation("the definition's workflow binding names no app of this account that can run a pipeline")
	if def.Spec.Workflow == nil || h.JobApp == nil {
		return state.App{}, missing
	}
	app, err := h.JobApp(ctx, def.Spec.Workflow.AppID)
	switch {
	case errors.Is(err, state.ErrNotFound):
		return state.App{}, missing
	case err != nil:
		return state.App{}, api.ErrCapacity("could not read the pipeline's app")
	case app.AccountID != acct.ID || app.Status == state.AppDeleted || app.PlatformTenantRequired:
		return state.App{}, missing
	}
	return app, nil
}

func (h *Handler) processPullRequestPipeline(ctx context.Context, store pullRequestRunStore, run agentstore.SandboxJobPullRequestRun) error {
	pipelines, ok := h.Jobs.(pullRequestPipelineStore)
	if !ok || h.JobWorkflows == nil {
		return store.FinishSandboxJobPullRequestRun(ctx, run, agentstore.SandboxJobPullRequestCancelled, agentstore.SandboxJobPullRequestDisabled)
	}
	if run.State == agentstore.SandboxJobPullRequestWaiting {
		// Finds a workflow run that started before this record noted it.
		id, err := pipelines.FindSandboxJobPullRequestWorkflow(ctx, run)
		switch {
		case err == nil:
			return pipelines.StartSandboxJobPullRequestWorkflow(ctx, run, id)
		case !errors.Is(err, agentstore.ErrNotFound):
			return err
		case run.StopReason != "":
			return store.FinishSandboxJobPullRequestRun(ctx, run, agentstore.SandboxJobPullRequestCancelled, run.StopReason)
		}
		return h.admitPullRequestRun(ctx, store, run)
	}
	progress, err := pipelines.SandboxPipelineProgress(ctx, run.AccountID, run.WorkflowRunID)
	if errors.Is(err, agentstore.ErrNotFound) {
		return store.FinishSandboxJobPullRequestRun(ctx, run, agentstore.SandboxJobPullRequestFailure, "job_unavailable")
	}
	if err != nil {
		return err
	}
	if !progress.Done() {
		return h.watchPullRequestRun(ctx, store, run, func() error {
			_, err := h.JobWorkflows.CancelWorkflowRun(ctx, run.WorkflowRunID, run.StopReason)
			return err
		})
	}
	if progress.Open { // The next commit may need this sandbox's resources.
		run.Recheck = false
		return store.DelaySandboxJobPullRequestRun(ctx, run, pullRequestPollDelay, "")
	}
	if run.StopReason != "" {
		return store.FinishSandboxJobPullRequestRun(ctx, run, agentstore.SandboxJobPullRequestCancelled, run.StopReason)
	}
	result, reason := pullRequestPipelineVerdict(progress)
	return store.FinishSandboxJobPullRequestRun(ctx, run, result, reason)
}

func pullRequestPipelineVerdict(p agentstore.SandboxPipelineProgress) (string, string) {
	switch {
	case p.Status == state.WorkflowRunStatusSucceeded && p.Tested():
		return agentstore.SandboxJobPullRequestSuccess, ""
	case p.Status == state.WorkflowRunStatusSucceeded:
		return agentstore.SandboxJobPullRequestSuccess, agentstore.SandboxJobPullRequestStagesSkipped
	case p.Cancelled:
		return agentstore.SandboxJobPullRequestCancelled, "job_cancelled"
	}
	reason := "stage_failed"
	if stage := p.Failed(); stage != nil && stage.Result != nil {
		if code := stage.Result.ErrorCode; code != "" {
			reason = code
		} else if d := stage.Result.Diagnostic; d != nil && d.Category != "" {
			reason = d.Category
		}
	}
	if refused, ok := stageSecretsVerdict(reason); ok {
		if refused == agentstore.SandboxJobPullRequestDefinitionSecrets {
			return agentstore.SandboxJobPullRequestActionRequired, refused
		}
		return agentstore.SandboxJobPullRequestCancelled, refused
	}
	return pullRequestFailure(reason), reason
}

func (h *Handler) startPullRequestPipeline(ctx context.Context, store pullRequestRunStore, run agentstore.SandboxJobPullRequestRun) error {
	fail := func(reason string) error {
		return store.FinishSandboxJobPullRequestRun(ctx, run, agentstore.SandboxJobPullRequestFailure, reason)
	}
	acct, err := h.JobAccount(ctx, run.AccountID)
	if err != nil {
		return err
	}
	if !acct.MayDeploy() {
		return fail("account_inactive")
	}
	if !h.JobPipelines || !h.JobSteps {
		return fail("sandbox_unsupported")
	}
	def, err := store.SandboxJobDefinition(ctx, run.AccountID, run.Definition, 0)
	if err != nil {
		return err
	}
	app, prob := h.pipelineApp(ctx, acct, def)
	if prob == nil {
		var input []byte
		if input, err = json.Marshal(pullRequestPipelineInput(run)); err != nil {
			return err
		}
		var started workflowstart.Result
		started, err = workflowstart.Start(ctx, h.JobWorkflows, workflowstart.Request{
			Plan: acct.Plan, App: app, Workflow: run.Workflow, Input: input, IdempotencyKey: run.Key(),
			RuntimeDisabled: h.JobWorkflowsEnabled != nil && !h.JobWorkflowsEnabled(), Accept: acceptSandboxPipeline,
		})
		if err == nil && started.Problem == nil {
			return h.Jobs.(pullRequestPipelineStore).StartSandboxJobPullRequestWorkflow(ctx, run, started.Run.ID)
		}
		prob = started.Problem
	}
	if ctx.Err() != nil {
		return ctx.Err() // The next claim finds the workflow run if it was created.
	}
	if err == nil {
		err = prob
	}
	reason, retry := pullRequestAdmissionFailure(err)
	retry = retry || reason == api.CodePlanWorkflowsQuota // Another run ends.
	if !retry {
		return fail(reason)
	}
	if h.Log != nil {
		h.Log.InfoContext(ctx, "sandbox pipeline pull request run waits", "account_id", run.AccountID, "run_id", run.RunID, "reason", reason, "err", err)
	}
	return store.DelaySandboxJobPullRequestRun(ctx, run, pullRequestBackoff(run.Attempts), reason)
}

// acceptSandboxPipeline keeps GitHub events from starting a workflow that calls
// an app or runs its code.
func acceptSandboxPipeline(spec api.WorkflowSpec) *api.Problem {
	if len(spec.Steps) == 0 || spec.Steps[0].Sandbox == nil || api.ValidateSandboxPipeline(spec) != nil {
		return api.ErrValidation("the workflow is not a pipeline of sandbox stages")
	}
	return nil
}

// pullRequestPipelineInput describes the commit to readers of the workflow run.
// The planner reads the commit from the run's record, not from here.
func pullRequestPipelineInput(run agentstore.SandboxJobPullRequestRun) map[string]string {
	input := map[string]string{"event": run.Event, "repository": run.Repository, "commit_sha": run.HeadSHA}
	if run.Branch != "" {
		input["branch"] = run.Branch
	} else {
		input["pull_request"] = strconv.FormatInt(run.Number, 10)
	}
	return input
}

// pipelineSource returns the commit a stage's pipeline was started for, or nil
// for a run that GitHub did not start.
func (h *Handler) pipelineSource(ctx context.Context, store sandboxWorkflowStore, stage agentstore.SandboxWorkflowStage) (*agentstore.SandboxPipelineSource, error) {
	sources, ok := store.(pipelineSourceStore)
	if !ok {
		return nil, nil
	}
	source, err := sources.SandboxPipelineSource(ctx, stage.AccountID, stage.RunID)
	if err != nil || source == nil || source.Number == 0 {
		return source, err
	}
	if h.JobPullRequest == nil {
		return nil, errors.New("pull requests cannot be read on this control plane")
	}
	pr, err := h.JobPullRequest(ctx, stage.AccountID, source.InstallationID, source.Repository, source.Number)
	if err != nil {
		return nil, err
	}
	source.BaseBranch = pr.BaseBranch
	return source, nil
}

// pinSource points a stage of the source's repository at the source's commit. A
// definition that names a commit keeps it.
func (p *pipelinePlanner) pinSource(checkout api.SandboxCheckoutRequest) (api.SandboxCheckoutRequest, bool) {
	if p.source == nil || canonicalSandboxSHA(checkout.Ref) || !p.fromSource(checkout.Repository, checkout.InstallationID) {
		return checkout, false
	}
	checkout.Ref = p.source.Branch
	if p.source.Number > 0 {
		checkout.Ref = "refs/pull/" + strconv.FormatInt(p.source.Number, 10) + "/head"
	}
	p.sourceUsed = true
	return checkout, true
}

func (p *pipelinePlanner) fromSource(repository string, installation int64) bool {
	return strings.EqualFold(repository, p.source.Repository) && installation == p.source.InstallationID
}

// pullRequestBase returns the commit a pull request left its base branch at, or
// an empty string. Changes since then are the pull request's own.
func (p *pipelinePlanner) pullRequestBase(ctx context.Context, stage api.SandboxPipelineStage, installation int64) string {
	if stage.CommitSHA != p.source.HeadSHA || !p.fromSource(stage.Repository, installation) || p.h.PipelineHead == nil || p.h.PipelineChanges == nil {
		return ""
	}
	if p.base != nil {
		return *p.base
	}
	p.base = new(string)
	repo := pipelineRepo(p.acct.ID, api.SandboxCheckoutRequest{Repository: stage.Repository, InstallationID: installation})
	head, found, err := p.h.PipelineHead(ctx, repo, p.source.BaseBranch)
	if err != nil || !found {
		return ""
	}
	changes, err := p.h.PipelineChanges(ctx, repo, head, p.source.HeadSHA)
	if err == nil && canonicalSandboxSHA(changes.MergeBaseSHA) {
		*p.base = changes.MergeBaseSHA
	}
	return *p.base
}

// decidePullRequestChanges filters stages by the pull request's own changes and
// not by those since the last run, which tested something else.
func (p *pipelinePlanner) decidePullRequestChanges(ctx context.Context, spec api.WorkflowSpec, plan *agentstore.SandboxPipelinePlan) {
	skip := false
	for i, step := range spec.Steps {
		stage := &plan.Check.Stages[i]
		switch {
		case skip:
			stage.Decision = api.SandboxPipelineDecision{Skip: true, Reason: "dependency_skipped"}
		case step.Changes != nil:
			installation := plan.Pins[stage.Name].InstallationID
			stage.Decision = api.SandboxPipelineDecision{Reason: "no_matching_baseline", HeadSHA: stage.CommitSHA}
			if base := p.pullRequestBase(ctx, *stage, installation); base != "" {
				stage.Decision = p.compare(ctx, *stage, installation, base, *step.Changes)
			}
			skip = stage.Decision.Skip
		}
	}
}
