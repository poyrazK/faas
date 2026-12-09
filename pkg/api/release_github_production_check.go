package api

import "time"

const GitHubTaskProductionVerified = "gregale-production-verified"

func GitHubProductionVerifiedEnvironment(app string) string {
	return "verified-production/" + app
}

const (
	ReleaseGitHubCheckBuilding   = "building"
	ReleaseGitHubCheckStaged     = "staged"
	ReleaseGitHubCheckRollingOut = "rolling_out"
	ReleaseGitHubCheckVerifying  = "verifying"
	ReleaseGitHubCheckVerified   = "verified"
	ReleaseGitHubCheckFailed     = "failed"
	ReleaseGitHubCheckAborted    = "aborted"
	ReleaseGitHubCheckSuperseded = "superseded"
)

// ReleaseGitHubProductionCheck describes the post-merge check for one release.
type ReleaseGitHubProductionCheck struct {
	Status           string                         `json:"status"`
	Message          string                         `json:"message"`
	URL              string                         `json:"url,omitempty"`
	WorkflowDelivery *ReleaseGitHubWorkflowDelivery `json:"workflow_delivery,omitempty"`
}

// ReleaseGitHubWorkflowDelivery reports whether GitHub accepted the event.
type ReleaseGitHubWorkflowDelivery struct {
	Status      string                        `json:"status"`
	EventID     string                        `json:"event_id"`
	DeliveredAt *time.Time                    `json:"delivered_at,omitempty"`
	Smoke       *ReleaseGitHubProductionSmoke `json:"smoke,omitempty"`
}

const (
	GitHubProductionSmokeAwaitingRun = "awaiting_run"
	GitHubProductionSmokeRunning     = "running"
	GitHubProductionSmokePassed      = "passed"
	GitHubProductionSmokeFailed      = "failed"
)

// ReleaseGitHubProductionSmoke records the newest status and recent GitHub job attempts.
type ReleaseGitHubProductionSmoke struct {
	Status   string                                `json:"status"`
	Attempts []ReleaseGitHubProductionSmokeAttempt `json:"attempts,omitempty"`
}

type ReleaseGitHubProductionSmokeAttempt struct {
	Status     string    `json:"status"`
	RunID      string    `json:"run_id"`
	RunAttempt int64     `json:"run_attempt"`
	JobID      string    `json:"job_id"`
	JobURL     string    `json:"job_url"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// GitHubProductionSmokeReport is submitted by a GitHub OIDC-authenticated smoke job.
// The run identity is taken from the verified token.
type GitHubProductionSmokeReport struct {
	DeploymentID        string `json:"deployment_id"`
	EventID             string `json:"event_id"`
	VerificationAttempt string `json:"verification_attempt_id"`
	GitHubDeploymentID  string `json:"github_deployment_id"`
	Status              string `json:"status"`
}
