package api

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"
)

// AgentGitHubActionsWorkflowPath is the workflow `gregale mcp connect --ci`
// writes; a keyless connection trusts it by default (ADR-20261211105719).
const AgentGitHubActionsWorkflowPath = ".github/workflows/gregale-agent.yml"

// AgentGitHubActionsTrustRequest is the body of
// PUT /v1/agent-connections/{id}/github-actions (ADR-20261211105719): the
// GitHub Actions workflow whose runs may exchange their OIDC token for an
// hour's token acting as the connection's agent key.
type AgentGitHubActionsTrustRequest struct {
	// Repository is OWNER/NAME; RepositoryID and RepositoryOwnerID are
	// GitHub's immutable IDs for it.
	Repository        string `json:"repository"`
	RepositoryID      int64  `json:"repository_id"`
	RepositoryOwnerID int64  `json:"repository_owner_id"`
	// WorkflowPath defaults to AgentGitHubActionsWorkflowPath.
	WorkflowPath string `json:"workflow_path,omitempty"`
	// Branch is the branch the workflow runs on, without refs/heads/.
	Branch string `json:"branch"`
}

// AgentGitHubActionsTrustResponse is the trust a keyless connection has.
type AgentGitHubActionsTrustResponse struct {
	ConnectionID      string `json:"connection_id"`
	Repository        string `json:"repository"`
	RepositoryID      int64  `json:"repository_id"`
	RepositoryOwnerID int64  `json:"repository_owner_id"`
	WorkflowPath      string `json:"workflow_path"`
	Ref               string `json:"ref"`
	// Audience is the aud the workflow requests its OIDC token for.
	Audience  string `json:"audience"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

var (
	githubRepositoryRe   = regexp.MustCompile(`^[A-Za-z0-9-]{1,39}/[A-Za-z0-9_.-]{1,100}$`)
	githubWorkflowPathRe = regexp.MustCompile(`^\.github/workflows/[A-Za-z0-9_.-]{1,100}\.ya?ml$`)
	githubBranchRe       = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,255}$`)
)

// Normalize trims the request, fills the default workflow and checks each
// field has GitHub's shape.
func (r *AgentGitHubActionsTrustRequest) Normalize() error {
	r.Repository = strings.TrimSpace(r.Repository)
	r.WorkflowPath = strings.TrimSpace(r.WorkflowPath)
	r.Branch = strings.TrimPrefix(strings.TrimSpace(r.Branch), "refs/heads/")
	if r.WorkflowPath == "" {
		r.WorkflowPath = AgentGitHubActionsWorkflowPath
	}
	switch {
	case !githubRepositoryRe.MatchString(r.Repository):
		return errors.New("repository must be OWNER/NAME")
	case r.RepositoryID <= 0 || r.RepositoryOwnerID <= 0:
		return errors.New("repository_id and repository_owner_id must be the repository's GitHub IDs")
	case !githubWorkflowPathRe.MatchString(r.WorkflowPath):
		return errors.New("workflow_path must be a file in .github/workflows ending .yml or .yaml")
	case !githubBranchRe.MatchString(r.Branch) || strings.Contains(r.Branch, "..") ||
		strings.HasPrefix(r.Branch, "/") || strings.HasSuffix(r.Branch, "/") || strings.HasSuffix(r.Branch, ".lock"):
		return errors.New("branch must be a branch name")
	}
	return nil
}

// SetAgentConnectionGitHubActions attaches a GitHub Actions trust to an agent
// key connection, making it keyless (ADR-20261211105719).
func (c *Client) SetAgentConnectionGitHubActions(ctx context.Context, id string, req AgentGitHubActionsTrustRequest) (AgentGitHubActionsTrustResponse, error) {
	var out AgentGitHubActionsTrustResponse
	err := c.do(ctx, "PUT", "/v1/agent-connections/"+url.PathEscape(id)+"/github-actions", req, &out)
	return out, err
}
