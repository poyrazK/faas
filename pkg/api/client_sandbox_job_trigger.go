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

// SandboxJobTrigger runs a saved definition's active revision on the head
// commit of a repository's pull requests, of the branches it names on each push,
// and of one branch on a schedule
// (ADR-20261223224611).
type SandboxJobTrigger struct {
	Repository     string   `json:"repository" jsonschema:"Connected GitHub repository as owner/name"`
	InstallationID int64    `json:"installation_id,omitempty" jsonschema:"GitHub App installation ID when more than one installation can read the repository"`
	BaseBranches   []string `json:"base_branches,omitempty" jsonschema:"Exact names of the branches a pull request may target, at most 16. Omit to match every base branch."`
	PushBranches   []string `json:"push_branches,omitempty" jsonschema:"Exact names of the branches whose pushes run the definition, at most 16. Omit to run on no pushes."`
	// Schedule also runs the definition at set times.
	Schedule *SandboxJobSchedule `json:"schedule,omitempty" jsonschema:"Also run the definition on a branch at set times"`
	// Matrix starts one job per combination of its values for every run above.
	Matrix SandboxJobMatrix `json:"matrix,omitempty" jsonschema:"Environment variables with the values each one takes, such as {\"NODE\": [\"20\", \"22\"]}. Runs one job per combination, at most 16, each with its own GitHub Check. Values are public in the Check names."`
	// Workflow runs a pipeline of saved definitions instead of this one alone.
	Workflow string `json:"workflow,omitempty" jsonschema:"Run this stored workflow of sandbox stages instead of the definition alone. It belongs to the app in the definition's workflow binding. Stages of the trigger's repository test the commit. Not with matrix."`
	// Changes skips a commit that touches none of the job's files. Its Check
	// passes, so a required one does not block the pull request.
	Changes *SandboxChanges `json:"changes,omitempty" jsonschema:"Run on a pull request or a push only when it changes a file that matches include, or any file when include is empty, and no exclude pattern. Patterns match whole paths, such as web/** or **/*.md. A skipped commit gets a passing Check. Does not apply to the schedule. Not with workflow, whose stages have their own changes."`
	// MergeResult tests what the pull request's base branch would be after the
	// merge, not the head commit alone.
	MergeResult bool `json:"merge_result,omitempty" jsonschema:"Test each pull request as merged into its base branch instead of its head commit alone. A pull request with merge conflicts fails its Check. A later change of the base branch does not run the job again. Not with skip_pull_requests or workflow."`
	// SkipFailureEmail turns off the email about a push branch or a schedule that
	// starts to fail, and the one when it passes again.
	SkipFailureEmail bool `json:"skip_failure_email,omitempty" jsonschema:"Do not email the account when the job starts to fail on a push branch or on its schedule, or when it passes again. Pull requests never send an email."`
	// AllowSecrets gives the definition's secrets to its runs. Whoever can change
	// a named branch can read them, so pull requests must be off.
	AllowSecrets bool `json:"allow_secrets,omitempty" jsonschema:"Give the definition's secrets to its runs on push_branches and the schedule. Whoever can push to those branches can read them, so protect the branches in GitHub. Needs skip_pull_requests and a credential with secrets:read. Not with workflow."`
	// SkipPullRequests leaves only the push branches and the schedule.
	SkipPullRequests bool `json:"skip_pull_requests,omitempty" jsonschema:"Do not run on pull requests. Needs push_branches or a schedule."`
}

// SandboxJobTriggerResult is a trigger as it was set. Its lists are filled only
// for allow_secrets, whose secrets are as safe as the branches it names.
type SandboxJobTriggerResult struct {
	SandboxJobTrigger
	// UnprotectedBranches have no protection rule or ruleset in GitHub.
	UnprotectedBranches []string `json:"unprotected_branches,omitempty"`
	// UncheckedBranches do not exist yet, or GitHub could not be read.
	UncheckedBranches []string `json:"unchecked_branches,omitempty"`
}

// Branches are the branches whose pushes or schedule run the definition.
func (t SandboxJobTrigger) Branches() []string {
	out := slices.Clone(t.PushBranches)
	if t.Schedule != nil && !slices.Contains(out, t.Schedule.Branch) {
		out = append(out, t.Schedule.Branch)
	}
	return out
}

