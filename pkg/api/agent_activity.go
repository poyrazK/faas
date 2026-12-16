package api

import (
	"context"
	"net/url"
	"strconv"
)

// AgentActivityEntry is one write request an agent key made
// (ADR-20261107220000).
type AgentActivityEntry struct {
	ID     string `json:"id"`
	Method string `json:"method"`
	Path   string `json:"path"`
	Status int    `json:"status"`
	// ApprovalID names the approval request the write went through on.
	ApprovalID string `json:"approval_id,omitempty"`
	// Reason is what the agent said the request is for, when it said.
	Reason    string `json:"reason,omitempty"`
	CreatedAt string `json:"created_at"`
	// Run is the keyless CI run that made the request (ADR-20261211105719
	// amendment 2); absent for requests made with the key itself.
	Run *AgentActivityRun `json:"run,omitempty"`
}

// AgentActivityRun is the GitHub Actions run a keyless CI run token was
// exchanged for, from its verified OIDC claims.
type AgentActivityRun struct {
	Repository  string `json:"repository"`
	WorkflowRef string `json:"workflow_ref"`
	Ref         string `json:"ref"`
	SHA         string `json:"sha"`
	RunID       int64  `json:"run_id"`
	RunAttempt  int64  `json:"run_attempt"`
	// URL is the run attempt on GitHub.
	URL string `json:"url"`
}

// GitHubActionsRunURL links a GitHub Actions run attempt.
func GitHubActionsRunURL(repository string, runID, attempt int64) string {
	return "https://github.com/" + repository + "/actions/runs/" + strconv.FormatInt(runID, 10) +
		"/attempts/" + strconv.FormatInt(attempt, 10)
}

// AgentActivityResponse is one page of an agent's activity, newest first.
type AgentActivityResponse struct {
	Activity []AgentActivityEntry `json:"activity"`
	// NextBefore, passed as ?before, fetches the next older page; empty on
	// the last page.
	NextBefore string `json:"next_before,omitempty"`
}

// activityPath adds the page cursor, size and run filter to an activity
// route; empty and zero take the defaults (every run).
func activityPath(path, before string, limit int, run int64) string {
	v := url.Values{}
	if run > 0 {
		v.Set("run", strconv.FormatInt(run, 10))
	}
	if before != "" {
		v.Set("before", before)
	}
	if limit > 0 {
		v.Set("limit", strconv.Itoa(limit))
	}
	if len(v) == 0 {
		return path
	}
	return path + "?" + v.Encode()
}

// AgentConnectionSelfActivity reads the calling agent key's own write
// requests.
func (c *Client) AgentConnectionSelfActivity(ctx context.Context, before string, limit int) (AgentActivityResponse, error) {
	return c.AgentConnectionActivity(ctx, "self", before, limit, 0)
}

// AgentConnectionActivity reads the write requests of one of the caller's
// agent connections; id "self" reads the calling agent's own. A run other
// than 0 keeps only that keyless CI run's requests.
func (c *Client) AgentConnectionActivity(ctx context.Context, id string, before string, limit int, run int64) (AgentActivityResponse, error) {
	var out AgentActivityResponse
	err := c.do(ctx, "GET", activityPath("/v1/agent-connections/"+url.PathEscape(id)+"/activity", before, limit, run), nil, &out)
	return out, err
}

// OrgAgentConnectionActivity reads the write requests of an agent acting in
// the organization; owners and admins only. A run other than 0 keeps only
// that keyless CI run's requests.
func (c *Client) OrgAgentConnectionActivity(ctx context.Context, org, id string, before string, limit int, run int64) (AgentActivityResponse, error) {
	var out AgentActivityResponse
	err := c.do(ctx, "GET", activityPath("/v1/orgs/"+url.PathEscape(org)+"/agent-connections/"+url.PathEscape(id)+"/activity", before, limit, run), nil, &out)
	return out, err
}
