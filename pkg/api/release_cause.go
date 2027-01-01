package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// Which change broke a release (ADR-20270101150000).

// Answers to which change broke a release.
const (
	// ReleaseCauseLikely: the evidence points at the first suspect.
	ReleaseCauseLikely = "likely"
	// ReleaseCauseUnclear: nothing singles out one change.
	ReleaseCauseUnclear = "unclear"
	// ReleaseCauseNoFailure: the release was not rolled back and shows no
	// failure the release before it did not have.
	ReleaseCauseNoFailure = "no_failure"
	// ReleaseCauseNoCodeChange: both releases run the same commit.
	ReleaseCauseNoCodeChange = "no_code_change"
	// ReleaseCauseFirstRelease: there is no earlier release to compare with.
	ReleaseCauseFirstRelease = "first_release"
	// ReleaseCauseUnavailable: the commits could not be read; Note says why.
	ReleaseCauseUnavailable = "unavailable"
)

// How sure a suspect is.
const (
	ReleaseCauseHigh   = "high"
	ReleaseCauseMedium = "medium"
	ReleaseCauseLow    = "low"
)

// Kinds of a release's failures.
const (
	ReleaseCauseError        = "error"
	ReleaseCauseFailingRoute = "failing_route"
	ReleaseCauseSlowRoute    = "slow_route"
)

// Kinds of evidence against a change.
const (
	ReleaseCauseErrorLine  = "error_line"
	ReleaseCauseErrorFile  = "error_file"
	ReleaseCauseRouteFile  = "route_file"
	ReleaseCauseOnlyChange = "only_change"
)

// ReleaseCause joins what went wrong in a release with the changes it brought.
type ReleaseCause struct {
	App              string `json:"app"`
	DeploymentID     string `json:"deployment_id"`
	Revision         int    `json:"revision,omitempty"`
	BaselineID       string `json:"baseline_id,omitempty"`
	BaselineRevision int    `json:"baseline_revision,omitempty"`
	Status           string `json:"status"`
	Summary          string `json:"summary"`
	// RolledBack is true when traffic left this release for an earlier one.
	RolledBack   bool       `json:"rolled_back"`
	RolledBackAt *time.Time `json:"rolled_back_at,omitempty"`
	// Reason is why, as the rollout recorded it.
	Reason   string                `json:"reason,omitempty"`
	Failures []ReleaseCauseFailure `json:"failures"`
	// Suspects have evidence against them, the likeliest first.
	Suspects []ReleaseCauseSuspect `json:"suspects"`
	// ChangesChecked of TotalChanges had their files compared with the
	// failures. A merged branch is one change.
	ChangesChecked int `json:"changes_checked"`
	TotalChanges   int `json:"total_changes"`
	// OtherChanges names settings that changed with the code.
	OtherChanges string `json:"other_changes,omitempty"`
	Note         string `json:"note,omitempty"`
}

// ReleaseCauseFailure is one thing the release did worse than the one before.
type ReleaseCauseFailure struct {
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	IssueID string `json:"issue_id,omitempty"`
	Events  int64  `json:"events,omitempty"`
	// File and Line are where the app's own code raised the error.
	File         string `json:"file,omitempty"`
	Line         int    `json:"line,omitempty"`
	Route        string `json:"route,omitempty"`
	Requests     int64  `json:"requests,omitempty"`
	ServerErrors int64  `json:"server_errors,omitempty"`
	P95MS        int    `json:"p95_ms,omitempty"`
	// BaselineP95MS is the same route's in the release before.
	BaselineP95MS int `json:"baseline_p95_ms,omitempty"`
}

// ReleaseCauseSuspect is one change: a pull request, or a commit without one.
type ReleaseCauseSuspect struct {
	CommitSHA   string                 `json:"commit_sha"`
	PullRequest int                    `json:"pull_request,omitempty"`
	Title       string                 `json:"title"`
	Author      string                 `json:"author,omitempty"`
	URL         string                 `json:"url"`
	Confidence  string                 `json:"confidence"`
	Evidence    []ReleaseCauseEvidence `json:"evidence"`
}

// ReleaseCauseEvidence is one reason to suspect a change.
type ReleaseCauseEvidence struct {
	Kind   string `json:"kind"`
	Detail string `json:"detail"`
	File   string `json:"file,omitempty"`
	Line   int    `json:"line,omitempty"`
}

// OpenReleaseRevertRequest names the change to take back. It must be one the
// release brought.
type OpenReleaseRevertRequest struct {
	CommitSHA string `json:"commit_sha"`
}

// ReleaseRevert is the draft pull request that undoes a change.
type ReleaseRevert struct {
	CommitSHA   string `json:"commit_sha"`
	PullRequest int64  `json:"pull_request"`
	URL         string `json:"url"`
	Branch      string `json:"branch"`
	BaseBranch  string `json:"base_branch"`
}

func releaseCausePath(deploymentID string) string {
	return "/v1/deployments/" + url.PathEscape(deploymentID) + "/release-cause"
}

// GetReleaseCause looks for the change that broke a release.
func (c *Client) GetReleaseCause(ctx context.Context, deploymentID string) (ReleaseCause, error) {
	var out ReleaseCause
	return out, c.do(ctx, http.MethodGet, releaseCausePath(deploymentID), nil, &out)
}

// OpenReleaseRevert opens a draft pull request that undoes one change of a
// release, or returns the one already opened for it.
func (c *Client) OpenReleaseRevert(ctx context.Context, deploymentID string, req OpenReleaseRevertRequest) (ReleaseRevert, error) {
	var out ReleaseRevert
	return out, c.do(ctx, http.MethodPost, releaseCausePath(deploymentID)+"/revert", req, &out)
}
