package sandboxes

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type jobTriggerSourceStore interface {
	SandboxJobTriggerSource(context.Context, string, string) (api.SandboxJobTrigger, int64, error)
}

// stageSecretCodes are the error codes of a stage that did not get its secrets,
// by the reason its GitHub run ends with (ADR-20261223224611 amendment 12).
var stageSecretCodes = map[string]string{
	agentstore.SandboxJobPullRequestDefinitionSecrets: "sandbox_secrets_not_allowed",
	agentstore.SandboxJobPullRequestTriggerRemoved:    "sandbox_trigger_removed",
	agentstore.SandboxJobPullRequestSuperseded:        "sandbox_commit_superseded",
	agentstore.SandboxJobPullRequestBranchDeleted:     "sandbox_branch_deleted",
}

// stageSecretsVerdict returns the reason behind a stage's error code.
func stageSecretsVerdict(code string) (string, bool) {
	for reason, known := range stageSecretCodes {
		if known == code {
			return reason, true
		}
	}
	return "", false
}

// stageProblemCode names a problem with a stage's secrets, which the owner can
// mend, and gives every other problem the fallback.
func stageProblemCode(prob *api.Problem, fallback string) string {
	if prob == nil {
		return fallback
	}
	if _, ok := stageSecretsVerdict(prob.Code); ok || prob.Code == api.CodeSandboxJobSecretUnavailable {
		return prob.Code
	}
	return fallback
}

// stageSecrets checks a stage's own secrets and those of the stage before it,
// whose files could hold them.
func (p *pipelinePlanner) stageSecrets(spec api.CreateSandboxJobRequest, prior *api.CreateSandboxJobRequest) *api.Problem {
	if spec.Workflow.Artifact != "" && prior != nil && len(prior.Secrets) > 0 {
		return api.ErrValidation("a stage cannot use the files of a stage with secrets")
	}
	if len(spec.Secrets) == 0 || p.refuseSecrets == "" {
		return nil
	}
	return api.NewProblem(http.StatusForbidden, stageSecretCodes[p.refuseSecrets], "Stage secrets refused",
		"A stage with secrets runs only when a trigger with allow_secrets starts the pipeline.")
}

// pipelineTrigger returns the GitHub run a pipeline stands for and its trigger
// as it is now, or the reason the pipeline may not use secrets.
func (h *Handler) pipelineTrigger(ctx context.Context, account, workflow string, source *agentstore.SandboxPipelineSource) (run agentstore.SandboxJobPullRequestRun, trigger api.SandboxJobTrigger, refused string, err error) {
	triggers, ok := h.Jobs.(jobTriggerSourceStore)
	if source == nil || !ok {
		return run, trigger, agentstore.SandboxJobPullRequestDefinitionSecrets, nil
	}
	run = source.PullRequestRun()
	run.AccountID, run.Repository, run.InstallationID, run.HeadSHA = account, source.Repository, source.InstallationID, source.HeadSHA
	trigger, repositoryID, err := triggers.SandboxJobTriggerSource(ctx, account, source.Definition)
	switch {
	case errors.Is(err, agentstore.ErrNotFound) || errors.Is(err, agentstore.ErrSandboxJobTriggerNotFound):
		return run, trigger, agentstore.SandboxJobPullRequestTriggerRemoved, nil
	case err != nil:
		return run, trigger, "", err
	case repositoryID != source.RepositoryID || trigger.Workflow != workflow:
		return run, trigger, agentstore.SandboxJobPullRequestTriggerRemoved, nil
	case !h.runMayUseSecrets(run, trigger):
		return run, trigger, agentstore.SandboxJobPullRequestDefinitionSecrets, nil
	}
	return run, trigger, "", nil
}

// pipelineSecretsRefused says why no stage of the pipeline may have secrets, or
// returns an empty string. It is asked before the first stage starts, so a
// pipeline that cannot finish does not begin.
func (h *Handler) pipelineSecretsRefused(ctx context.Context, account, workflow string, source *agentstore.SandboxPipelineSource) (string, error) {
	_, _, refused, err := h.pipelineTrigger(ctx, account, workflow, source)
	return refused, err
}

// checkStageSecrets decides again when a stage with secrets starts: earlier
// stages take time, in which the trigger or the branch may have changed. It
// returns the error code of a refusal. An unreadable GitHub is an error, so the
// stage waits and is tried again.
func (h *Handler) checkStageSecrets(ctx context.Context, store sandboxWorkflowStore, stage agentstore.SandboxWorkflowStage, workflow string, locked api.SandboxPipelineStage) (string, error) {
	source, err := h.pipelineSource(ctx, store, stage)
	if errors.Is(err, agentstore.ErrSandboxPipelineSourceGone) {
		return stageSecretCodes[agentstore.SandboxJobPullRequestTriggerRemoved], nil
	}
	if err != nil {
		return "", err
	}
	run, trigger, refused, err := h.pipelineTrigger(ctx, stage.AccountID, workflow, source)
	if err != nil || refused != "" {
		return stageSecretCodes[refused], err
	}
	if locked.CommitSHA != source.HeadSHA { // The planner made sure of it.
		return stageSecretCodes[agentstore.SandboxJobPullRequestDefinitionSecrets], nil
	}
	_, reason, err := h.checkRunSource(ctx, &run, trigger)
	return stageSecretCodes[reason], err
}
