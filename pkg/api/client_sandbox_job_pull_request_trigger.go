package api

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode"
)

const CodeSandboxJobTriggerNotFound = "sandbox_job_trigger_not_found"

// SandboxJobPullRequestTrigger runs a saved definition's active revision on
// the head commit of a repository's pull requests (ADR-20261223224611).
type SandboxJobPullRequestTrigger struct {
	Repository     string   `json:"repository" jsonschema:"Connected GitHub repository as owner/name"`
	InstallationID int64    `json:"installation_id,omitempty" jsonschema:"GitHub App installation ID when more than one installation can read the repository"`
	BaseBranches   []string `json:"base_branches,omitempty" jsonschema:"Exact names of the branches a pull request may target, at most 16. Omit to match every base branch."`
}

func (t SandboxJobPullRequestTrigger) Validate() *Problem {
	if prob := (SandboxCheckoutRequest{Repository: t.Repository, InstallationID: t.InstallationID}).Validate(); prob != nil {
		return prob
	}
	if len(t.BaseBranches) > SandboxJobTriggerBaseBranchesMax {
		return ErrValidation(fmt.Sprintf("base_branches accepts at most %d branches", SandboxJobTriggerBaseBranchesMax))
	}
	for i, branch := range t.BaseBranches {
		if !validTriggerBranch(branch) {
			return ErrValidation("base_branches must hold exact branch names such as main, without refs/ or wildcards")
		}
		if slices.Contains(t.BaseBranches[:i], branch) {
			return ErrValidation("base_branches must not repeat a branch")
		}
	}
	return nil
}

// MatchesBase reports whether pull requests into branch run the definition.
func (t SandboxJobPullRequestTrigger) MatchesBase(branch string) bool {
	return len(t.BaseBranches) == 0 || slices.Contains(t.BaseBranches, branch)
}

// validTriggerBranch refuses names git cannot hold, so a wildcard is an
// error and not a trigger that never matches.
func validTriggerBranch(name string) bool {
	return name != "" && len(name) <= SandboxJobTriggerBranchMaxBytes && !strings.HasPrefix(name, "refs/") &&
		!strings.ContainsAny(name, `~^:?*[\`) &&
		!strings.ContainsFunc(name, func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) })
}

// ValidatePullRequestTrigger checks a definition may run on pull requests.
// Whoever can push a branch can change the scripts a job runs, so nothing
// secret may reach one.
func (r CreateSandboxJobRequest) ValidatePullRequestTrigger() *Problem {
	if len(r.Secrets) > 0 || r.RegistryCredentials != nil {
		return ErrValidation("a definition with secrets or registry_credentials cannot run on pull requests")
	}
	return nil
}

func (c *Client) GetSandboxJobPullRequestTrigger(ctx context.Context, name string) (SandboxJobPullRequestTrigger, error) {
	var out SandboxJobPullRequestTrigger
	if prob := ValidateSandboxJobDefinitionRef(name, 0); prob != nil {
		return out, prob
	}
	return out, c.do(ctx, http.MethodGet, jobDefinitionPath(name)+"/pull-request-trigger", nil, &out)
}

func (c *Client) PutSandboxJobPullRequestTrigger(ctx context.Context, name string, trigger SandboxJobPullRequestTrigger) (SandboxJobPullRequestTrigger, error) {
	var out SandboxJobPullRequestTrigger
	if prob := ValidateSandboxJobDefinitionRef(name, 0); prob != nil {
		return out, prob
	}
	if prob := trigger.Validate(); prob != nil {
		return out, prob
	}
	return out, c.do(ctx, http.MethodPut, jobDefinitionPath(name)+"/pull-request-trigger", trigger, &out)
}

func (c *Client) DeleteSandboxJobPullRequestTrigger(ctx context.Context, name string) error {
	if prob := ValidateSandboxJobDefinitionRef(name, 0); prob != nil {
		return prob
	}
	return c.do(ctx, http.MethodDelete, jobDefinitionPath(name)+"/pull-request-trigger", nil, nil)
}
