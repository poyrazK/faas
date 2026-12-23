package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
)

// PreviewURLInspection accepts a platform-managed preview URL as a selector.
type PreviewURLInspection struct {
	URL                   string   `json:"url"`
	Path                  string   `json:"path,omitempty"`
	Method                string   `json:"method,omitempty"`
	Trace                 bool     `json:"trace,omitempty"`
	AllowedWorkloadAppIDs []string `json:"allowed_workload_app_ids,omitempty"`
}

// Target treats the URL as data. The server must resolve the returned hostname
// against its configured preview domains and deployment registry.
func (r PreviewURLInspection) Target() (host, path string, err error) {
	u, err := parsePreviewInspectionURL(r.URL)
	if err != nil {
		return "", "", err
	}
	if r.Path != "" {
		if _, _, err := previewDashboardDeployment(u); err != nil {
			return "", "", err
		}
		path = r.Path
	} else {
		if strings.ContainsRune(r.URL, '#') {
			return "", "", errors.New("a preview URL without a fragment is required")
		}
		path = u.RequestURI()
		if strings.HasPrefix(path, "?") {
			path = "/" + path
		}
	}
	if err := validatePreviewInspectionRequest(path, r.Method, r.AllowedWorkloadAppIDs); err != nil {
		return "", "", err
	}
	return strings.ToLower(u.Host), path, nil
}

func parsePreviewInspectionURL(raw string) (*url.URL, error) {
	if len(raw) > DeploymentResponseCheckMaxPathBytes+512 {
		return nil, errors.New("a bounded HTTPS preview URL is required")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Host != u.Hostname() {
		return nil, errors.New("an HTTPS preview URL without credentials or a port is required")
	}
	return u, nil
}

// DashboardDeployment identifies the deployment and, when named in the link,
// its preview app. The caller must authorize access and confirm the dashboard host.
func (r PreviewURLInspection) DashboardDeployment() (slug, deploymentID string, err error) {
	u, err := parsePreviewInspectionURL(r.URL)
	if err != nil {
		return "", "", err
	}
	return previewDashboardDeployment(u)
}

// DashboardPreviewHead returns the PR head selected by a verified dashboard link.
func (r PreviewURLInspection) DashboardPreviewHead() string {
	if r.Path == "" {
		return ""
	}
	u, err := parsePreviewInspectionURL(r.URL)
	if err != nil {
		return ""
	}
	if _, _, err := previewDashboardDeployment(u); err != nil {
		return ""
	}
	return PreviewVerificationReviewHead(u.RawQuery)
}

func previewDashboardDeployment(u *url.URL) (slug, deploymentID string, err error) {
	bad := errors.New("use an exact Gregale dashboard preview deployment link with an app-relative path")
	if u.RawPath != "" || u.RawFragment != "" || u.ForceQuery {
		return "", "", bad
	}
	parts := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	switch {
	case len(parts) == 5 && parts[0] == "dashboard" && parts[1] == "apps" && parts[3] == "deployments" &&
		ValidPreviewAppSlug(parts[2]) && (u.Fragment == "" || u.Fragment == "preview-response") &&
		(u.RawQuery == "" || u.Fragment == "preview-response" && PreviewVerificationReviewHead(u.RawQuery) != ""):
		slug, deploymentID = parts[2], parts[4]
	case len(parts) == 5 && parts[0] == "dashboard" && parts[1] == "apps" && parts[3] == "deployments" &&
		ValidRepositoryPreviewSlug(parts[2]) && u.Fragment == "" && u.RawQuery == "":
		slug, deploymentID = parts[2], parts[4]
	case len(parts) == 3 && parts[0] == "dashboard" && parts[1] == "releases" && u.Fragment == "" && u.RawQuery == "":
		deploymentID = parts[2]
	default:
		return "", "", bad
	}
	if !ValidDeploymentResponseCheckID(deploymentID) {
		return "", "", bad
	}
	return slug, uuid.MustParse(deploymentID).String(), nil
}

type PreviewInspectionReplay struct {
	App          string `json:"app"`
	PRNumber     int    `json:"pr_number"`
	DeploymentID string `json:"deployment_id"`
	Method       string `json:"method"`
	Path         string `json:"path"`
	Workload     string `json:"workload"`
}

type PreviewURLInspectionResult struct {
	PreviewInspectionResult
	Recheck PreviewInspectionReplay `json:"recheck"`
}

func (c *Client) InspectPreviewURL(ctx context.Context, request PreviewURLInspection) (PreviewURLInspectionResult, error) {
	var out PreviewURLInspectionResult
	_, path, err := request.Target()
	if err != nil {
		return out, err
	}
	if err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, "/v1/previews/request", request, &out); err != nil {
		return PreviewURLInspectionResult{}, err
	}
	replay := out.Recheck
	pinned := PreviewInspection{PRNumber: replay.PRNumber, DeploymentID: replay.DeploymentID,
		Method: request.Method, Trace: request.Trace, Path: path, Workload: replay.Workload, AllowedWorkloadAppIDs: request.AllowedWorkloadAppIDs}
	if replay.PRNumber != out.PRNumber || replay.DeploymentID == "" || replay.Workload == "" || replay.Method != out.Method || replay.Path != path ||
		!out.matches(replay.App, pinned) {
		return PreviewURLInspectionResult{}, errors.New("preview URL inspection returned invalid release evidence")
	}
	if request.Path != "" {
		slug, id, _ := request.DashboardDeployment()
		workloadSlug, err := PRPreviewSlug(out.WorkloadApp, out.PRNumber)
		head := request.DashboardPreviewHead()
		if err != nil || !(PreviewVerificationRequest{DeploymentID: id}).MatchesDeployment(out.DeploymentID) ||
			slug != "" && slug != workloadSlug || head != "" && out.PRHeadSHA != head {
			return PreviewURLInspectionResult{}, errors.New("preview inspection did not match the dashboard deployment link")
		}
	}
	return out, nil
}
