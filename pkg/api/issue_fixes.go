// adr: 20261226173000
package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// IssueFixNoChanges is a finished fix that changed no file. The other states
// are those of an explanation.
const IssueFixNoChanges = "no_changes"

// CreateIssueFixRequest starts a fix from an explanation that read the
// source.
type CreateIssueFixRequest struct {
	ExplanationID string `json:"explanation_id"`
	// IntegrationID is that of CreateIssueExplanationRequest.
	IntegrationID string `json:"integration_id,omitempty"`
}

// IssueFix is one agent run that drafted, or is drafting, a fix. ID is the
// agent run's ID.
type IssueFix struct {
	ID            string     `json:"id"`
	IssueID       string     `json:"issue_id"`
	ExplanationID string     `json:"explanation_id"`
	State         string     `json:"state"`
	RequestedAt   time.Time  `json:"requested_at"`
	StartedAt     *time.Time `json:"started_at,omitempty"`
	FinishedAt    *time.Time `json:"finished_at,omitempty"`
	// SourceCommit is the commit the change is made on.
	SourceCommit         string `json:"source_commit"`
	ModelSpendMillicents int64  `json:"model_spend_millicents"`
	// Summary and Checks are the model's own account of the change. Files is
	// what it changed.
	Summary string   `json:"summary,omitempty"`
	Checks  []string `json:"checks,omitempty"`
	// TestsRun is always false: the run cannot install dependencies.
	TestsRun bool `json:"tests_run"`
	// ChangesSHA256 and Files are set when one fix is read. The digest names
	// exactly the changes shown, and opening the pull request asks for it.
	// It is left out when their diff could not be made.
	ChangesSHA256 string               `json:"changes_sha256,omitempty"`
	Files         []IssueFixFile       `json:"files,omitempty"`
	PullRequest   *IssueFixPullRequest `json:"pull_request,omitempty"`
	Failure       *AgentRunOutcome     `json:"failure,omitempty"`
}

// What a fix does to a file.
const (
	IssueFixFileAdded    = "added"
	IssueFixFileModified = "modified"
	IssueFixFileDeleted  = "deleted"
)

// Why IssueFixFile has no patch.
const (
	IssueFixPatchBinary            = "binary"
	IssueFixPatchTooLarge          = "too_large"
	IssueFixPatchModeOnly          = "mode_only"
	IssueFixPatchEmpty             = "empty_file"
	IssueFixPatchSourceUnavailable = "source_unavailable"
	// IssueFixPatchSourceDiffers: the commit has other content at this path
	// than its source archive, which the run worked from (.gitattributes).
	IssueFixPatchSourceDiffers = "source_differs"
)

// IssueFixFile is one changed file. Gregale computes the patch from the
// source commit and the files the run left. In Path and Patch, characters a
// reader could not see are written as <U+202E>.
type IssueFixFile struct {
	Path   string `json:"path"`
	Change string `json:"change"`
	// Mode is the file's Git mode after the change, and OldMode the one
	// before it when that differs.
	Mode         string `json:"mode,omitempty"`
	OldMode      string `json:"old_mode,omitempty"`
	SizeBytes    int    `json:"size_bytes"`
	Patch        string `json:"patch,omitempty"`
	PatchOmitted string `json:"patch_omitted,omitempty"`
}

// IssueFixPullRequest is the draft pull request that holds a fix.
type IssueFixPullRequest struct {
	Number int64  `json:"number"`
	URL    string `json:"url"`
}

// IssueFixList is an issue's newest fixes, without their files.
type IssueFixList struct {
	Items []IssueFix `json:"items"`
}

// OpenIssueFixPullRequestRequest names the changes the caller has seen.
type OpenIssueFixPullRequestRequest struct {
	ChangesSHA256 string `json:"changes_sha256"`
}

const (
	// CodeIssueFixNotFound: the issue has no such fix.
	CodeIssueFixNotFound = "issue_fix_not_found"
	// CodeIssueFixExplanation: a fix needs a succeeded explanation that read
	// the source.
	CodeIssueFixExplanation = "issue_fix_explanation_required"
	// CodeIssueFixSource: the failing commit's repository is not available.
	CodeIssueFixSource = "issue_fix_source_unavailable"
	// CodeIssueFixNotReady: the fix has no changes to open.
	CodeIssueFixNotReady = "issue_fix_not_ready"
	// CodeIssueFixChanged: changes_sha256 is not that of the fix.
	CodeIssueFixChanged = "issue_fix_changed"
	// CodeIssueFixBusy: too many fixes are being read or opened.
	CodeIssueFixBusy = "issue_fix_busy"
	// CodeIssueFixRefused: GitHub refused the pull request.
	CodeIssueFixRefused = "issue_fix_pull_request_refused"
	// CodeIssueFixGitHub: GitHub did not answer.
	CodeIssueFixGitHub = "issue_fix_github_unavailable"
)

func issueFixesPath(slug, issueID string) string {
	return "/v1/apps/" + url.PathEscape(slug) + "/issues/" + url.PathEscape(issueID) + "/fixes"
}

// CreateIssueFix starts an agent run that drafts a fix, or returns the one
// already running for the issue.
func (c *Client) CreateIssueFix(ctx context.Context, slug, issueID string, req CreateIssueFixRequest) (IssueFix, error) {
	var out IssueFix
	return out, c.do(ctx, http.MethodPost, issueFixesPath(slug, issueID), req, &out)
}

// ListIssueFixes lists an issue's newest fixes, without their files.
func (c *Client) ListIssueFixes(ctx context.Context, slug, issueID string) (IssueFixList, error) {
	var out IssueFixList
	return out, c.do(ctx, http.MethodGet, issueFixesPath(slug, issueID), nil, &out)
}

// GetIssueFix reads one fix with its diff.
func (c *Client) GetIssueFix(ctx context.Context, slug, issueID, id string) (IssueFix, error) {
	var out IssueFix
	return out, c.doIssueFix(ctx, http.MethodGet, issueFixesPath(slug, issueID)+"/"+url.PathEscape(id), nil, &out)
}

// OpenIssueFixPullRequest opens the draft pull request that holds a fix, or
// returns the one it has.
func (c *Client) OpenIssueFixPullRequest(ctx context.Context, slug, issueID, id string, req OpenIssueFixPullRequestRequest) (IssueFix, error) {
	var out IssueFix
	return out, c.doIssueFix(ctx, http.MethodPost, issueFixesPath(slug, issueID)+"/"+url.PathEscape(id)+"/pull-request", req, &out)
}

// doIssueFix waits for a server that downloads the repository, or writes to
// it, before it answers.
func (c *Client) doIssueFix(ctx context.Context, method, path string, in, out any) error {
	ctx = context.WithValue(ctx, longAnswerKey{}, true)
	return c.doWithClientAndIdempotencyKey(ctx, c.operationHTTP(IssueFixClientTimeout), method, path, in, out, "")
}
