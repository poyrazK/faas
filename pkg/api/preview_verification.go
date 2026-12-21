package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type PreviewVerificationRequest struct {
	CommitSHA    string `json:"commit_sha"`
	Path         string `json:"path"`
	ParentApp    string `json:"parent_app,omitempty"`
	DeploymentID string `json:"deployment_id,omitempty"`
}

func (r PreviewVerificationRequest) Validate() error {
	if !ValidSourceConfigurationCommit(r.CommitSHA) {
		return fmt.Errorf("commit_sha must be the full 40-character pull request head SHA")
	}
	if !ValidDeploymentResponseCheckPath(r.Path) {
		return fmt.Errorf("path must be a bounded app-relative GET path")
	}
	if r.ParentApp != "" && !ValidAppSlug(r.ParentApp) {
		return fmt.Errorf("parent_app must be a valid app slug")
	}
	if r.DeploymentID != "" && !ValidDeploymentResponseCheckID(r.DeploymentID) {
		return fmt.Errorf("deployment_id must be an exact deployment UUID")
	}
	return nil
}

// PreviewDeploymentReviewURL addresses the authenticated deployment page.
func PreviewDeploymentReviewURL(host, slug, deploymentID string) string {
	if host == "" || !ValidDeploymentResponseCheckID(deploymentID) {
		return ""
	}
	link := url.URL{Scheme: "https", Host: host, Path: "/dashboard/apps/" + slug + "/deployments/" + deploymentID}
	switch {
	case ValidPreviewAppSlug(slug):
		link.Fragment = "preview-response"
	case !ValidRepositoryPreviewSlug(slug):
		return ""
	}
	return link.String()
}

// PreviewVerificationReviewURL selects a PR head that uses a deployment
// built from an earlier head, even before a response check is recorded.
func PreviewVerificationReviewURL(host, slug, deploymentID, head string) string {
	link, err := url.Parse(PreviewDeploymentReviewURL(host, slug, deploymentID))
	if err != nil || link.Host == "" || !ValidPreviewAppSlug(slug) || !ValidSourceConfigurationCommit(head) {
		return ""
	}
	link.RawQuery = "preview_head=" + head
	return link.String()
}

func PreviewVerificationReviewHead(query string) string {
	head, ok := strings.CutPrefix(query, "preview_head=")
	if !ok || !ValidSourceConfigurationCommit(head) {
		return ""
	}
	return head
}

// PreviewFailureDiagnosticsURL opens the signed-in view of one deployment's
// original automatic check. Its URL contains only the release selector.
func PreviewFailureDiagnosticsURL(host, slug, deploymentID string) string {
	link, err := url.Parse(PreviewDeploymentReviewURL(host, slug, deploymentID))
	if err != nil || link.Host == "" {
		return ""
	}
	link.RawQuery = "diagnose_preview=1"
	link.Fragment = "preview-diagnostics"
	return link.String()
}

type PreviewVerificationDiagnostics struct {
	URL    string               `json:"url"`
	Lookup PreviewRequestLookup `json:"lookup"`
}

const (
	PreviewVerificationPending     = "pending"
	PreviewVerificationVerified    = "verified"
	PreviewVerificationFailed      = "failed"
	PreviewVerificationUnavailable = "unavailable"
)

// PreviewWorkloadVerification describes a required HTTP check on one selected
// workload. The check is bound to the deployment's source and contract.
type PreviewWorkloadVerification struct {
	Workload       string                       `json:"workload"`
	ParentApp      string                       `json:"parent_app"`
	Preview        string                       `json:"preview"`
	DeploymentID   string                       `json:"deployment_id"`
	CommitSHA      string                       `json:"commit_sha"`
	ContractSHA256 string                       `json:"contract_sha256"`
	Status         string                       `json:"status"`
	Result         *PreviewVerificationResponse `json:"result,omitempty"`
}

// PreviewWorkloadVerificationStatus rolls up configured checks. An empty
// selection has no aggregate verification verdict.
func PreviewWorkloadVerificationStatus(checks []PreviewWorkloadVerification) string {
	if len(checks) == 0 {
		return ""
	}
	status := PreviewVerificationVerified
	for _, check := range checks {
		switch check.Status {
		case PreviewVerificationFailed:
			return PreviewVerificationFailed
		case PreviewVerificationPending:
			if status == PreviewVerificationVerified {
				status = PreviewVerificationPending
			}
		case PreviewVerificationVerified:
		default:
			status = PreviewVerificationUnavailable
		}
	}
	return status
}

func (r PreviewVerificationRequest) MatchesDeployment(id string) bool {
	return r.DeploymentID == "" || strings.ReplaceAll(r.DeploymentID, "-", "") == strings.ReplaceAll(id, "-", "")
}

// PreviewVerificationResponse is evidence from the exact root deployment of a
// PR preview. Body data is excluded, including when a CI bearer requests it.
type PreviewVerificationResponse struct {
	RootSlug     string                          `json:"root_slug"`
	CommitSHA    string                          `json:"commit_sha"`
	DeploymentID string                          `json:"deployment_id"`
	HTTPStatus   int                             `json:"http_status"`
	Verified     bool                            `json:"verified"`
	CheckedAt    time.Time                       `json:"checked_at"`
	ReviewURL    string                          `json:"review_url,omitempty"`
	CheckedPath  string                          `json:"checked_path,omitempty"`
	Diagnostics  *PreviewVerificationDiagnostics `json:"diagnostics,omitempty"`
}

// Matches confirms that a receipt describes the selected preview release.
func (r PreviewVerificationResponse) Matches(slug, head, deploymentID string) bool {
	return r.RootSlug == slug && r.CommitSHA == head && r.DeploymentID == deploymentID &&
		ValidDeploymentResponseCheckID(deploymentID) && r.HTTPStatus >= 200 && r.HTTPStatus <= 599 &&
		r.Verified == (r.HTTPStatus < 300) && !r.CheckedAt.IsZero()
}

// ReviewOrigin returns the dashboard origin for a verified release's canonical
// link, including a link pinned to a PR head that reused the deployment.
func (r PreviewVerificationResponse) ReviewOrigin() string {
	link, err := url.Parse(r.ReviewURL)
	if err != nil || !r.Verified || link.User != nil || link.Hostname() == "" {
		return ""
	}
	plain := PreviewDeploymentReviewURL(link.Host, r.RootSlug, r.DeploymentID)
	pinned := PreviewVerificationReviewURL(link.Host, r.RootSlug, r.DeploymentID, r.CommitSHA)
	if r.ReviewURL != plain && r.ReviewURL != pinned {
		return ""
	}
	return "https://" + link.Host
}

func (c *Client) VerifyPreview(ctx context.Context, slug string, request PreviewVerificationRequest) (PreviewVerificationResponse, error) {
	var out PreviewVerificationResponse
	if err := request.Validate(); err != nil {
		return out, err
	}
	if err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, "/v1/preview/"+url.PathEscape(slug)+"/verify", request, &out); err != nil {
		return PreviewVerificationResponse{}, err
	}
	if !out.Matches(slug, request.CommitSHA, out.DeploymentID) || !request.MatchesDeployment(out.DeploymentID) {
		return PreviewVerificationResponse{}, fmt.Errorf("preview verification did not identify the requested preview, commit and deployment")
	}
	if out.ReviewURL != "" && out.ReviewOrigin() == "" {
		return PreviewVerificationResponse{}, fmt.Errorf("preview verification returned an invalid deployment review link")
	}
	return out, nil
}
