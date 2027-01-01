package api

import "slices"

// What a run's result.json holds for its GitHub deliveries
// (ADR-20261224190100). Each type is the object in the delivery's field.
const (
	// AgentDeliveryGitHubReview posts a pull request review with inline
	// comments. It never approves or requests changes.
	AgentDeliveryGitHubReview = "github_review"
	// AgentDeliveryGitHubCheck reports a check on the run's commit.
	AgentDeliveryGitHubCheck = "github_check"
	// AgentDeliveryGitHubPullRequest opens a pull request with what the run
	// changed in its checkout.
	AgentDeliveryGitHubPullRequest = "github_pull_request"
)

// AgentDeliveryTypes are the destinations a version may declare.
var AgentDeliveryTypes = []string{AgentDeliveryGitHubComment, AgentDeliveryGitHubReview, AgentDeliveryGitHubCheck,
	AgentDeliveryGitHubPullRequest, AgentDeliveryBucket, AgentDeliveryEmail}

// ValidAgentDeliveryType reports whether t is one of AgentDeliveryTypes.
func ValidAgentDeliveryType(t string) bool { return slices.Contains(AgentDeliveryTypes, t) }

// AgentDeliveryNeedsGitHubTarget reports whether a delivery of type t writes
// to the run's issue or pull request.
func AgentDeliveryNeedsGitHubTarget(t string) bool {
	return t == AgentDeliveryGitHubComment || t == AgentDeliveryGitHubReview || t == AgentDeliveryGitHubCheck
}

// AgentDeliveryNeedsPullRequest reports whether a team can make a delivery of
// type t only for the pull request that started it. That pull request is also
// what gives its runs a checkout to change.
func AgentDeliveryNeedsPullRequest(t string) bool {
	return AgentDeliveryNeedsGitHubTarget(t) || t == AgentDeliveryGitHubPullRequest
}

// AgentDeliveryFieldFor is the result.json field a delivery carries when its
// version names none; "" for a bucket, which has no field.
func AgentDeliveryFieldFor(t string) string {
	switch t {
	case AgentDeliveryGitHubComment:
		return AgentDeliveryDefaultField
	case AgentDeliveryEmail:
		return AgentDeliveryDefaultEmailField
	case AgentDeliveryGitHubReview:
		return "review"
	case AgentDeliveryGitHubCheck:
		return "check"
	case AgentDeliveryGitHubPullRequest:
		return "pull_request"
	}
	return ""
}

// AgentReview is a github_review delivery's content.
type AgentReview struct {
	Body     string               `json:"body,omitempty"`
	Comments []AgentReviewComment `json:"comments,omitempty"`
}

// AgentReviewComment is one inline comment. Line is a line of the file after
// the change, or before it when Side is LEFT; StartLine, when set, begins a
// comment on several lines.
type AgentReviewComment struct {
	Path      string `json:"path"`
	Line      int    `json:"line"`
	StartLine int    `json:"start_line,omitempty"`
	Side      string `json:"side,omitempty"`
	Body      string `json:"body"`
}

// Sides of an inline comment: the file after the change, and before it.
const (
	AgentReviewSideRight = "RIGHT"
	AgentReviewSideLeft  = "LEFT"
)

// AgentCheck is a github_check delivery's content.
type AgentCheck struct {
	Conclusion string `json:"conclusion"`
	Title      string `json:"title"`
	Summary    string `json:"summary,omitempty"`
}

// AgentCheckConclusions are the conclusions a check may report.
var AgentCheckConclusions = []string{"success", "failure", "neutral"}

// AgentPullRequest is a github_pull_request delivery's content.
type AgentPullRequest struct {
	Title string `json:"title"`
	Body  string `json:"body,omitempty"`
}

// AgentRepositoryChangesFile is the output file that holds what a run changed
// in its checkout, when its version opens pull requests.
const AgentRepositoryChangesFile = "repository_changes.json"

// AgentResultSchemaFile is the input file, under /input, with the version's
// result_schema.
const AgentResultSchemaFile = "result_schema.json"

// Outcome codes of ADR-20261224190100.
const (
	// AgentOutcomeBudgetExhausted: the run did not succeed, and its latest
	// model call was refused by its spend cap or its mission's budget.
	AgentOutcomeBudgetExhausted = "budget_exhausted"
	// AgentOutcomeLoopStopped: the run did not succeed, and its version's
	// loop_limit had stopped its model calls (ADR-20261222121500 amendment 5).
	AgentOutcomeLoopStopped = "loop_stopped"
	// AgentOutcomeMissionClosed: the same, refused because its mission had
	// ended (ADR-20261225073835 amendment 4).
	AgentOutcomeMissionClosed = "mission_closed"
	// AgentOutcomeModelRefused: the run did not succeed, and its latest model
	// call was refused for a reason that another run now would meet too, such
	// as a daily limit, a wrong key or an unknown model. The message names it
	// (amendment 1).
	AgentOutcomeModelRefused = "model_refused"
	// AgentOutcomeModelCallFailed: the same, for a reason that may have passed
	// or that depends on what the agent sent, such as a rate limit, an outage
	// or too long a prompt.
	AgentOutcomeModelCallFailed = "model_call_failed"
	// AgentOutcomeResultSchema: result.json is missing or does not match the
	// version's result_schema.
	AgentOutcomeResultSchema = "result_schema_mismatch"
)

// AgentRunTaggedRefusalPrefix starts a recorded mission refusal when only the
// call's tag named the mission; the run doesn't work for it.
const AgentRunTaggedRefusalPrefix = "tagged_"
