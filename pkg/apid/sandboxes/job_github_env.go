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
	checkout := job.Progress.Checkout
	if checkout == nil || checkout.CommitSHA == "" {
		return nil
	}
	owner, _, _ := strings.Cut(checkout.Repository, "/")
	env := map[string]string{
		"GITHUB_SERVER_URL":       "https://github.com",
		"GITHUB_REPOSITORY":       checkout.Repository,
		"GITHUB_REPOSITORY_OWNER": owner,
		"GITHUB_SHA":              checkout.CommitSHA,
		"GITHUB_WORKSPACE":        checkout.Workdir,
	}
	if ref := jobGitHubRef(job, env); ref != "" {
		env["GITHUB_REF"] = ref
		for _, prefix := range []string{"refs/heads/", "refs/tags/", "refs/pull/"} {
			if name, ok := strings.CutPrefix(ref, prefix); ok {
				env["GITHUB_REF_NAME"] = name
			}
		}
	}
	return env
}

// jobGitHubRef sets the event in env and returns the full ref, or nothing when
// the request does not tell a branch from a tag or a commit.
func jobGitHubRef(job *agentstore.SandboxJob, env map[string]string) string {
	link, event := job.Request.PullRequest, job.Request.GitHubEvent
	switch {
	case link == nil:
		// A pipeline does not pass its event on to its stages.
		if job.Request.WorkflowStage == nil {
			env["GITHUB_EVENT_NAME"] = "workflow_dispatch"
		}
		if strings.HasPrefix(job.Request.Ref, "refs/") {
			return job.Request.Ref
		}
		return ""
	case link.Number > 0:
		env["GITHUB_EVENT_NAME"] = "pull_request"
		if link.BaseBranch != "" {
			env["GITHUB_BASE_REF"] = link.BaseBranch
		}
		kind := "head"
		if event != nil && event.MergeResult {
			kind = "merge"
		}
		return "refs/pull/" + strconv.FormatInt(link.Number, 10) + "/" + kind
	case link.Branch != "":
		if event != nil {
			env["GITHUB_EVENT_NAME"] = event.Name
		}
		return "refs/heads/" + link.Branch
	}
	return ""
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
