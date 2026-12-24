package api

import (
	"context"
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
	CreatedAt      time.Time  `json:"created_at"`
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
