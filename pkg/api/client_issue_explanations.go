// adr: 20261223090000
package api

import (
	"context"
	"net/url"
)

func issueExplanationsPath(slug, issueID string) string {
	return "/v1/apps/" + url.PathEscape(slug) + "/issues/" + url.PathEscape(issueID) + "/explanations"
}

// ExplainIssue starts an agent run that explains an issue, or returns the
// one already running for it.
func (c *Client) ExplainIssue(ctx context.Context, slug, issueID string, req CreateIssueExplanationRequest) (IssueExplanation, error) {
	var out IssueExplanation
	return out, c.do(ctx, "POST", issueExplanationsPath(slug, issueID), req, &out)
}

// ListIssueExplanations lists an issue's newest explanations.
func (c *Client) ListIssueExplanations(ctx context.Context, slug, issueID string) (IssueExplanationList, error) {
	var out IssueExplanationList
	return out, c.do(ctx, "GET", issueExplanationsPath(slug, issueID), nil, &out)
}

// GetIssueExplanation reads one explanation.
func (c *Client) GetIssueExplanation(ctx context.Context, slug, issueID, id string) (IssueExplanation, error) {
	var out IssueExplanation
	return out, c.do(ctx, "GET", issueExplanationsPath(slug, issueID)+"/"+url.PathEscape(id), nil, &out)
}
