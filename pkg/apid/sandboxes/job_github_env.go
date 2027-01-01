package sandboxes

import (
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// jobGitHubEnv returns GitHub Actions' variables that describe the checked out
// commit and the event that started the job (ADR-20261223224611, amendment 10).
// GITHUB_ACTIONS is not among them: tools take it as a promise of the rest of
// GitHub's runner. A value that is not known is left out, never guessed.
func jobGitHubEnv(job *agentstore.SandboxJob) map[string]string {
	event := jobGitHubEvent(job)
	repository, sha := event.Repository, event.SHA
	for _, checkout := range []*api.SandboxCheckout{job.Request.WorkspaceCheckout, job.Progress.Checkout} {
		if checkout != nil {
			repository, sha = checkout.Repository, checkout.CommitSHA
		}
	}
	if sha == "" {
		return nil
	}
	owner, _, _ := strings.Cut(repository, "/")
	env := map[string]string{
		"GITHUB_SERVER_URL":       "https://github.com",
		"GITHUB_REPOSITORY":       repository,
		"GITHUB_REPOSITORY_OWNER": owner,
		"GITHUB_SHA":              sha,
		"GITHUB_WORKSPACE":        sandboxJobWorkdir(job),
	}
	for name, value := range map[string]string{"GITHUB_EVENT_NAME": event.Name, "GITHUB_REF": event.Ref, "GITHUB_BASE_REF": event.BaseRef} {
		if value != "" {
			env[name] = value
		}
	}
	for _, prefix := range []string{"refs/heads/", "refs/tags/", "refs/pull/"} {
		if name, ok := strings.CutPrefix(event.Ref, prefix); ok {
			env["GITHUB_REF_NAME"] = name
		}
	}
	return env
}

// runGitHubEvent describes the event that a trigger's run stands for.
func runGitHubEvent(run agentstore.SandboxJobPullRequestRun) *agentstore.SandboxJobGitHubEvent {
	return linkGitHubEvent(run.SandboxJobPullRequestLink, run.Event, run.MergeSHA != "")
}

func linkGitHubEvent(link agentstore.SandboxJobPullRequestLink, name string, merged bool) *agentstore.SandboxJobGitHubEvent {
	if link.Number == 0 {
		return &agentstore.SandboxJobGitHubEvent{Name: name, Ref: "refs/heads/" + link.Branch}
	}
	kind := "head"
	if merged {
		kind = "merge"
	}
	return &agentstore.SandboxJobGitHubEvent{Name: agentstore.SandboxJobEventPullRequest, BaseRef: link.BaseBranch,
		Ref: "refs/pull/" + strconv.FormatInt(link.Number, 10) + "/" + kind}
}

// stageGitHubEvent describes the event that started a pipeline to the last of
// stages, or returns nil if that stage must not depend on it (amendment 11):
// its files come from other code than the event's commit, or other runs may
// reuse its result, and they can stand for another event.
func stageGitHubEvent(source *agentstore.SandboxPipelineSource, stages []api.SandboxPipelineStage) *agentstore.SandboxJobGitHubEvent {
	files := len(stages) - 1
	if files < 0 || stages[files].ReuseTTLSeconds > 0 {
		return nil
	}
	for files > 0 && stages[files].Artifact != "" {
		files-- // An artifact comes from the stage before.
	}
	if from := stages[files]; from.CommitSHA != source.HeadSHA || !strings.EqualFold(from.Repository, source.Repository) {
		return nil
	}
	event := linkGitHubEvent(source.SandboxJobPullRequestLink, source.Event, false)
	event.Repository, event.SHA = source.Repository, source.HeadSHA // A later stage has no checkout.
	return event
}

// jobGitHubEvent returns the job's event as far as it is known. A short ref
// does not tell a branch from a tag or a commit.
func jobGitHubEvent(job *agentstore.SandboxJob) agentstore.SandboxJobGitHubEvent {
	switch {
	case job.Request.GitHubEvent != nil:
		return *job.Request.GitHubEvent
	case job.Request.WorkflowStage != nil: // See stageGitHubEvent. The link of a stage only names its cache.
		return agentstore.SandboxJobGitHubEvent{}
	case job.Request.PullRequest != nil: // Started before the event was kept.
		return *linkGitHubEvent(*job.Request.PullRequest, "", false)
	}
	event := agentstore.SandboxJobGitHubEvent{Name: "workflow_dispatch"}
	if strings.HasPrefix(job.Request.Ref, "refs/") {
		event.Ref = job.Request.Ref
	}
	return event
}

// rerunGitHubEvent keeps the original's event and commit for a rerun, whose
// own request names only the commit or a saved workspace.
func rerunGitHubEvent(original *agentstore.SandboxJob) *agentstore.SandboxJobGitHubEvent {
	event := jobGitHubEvent(original)
	if checkout := original.Progress.Checkout; checkout != nil {
		event.Repository, event.SHA = checkout.Repository, checkout.CommitSHA
	}
	if event.SHA == "" {
		return original.Request.GitHubEvent
	}
	return &event
}

// jobCommandEnv adds the matrix values and then the job's own secrets, which
// win over a variable of the same name.
func jobCommandEnv(job *agentstore.SandboxJob, secrets map[string]string) map[string]string {
	env := jobGitHubEnv(job)
	for _, values := range []map[string]string{api.SandboxJobMatrixValues(job.Request.Matrix), secrets} {
		if env == nil {
			env = values
			continue
		}
		for name, value := range values {
			env[name] = value
		}
	}
	return env
}
