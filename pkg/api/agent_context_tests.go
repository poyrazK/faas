// adr: 20261218233807
package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// PutAgentContextTestsRequest saves the suite that tests a package
// (ADR-20261218233807 amendment 18). It names no version or proposal. With
// Automatic it runs on every suggested fix, proposal and pull request, each
// with MaxCostMillicents of model cost; 0 means the default.
type PutAgentContextTestsRequest struct {
	Suite             AgentContextSuiteRequest `json:"suite"`
	Automatic         bool                     `json:"automatic"`
	MaxCostMillicents int64                    `json:"max_cost_millicents,omitempty"`
}

// Checks are the pull request check settings the request amounts to.
func (r PutAgentContextTestsRequest) Checks() PutAgentContextChecksRequest {
	return PutAgentContextChecksRequest{Suite: r.Suite, MaxCostMillicents: r.MaxCostMillicents}.Normalized()
}

// Problem says what is wrong with the request's shape, or "".
func (r PutAgentContextTestsRequest) Problem() string {
	if r.Suite.Version != 0 || r.Suite.Proposal != "" {
		return "saved tests run for any version; drop version and proposal"
	}
	return r.Checks().Problem()
}

// AgentContextTests are a package's saved tests; Suite is nil while none are
// saved.
type AgentContextTests struct {
	Package           string                    `json:"package"`
	Suite             *AgentContextSuiteRequest `json:"suite,omitempty"`
	Automatic         bool                      `json:"automatic"`
	AutomaticSince    *time.Time                `json:"automatic_since,omitempty"`
	MaxCostMillicents int64                     `json:"max_cost_millicents,omitempty"`
}

// AgentContextFailedRun is a failed run that used a package: what a test can
// be written for. TestedBy names the saved task that was. The run of a hosted
// agent names it, whose test cases are in gregale.yaml.
type AgentContextFailedRun struct {
	Run      string    `json:"run"`
	Version  int       `json:"version"`
	At       time.Time `json:"at"`
	Reason   string    `json:"reason,omitempty"`
	Agent    string    `json:"agent,omitempty"`
	TestedBy string    `json:"tested_by,omitempty"`
}

// AgentContextFailedRunList answers GET …/tests/failures.
type AgentContextFailedRunList struct {
	Failures []AgentContextFailedRun `json:"failures"`
}

// PutAgentContextTests saves or replaces a package's tests.
func (c *Client) PutAgentContextTests(ctx context.Context, name string, req PutAgentContextTestsRequest) (AgentContextTests, error) {
	var out AgentContextTests
	return out, c.do(ctx, http.MethodPut, agentContextPath(name, "tests"), req, &out)
}

// GetAgentContextTests returns a package's saved tests.
func (c *Client) GetAgentContextTests(ctx context.Context, name string) (AgentContextTests, error) {
	var out AgentContextTests
	return out, c.do(ctx, http.MethodGet, agentContextPath(name, "tests"), nil, &out)
}

// DeleteAgentContextTests removes a package's saved tests and stops those
// that started by themselves.
func (c *Client) DeleteAgentContextTests(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodDelete, agentContextPath(name, "tests"), nil, nil)
}

// ListAgentContextFailedRuns lists the newest failed runs of a package.
func (c *Client) ListAgentContextFailedRuns(ctx context.Context, name string) (AgentContextFailedRunList, error) {
	var out AgentContextFailedRunList
	return out, c.do(ctx, http.MethodGet, agentContextPath(name, "tests", "failures"), nil, &out)
}

// AddAgentContextTestTask adds a task to a package's saved tests.
func (c *Client) AddAgentContextTestTask(ctx context.Context, name string, task AgentContextSuiteTask) (AgentContextTests, error) {
	var out AgentContextTests
	return out, c.do(ctx, http.MethodPost, agentContextPath(name, "tests", "tasks"), task, &out)
}

// RemoveAgentContextTestTask removes a task from a package's saved tests.
func (c *Client) RemoveAgentContextTestTask(ctx context.Context, name, task string) (AgentContextTests, error) {
	var out AgentContextTests
	return out, c.do(ctx, http.MethodDelete, agentContextPath(name, "tests", "tasks", url.PathEscape(task)), nil, &out)
}
