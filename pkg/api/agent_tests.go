package api

import (
	"encoding/json"
	"time"
)

// Test cases of agents declared in gregale.yaml (ADR-20261223120000 §5). A
// deployment that pins a version runs its cases before it is released.

// AgentTest is one test case as an agent version stores it.
type AgentTest struct {
	Name   string            `json:"name"`
	Inputs json.RawMessage   `json:"inputs,omitempty"`
	Expect []AgentTestExpect `json:"expect,omitempty"`
	// Checkout is the commit the case's run starts from.
	Checkout *AgentCheckout `json:"checkout,omitempty"`
	// PullRequest is the pull request of the checkout's repository the case's
	// run is about; 0 when it is about none.
	PullRequest int64 `json:"pull_request,omitempty"`
	// AllowTools are the agent's tools that act, or that wait for an
	// approval, which this case may use. Every other one is refused.
	AllowTools []string `json:"allow_tools,omitempty"`
	// Advisory reports a failure without blocking the release.
	Advisory bool `json:"advisory,omitempty"`
}

// GitHubTarget is the pull request the case's run is about; nil when it is
// about none.
func (t AgentTest) GitHubTarget() *AgentGitHubTarget {
	if t.PullRequest == 0 || t.Checkout == nil {
		return nil
	}
	return &AgentGitHubTarget{Repository: t.Checkout.Repository, Number: t.PullRequest}
}

// AgentTestExpect is one check of the run's result.json. Exactly one of
// Equals, Contains and Exists is set.
type AgentTestExpect struct {
	Pointer  string          `json:"pointer"`
	Equals   json.RawMessage `json:"equals,omitempty"`
	Contains string          `json:"contains,omitempty"`
	Exists   *bool           `json:"exists,omitempty"`
}

// States of a deployment's test case. A case that could not run is
// unavailable, not failed; both block the release unless it is advisory.
const (
	AgentTestPending     = "pending"
	AgentTestRunning     = "running"
	AgentTestPassed      = "passed"
	AgentTestFailed      = "failed"
	AgentTestUnavailable = "unavailable"
)

const (
	// AgentRunTriggerTest marks a run of a release's test case.
	AgentRunTriggerTest = "test"
	// CodeAgentTestsFailed: a required test case of an agent did not pass.
	CodeAgentTestsFailed = "deployment_agent_tests_failed"
	// CodeAgentTestsUnavailable: a required test case could not run.
	CodeAgentTestsUnavailable = "deployment_agent_tests_unavailable"
)

// AgentTestGatePoll is how often an activation waiting for test cases looks
// at them again, and AgentTestPoll how often the worker looks at a run.
const (
	AgentTestGatePoll = 5 * time.Second
	AgentTestPoll     = 5 * time.Second
)

// DeploymentAgentTest is one case of a deployment.
type DeploymentAgentTest struct {
	Agent    string `json:"agent"`
	Version  int    `json:"version"`
	Name     string `json:"name"`
	Advisory bool   `json:"advisory,omitempty"`
	State    string `json:"state"`
	Attempt  int    `json:"attempt"`
	RunID    string `json:"run_id,omitempty"`
	Detail   string `json:"detail,omitempty"`
	// ModelSpendMillicents is the model spend of the case's last run.
	ModelSpendMillicents int64      `json:"model_spend_millicents"`
	FinishedAt           *time.Time `json:"finished_at,omitempty"`
}

// DeploymentAgentTests is GET /v1/deployments/{id}/agent-tests.
type DeploymentAgentTests struct {
	Tests []DeploymentAgentTest `json:"tests"`
}
