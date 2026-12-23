// adr: 20261223090000
package api

import "time"

// Explanation states. The agent run behind one has more; these are the ones
// a reader of the issue needs.
const (
	IssueExplanationQueued    = "queued"
	IssueExplanationRunning   = "running"
	IssueExplanationSucceeded = "succeeded"
	IssueExplanationFailed    = "failed"
	IssueExplanationCancelled = "cancelled"
)

// CreateIssueExplanationRequest starts an explanation of one issue.
type CreateIssueExplanationRequest struct {
	// IntegrationID names the customer's OpenAI or Anthropic AI integration.
	// It may be omitted when the account has exactly one.
	IntegrationID string `json:"integration_id,omitempty"`
	// Source false keeps the repository out of the run. By default the run
	// reads the failing commit when the app has a connected repository.
	Source *bool `json:"source,omitempty"`
}

// IssueExplanation is one agent run that explained, or is explaining, an
// issue. ID is the agent run's ID.
type IssueExplanation struct {
	ID          string     `json:"id"`
	IssueID     string     `json:"issue_id"`
	State       string     `json:"state"`
	RequestedAt time.Time  `json:"requested_at"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
	// DeploymentID is the release whose failure the run was given.
	DeploymentID string `json:"deployment_id,omitempty"`
	// SourceCommit is the commit whose source the run could read; empty when
	// it had the issue's evidence only.
	SourceCommit string `json:"source_commit,omitempty"`
	// Omitted names the kinds of evidence the run did not get in full.
	Omitted              []string `json:"omitted,omitempty"`
	ModelSpendMillicents int64    `json:"model_spend_millicents"`
	// Answer is set once the run succeeded. A model wrote it from text the
	// application's callers can influence: check it before acting on it.
	Answer  *IssueExplanationAnswer `json:"answer,omitempty"`
	Failure *AgentRunOutcome        `json:"failure,omitempty"`
}

// IssueExplanationAnswer is the validated answer.
type IssueExplanationAnswer struct {
	Summary  string                    `json:"summary"`
	Cause    string                    `json:"cause"`
	Location *IssueExplanationLocation `json:"location,omitempty"`
	// SuspectDeploymentID is always a release named in the issue's evidence.
	SuspectDeploymentID string                     `json:"suspect_deployment_id,omitempty"`
	Evidence            []IssueExplanationEvidence `json:"evidence"`
	Confidence          string                     `json:"confidence"`
	NextSteps           []string                   `json:"next_steps"`
	Unknowns            []string                   `json:"unknowns"`
}

type IssueExplanationLocation struct {
	File string `json:"file"`
	Line int    `json:"line,omitempty"`
}

// IssueExplanationEvidence is one fact the answer rests on; Source is
// "issue" or "code".
type IssueExplanationEvidence struct {
	Source    string `json:"source"`
	Reference string `json:"reference"`
	Detail    string `json:"detail"`
}

// IssueExplanationList is an issue's newest explanations.
type IssueExplanationList struct {
	Items []IssueExplanation `json:"items"`
}