func (t SandboxJobTrigger) Validate() *Problem {
	if prob := (SandboxCheckoutRequest{Repository: t.Repository, InstallationID: t.InstallationID}).Validate(); prob != nil {
		return prob
	}
	if t.SkipPullRequests && (len(t.PushBranches) == 0 && t.Schedule == nil || len(t.BaseBranches) > 0) {
		return ErrValidation("skip_pull_requests needs push_branches or a schedule, and no base_branches")
	}
	if prob := t.Matrix.Validate(); prob != nil {
		return prob
	}
	if t.MergeResult && (t.SkipPullRequests || t.Workflow != "") {
		return ErrValidation("merge_result needs pull requests and does not go with a workflow")
	}
	if t.SkipFailureEmail && len(t.PushBranches) == 0 && t.Schedule == nil {
		return ErrValidation("skip_failure_email needs push_branches or a schedule: pull requests send no email")
	}
	if t.AllowSecrets && (!t.SkipPullRequests || t.Workflow != "") {
		return ErrValidation("allow_secrets needs skip_pull_requests and does not go with a workflow: save the job for pull requests as a second definition without secrets")
	}
	if t.Changes != nil {
		if t.Workflow != "" {
			return ErrValidation("a trigger with a workflow takes no changes: set them on the workflow's stages")
		}
		if t.SkipPullRequests && len(t.PushBranches) == 0 {
			return ErrValidation("changes do not apply to a schedule and need pull requests or push_branches")
		}
		if err := t.Changes.validate(); err != nil {
			return ErrValidation(err.Error())
		}
	}
	if t.Workflow != "" {
		if len(t.Matrix) > 0 {
			return ErrValidation("a trigger takes a workflow or a matrix, not both")
		}
		if len(t.Workflow) > StoredWorkflowNameMaxBytes || strings.TrimSpace(t.Workflow) != t.Workflow || strings.ContainsFunc(t.Workflow, unicode.IsControl) {
			return ErrValidation("workflow must be the name of a stored workflow")
		}
	}
	if prob := validateTriggerBranches("base_branches", t.BaseBranches); prob != nil {
		return prob
	}
	if prob := validateTriggerBranches("push_branches", t.PushBranches); prob != nil || t.Schedule == nil {
		return prob
	}
	return t.Schedule.Validate()
}

func validateTriggerBranches(field string, branches []string) *Problem {
	if len(branches) > SandboxJobTriggerBranchesMax {
		return ErrValidation(fmt.Sprintf("%s accepts at most %d branches", field, SandboxJobTriggerBranchesMax))
	}
	for i, branch := range branches {
		if !validTriggerBranch(branch) {
			return ErrValidation(field + " must hold exact branch names such as main, without refs/ or wildcards")
		}
		if slices.Contains(branches[:i], branch) {
			return ErrValidation(field + " must not repeat a branch")
		}
	}
	return nil
}

// MatchesBase reports whether pull requests into branch run the definition.
func (t SandboxJobTrigger) MatchesBase(branch string) bool {
	return !t.SkipPullRequests && (len(t.BaseBranches) == 0 || slices.Contains(t.BaseBranches, branch))
}

// validTriggerBranch refuses names git cannot hold, so a wildcard is an
// error and not a trigger that never matches.
func validTriggerBranch(name string) bool {
	return name != "" && len(name) <= SandboxJobTriggerBranchMaxBytes && !strings.HasPrefix(name, "refs/") &&
		!strings.ContainsAny(name, `~^:?*[\`) &&
		!strings.ContainsFunc(name, func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) })
}

// ValidateTrigger checks a definition may run on GitHub events and
// schedules.
// Whoever can push a branch can change the scripts a job runs, so nothing
// secret may reach one, unless the owner allowed secrets on named branches.
func (r CreateSandboxJobRequest) ValidateTrigger(allowSecrets bool) *Problem {
	if r.RegistryCredentials != nil {
		return ErrValidation("a definition with registry_credentials cannot have a trigger")
	}
	if len(r.Secrets) > 0 && !allowSecrets {
		return ErrValidation("a definition with secrets needs a trigger with allow_secrets, which runs only on pushes and a schedule")
	}
	return nil
}

// ValidateTriggerWorkflow checks a definition may stand for a pipeline on
// events of repository. Its binding is the owner's consent to use the app.
func (r CreateSandboxJobRequest) ValidateTriggerWorkflow(repository string) *Problem {
	if r.Workflow == nil || !strings.EqualFold(r.Workflow.Repository, repository) {
		return ErrValidation("a trigger with a workflow needs a definition whose workflow binding names an app and the trigger's repository")
	}
	return nil
}

func (c *Client) GetSandboxJobTrigger(ctx context.Context, name string) (SandboxJobTrigger, error) {
	var out SandboxJobTrigger
	if prob := ValidateSandboxJobDefinitionRef(name, 0); prob != nil {
		return out, prob
	}
	return out, c.do(ctx, http.MethodGet, jobDefinitionPath(name)+"/trigger", nil, &out)
}

func (c *Client) PutSandboxJobTrigger(ctx context.Context, name string, trigger SandboxJobTrigger) (SandboxJobTriggerResult, error) {
	var out SandboxJobTriggerResult
	if prob := ValidateSandboxJobDefinitionRef(name, 0); prob != nil {
		return out, prob
	}
	if prob := trigger.Validate(); prob != nil {
		return out, prob
	}
	return out, c.do(ctx, http.MethodPut, jobDefinitionPath(name)+"/trigger", trigger, &out)
}

func (c *Client) DeleteSandboxJobTrigger(ctx context.Context, name string) error {
	if prob := ValidateSandboxJobDefinitionRef(name, 0); prob != nil {
		return prob
	}
	return c.do(ctx, http.MethodDelete, jobDefinitionPath(name)+"/trigger", nil, nil)
}
