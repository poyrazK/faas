package sandboxes

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// pathsUnchanged reports whether the run's commit changes none of the trigger's
// paths (ADR-20261223224611 amendment 6). Every doubt runs the job: a missing
// base, a rewritten branch, or a comparison GitHub cannot give in full.
func (h *Handler) pathsUnchanged(ctx context.Context, store pullRequestRunStore, run agentstore.SandboxJobPullRequestRun, filter *api.SandboxChanges) (bool, error) {
	if filter == nil || run.Forced || run.Event == agentstore.SandboxJobEventSchedule || h.PipelineHead == nil || h.PipelineChanges == nil {
		return false, nil
	}
	base := ""
	if run.Branch != "" {
		def, err := store.SandboxJobDefinition(ctx, run.AccountID, run.Definition, 0)
		if err != nil {
			return false, err
		}
		if base, err = store.SandboxJobPushBaseline(ctx, run, def.Revision); err != nil {
			return false, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, api.CIGitHubRPCSeconds*time.Second)
	defer cancel()
	repo := pipelineRepo(run.AccountID, api.SandboxCheckoutRequest{Repository: run.Repository, InstallationID: run.InstallationID})
	if run.Branch == "" {
		head, found, err := h.PipelineHead(ctx, repo, run.BaseBranch)
		if err != nil || !found {
			return false, nil
		}
		fork, err := h.PipelineChanges(ctx, repo, head, run.HeadSHA)
		if err != nil {
			return false, nil
		}
		base = fork.MergeBaseSHA // What the base branch gained since is not the pull request's.
	}
	if !canonicalSandboxSHA(base) {
		return false, nil
	}
	if base == run.HeadSHA {
		return true, nil
	}
	changes, err := h.PipelineChanges(ctx, repo, base, run.HeadSHA)
	if err != nil || changes.MergeBaseSHA != base {
		return false, nil
	}
	return changes.PathDecision(ctx, base, run.HeadSHA, filter.Include, filter.Exclude).Outcome == "skip", nil
}
