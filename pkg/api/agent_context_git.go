package api

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

// Context packages that follow a branch of a GitHub repository
// (ADR-20261218233807 amendment 10).

// States of a package's branch sync.
const (
	AgentContextGitSyncPending = "pending"
	AgentContextGitSyncRunning = "running"
	AgentContextGitSyncDone    = "done"
	AgentContextGitSyncFailed  = "failed"
)

// PutAgentContextGitSourceRequest makes a package follow a branch. Path is
// the directory to read; empty means the repository's root. A directory with
// a context.yaml is the package; any other has its agent instructions, rules
// and skills imported.
type PutAgentContextGitSourceRequest struct {
	Repository     string `json:"repository"`
	Branch         string `json:"branch,omitempty"`
	Path           string `json:"path,omitempty"`
	InstallationID int64  `json:"installation_id,omitempty"`
	// Live makes each synced version live. Without it, versions after the
	// first are drafts.
	Live bool `json:"live,omitempty"`
}

// AgentContextGitSource is the branch a package follows and how its last
// sync went.
type AgentContextGitSource struct {
	Package        string     `json:"package"`
	Repository     string     `json:"repository"`
	Branch         string     `json:"branch"`
	Path           string     `json:"path,omitempty"`
	InstallationID int64      `json:"installation_id"`
	Live           bool       `json:"live"`
	State          string     `json:"state"`
	ErrorCode      string     `json:"error_code,omitempty"`
	Error          string     `json:"error,omitempty"`
	SyncedCommit   string     `json:"synced_commit,omitempty"`
	SyncedVersion  *int       `json:"synced_version,omitempty"`
	SyncedAt       *time.Time `json:"synced_at,omitempty"`
	// Checks reports whether pull requests that change the package get a
	// check.
	Checks    bool      `json:"checks,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// PutAgentContextGitSource makes a package follow a branch and starts a sync.
func (c *Client) PutAgentContextGitSource(ctx context.Context, name string, req PutAgentContextGitSourceRequest) (AgentContextGitSource, error) {
	var out AgentContextGitSource
	return out, c.do(ctx, http.MethodPut, agentContextPath(name, "git"), req, &out)
}

// GetAgentContextGitSource returns the branch a package follows.
func (c *Client) GetAgentContextGitSource(ctx context.Context, name string) (AgentContextGitSource, error) {
	var out AgentContextGitSource
	return out, c.do(ctx, http.MethodGet, agentContextPath(name, "git"), nil, &out)
}

// DeleteAgentContextGitSource stops a package following its branch.
func (c *Client) DeleteAgentContextGitSource(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodDelete, agentContextPath(name, "git"), nil, nil)
}

// SyncAgentContextGitSource asks for a sync of the branch's newest commit.
func (c *Client) SyncAgentContextGitSource(ctx context.Context, name string) (AgentContextGitSource, error) {
	var out AgentContextGitSource
	return out, c.do(ctx, http.MethodPost, agentContextPath(name, "git", "sync"), nil, &out)
}

// Checks on pull requests that change a package (amendment 11).

// States and conclusions of a check.
const (
	AgentContextCheckRunning = "running"
	AgentContextCheckDone    = "done"

	AgentContextCheckSuccess   = "success"
	AgentContextCheckFailure   = "failure"
	AgentContextCheckNeutral   = "neutral"
	AgentContextCheckCancelled = "cancelled"
)

// PutAgentContextChecksRequest turns on a check for pull requests that change
// a package that follows a branch. Suite runs for the package at the merge
// base and at the pull request's commit, so it names no version or proposal.
// MaxCostMillicents bounds the model cost of all of one pull request's
// checks; 0 means the default.
type PutAgentContextChecksRequest struct {
	Suite             AgentContextSuiteRequest `json:"suite"`
	MaxCostMillicents int64                    `json:"max_cost_millicents,omitempty"`
}

// Normalized fills omitted settings with their defaults.
func (r PutAgentContextChecksRequest) Normalized() PutAgentContextChecksRequest {
	r.Suite = r.Suite.Normalized()
	if r.MaxCostMillicents == 0 {
		r.MaxCostMillicents = AgentContextCheckMaxCostDefaultMillicents
	}
	return r
}

// Problem says what is wrong with the request's shape, or "".
func (r PutAgentContextChecksRequest) Problem() string {
	r = r.Normalized()
	if r.Suite.Version != 0 || r.Suite.Proposal != "" {
		return "a pull request check compares the pull request with the branch; drop version and proposal"
	}
	if r.MaxCostMillicents < AgentContextCheckMaxCostMinMillicents || r.MaxCostMillicents > AgentContextCheckMaxCostMaxMillicents {
		return fmt.Sprintf("max_cost_millicents must be %d to %d", AgentContextCheckMaxCostMinMillicents, AgentContextCheckMaxCostMaxMillicents)
	}
	suite := r.Suite
	suite.Version = 1 // Problem wants a candidate.
	return suite.Problem()
}

// AgentContextChecks are a package's check settings and its newest checks,
// without their results.
type AgentContextChecks struct {
	Package string `json:"package"`
	Enabled bool   `json:"enabled"`
	// FromTests is true when the checks run the package's saved tests,
	// because those are automatic and no check has settings of its own.
	FromTests         bool                      `json:"from_tests,omitempty"`
	Suite             *AgentContextSuiteRequest `json:"suite,omitempty"`
	MaxCostMillicents int64                     `json:"max_cost_millicents,omitempty"`
	Checks            []AgentContextCheck       `json:"checks"`
}

// AgentContextCheck is one commit of a pull request, checked. In Result, live
// is the package at the merge base and candidate the one at the commit.
type AgentContextCheck struct {
	ID             string             `json:"id"`
	Package        string             `json:"package"`
	Repository     string             `json:"repository"`
	PullRequest    int                `json:"pull_request"`
	Commit         string             `json:"commit"`
	State          string             `json:"state"`
	Conclusion     string             `json:"conclusion,omitempty"`
	Title          string             `json:"title"`
	Summary        string             `json:"summary"`
	CostMillicents int64              `json:"cost_millicents"`
	Result         *AgentContextSuite `json:"result,omitempty"`
	CreatedAt      time.Time          `json:"created_at"`
	FinishedAt     *time.Time         `json:"finished_at,omitempty"`
}

// PutAgentContextChecks turns on or replaces a package's pull request checks.
func (c *Client) PutAgentContextChecks(ctx context.Context, name string, req PutAgentContextChecksRequest) (AgentContextChecks, error) {
	var out AgentContextChecks
	return out, c.do(ctx, http.MethodPut, agentContextPath(name, "git", "checks"), req, &out)
}

// GetAgentContextChecks returns a package's check settings and newest checks.
func (c *Client) GetAgentContextChecks(ctx context.Context, name string) (AgentContextChecks, error) {
	var out AgentContextChecks
	return out, c.do(ctx, http.MethodGet, agentContextPath(name, "git", "checks"), nil, &out)
}

// GetAgentContextCheck returns one check with its result.
func (c *Client) GetAgentContextCheck(ctx context.Context, name, id string) (AgentContextCheck, error) {
	var out AgentContextCheck
	return out, c.do(ctx, http.MethodGet, agentContextPath(name, "git", "checks", id), nil, &out)
}

// DeleteAgentContextChecks turns a package's pull request checks off.
func (c *Client) DeleteAgentContextChecks(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodDelete, agentContextPath(name, "git", "checks"), nil, nil)
}
