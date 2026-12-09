package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

type PreviewBrowserFixRequest struct {
	FailedCheckID string `json:"failed_browser_check_id"`
	FixCommitSHA  string `json:"fix_commit_sha,omitempty"`
	FixCheckID    string `json:"fix_browser_check_id,omitempty"`
}

func (r PreviewBrowserFixRequest) Validate() error {
	if !ValidDeploymentResponseCheckID(r.FailedCheckID) {
		return fmt.Errorf("provide the exact failed browser check ID")
	}
	if r.FixCommitSHA != "" && !ValidSourceConfigurationCommit(r.FixCommitSHA) {
		return fmt.Errorf("provide the full fix commit SHA")
	}
	if r.FixCheckID != "" && !ValidDeploymentResponseCheckID(r.FixCheckID) {
		return fmt.Errorf("provide the exact fix browser check ID")
	}
	if r.FixCommitSHA == "" && r.FixCheckID == "" {
		return fmt.Errorf("provide a fix commit or fix browser check ID")
	}
	return nil
}

const (
	PreviewBrowserFixPending    = "pending"
	PreviewBrowserFixVerified   = "verified"
	PreviewBrowserFixFailed     = "still_failing"
	PreviewBrowserFixChanged    = "check_changed"
	PreviewBrowserFixUnverified = "check_unverified"
)

type PreviewBrowserFixComparison struct {
	Preview       string                   `json:"preview"`
	Outcome       string                   `json:"outcome"`
	Detail        string                   `json:"detail"`
	Before        PreviewBrowserCheck      `json:"before"`
	After         *PreviewBrowserCheck     `json:"after,omitempty"`
	Recheck       PreviewBrowserFixRequest `json:"recheck"`
	ComparisonURL string                   `json:"comparison_url,omitempty"`
}

const PreviewBrowserFixReviewPage = "preview-browser-fix"

func PreviewBrowserFixReviewURL(host, root string, before, after PreviewBrowserCheck) string {
	if !ValidDeploymentResponseCheckID(before.ID) || !ValidDeploymentResponseCheckID(after.ID) {
		return ""
	}
	for _, workload := range after.Workloads {
		if workload.Preview != root {
			continue
		}
		link, err := url.Parse(PreviewDeploymentReviewURL(host, root, workload.DeploymentID))
		if err != nil || link.Host == "" {
			return ""
		}
		link.Path += "/" + PreviewBrowserFixReviewPage
		link.RawQuery = url.Values{"failed_browser_check": {before.ID}, "fix_browser_check": {after.ID}}.Encode()
		link.Fragment = ""
		return link.String()
	}
	return ""
}

func (c *Client) ComparePreviewBrowserFix(ctx context.Context, preview string, req PreviewBrowserFixRequest) (PreviewBrowserFixComparison, error) {
	var out PreviewBrowserFixComparison
	if err := req.Validate(); err != nil {
		return out, err
	}
	query := url.Values{}
	if req.FixCommitSHA != "" {
		query.Set("fix_commit_sha", req.FixCommitSHA)
	}
	if req.FixCheckID != "" {
		query.Set("fix_browser_check_id", req.FixCheckID)
	}
	err := c.do(ctx, http.MethodGet, "/v1/preview/"+url.PathEscape(preview)+"/browser-checks/"+url.PathEscape(req.FailedCheckID)+"/compare?"+query.Encode(), nil, &out)
	return out, err
}
