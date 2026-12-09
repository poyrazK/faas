package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode"
)

// PreviewInspection selects the current ready PR preview or a retained exact deployment.
type PreviewInspection struct {
	PRNumber     int    `json:"pr_number,omitempty"`
	DeploymentID string `json:"deployment_id,omitempty"`
	Method       string `json:"method,omitempty"`
	Path         string `json:"path"`
	Trace        bool   `json:"trace,omitempty"`
	Workload     string `json:"workload,omitempty"`
	// AllowedWorkloadAppIDs further narrows an already authenticated request,
	// for clients enforcing their own application consent.
	AllowedWorkloadAppIDs []string `json:"allowed_workload_app_ids,omitempty"`
}

func (r PreviewInspection) Validate() error {
	if r.PRNumber < 0 || (r.PRNumber == 0 && r.DeploymentID == "") ||
		(r.DeploymentID != "" && !ValidDeploymentResponseCheckID(r.DeploymentID)) {
		return errors.New("supply a positive PR number or exact preview deployment UUID")
	}
	if r.Workload != "" && !validPreviewInspectionWorkload(r.Workload) {
		return errors.New("workload must be a bounded recorded workload name")
	}
	return validatePreviewInspectionRequest(r.Path, r.Method, r.AllowedWorkloadAppIDs)
}

func validatePreviewInspectionRequest(path, method string, ids []string) error {
	for _, id := range ids {
		if !ValidDeploymentResponseCheckID(id) {
			return errors.New("workload consent must contain application UUIDs")
		}
	}
	if !ValidPreviewInspectionMethod(method) {
		return errors.New("preview inspection accepts GET or HEAD")
	}
	if !ValidDeploymentResponseCheckPath(path) {
		return errors.New("path must be a bounded app-relative request path")
	}
	return nil
}

func validPreviewInspectionWorkload(name string) bool {
	return name != "" && len(name) <= 256 && strings.TrimSpace(name) == name && strings.IndexFunc(name, unicode.IsControl) < 0
}

func ValidPreviewInspectionMethod(method string) bool {
	return method == "" || method == http.MethodGet || method == http.MethodHead
}

func (r PreviewInspection) HTTPMethod() string {
	if r.Method == "" {
		return http.MethodGet
	}
	return r.Method
}

type PreviewInspectionResult struct {
	PreviewRequestResult
	Trace         *PreviewRequestTrace `json:"trace,omitempty"`
	PRNumber      int                  `json:"pr_number"`
	Method        string               `json:"method"`
	PRHeadSHA     string               `json:"pr_head_sha,omitempty"`
	Workload      string               `json:"workload,omitempty"`
	WorkloadApp   string               `json:"workload_app,omitempty"`
	WorkloadAppID string               `json:"workload_app_id,omitempty"`
}

func (c *Client) InspectPreview(ctx context.Context, app string, request PreviewInspection) (PreviewInspectionResult, error) {
	var out PreviewInspectionResult
	if !ValidAppSlug(app) || IsPreviewAppSlug(app) {
		return out, errors.New("a production parent app slug is required")
	}
	if err := request.Validate(); err != nil {
		return out, err
	}
	path := "/v1/apps/" + url.PathEscape(app) + "/preview-request"
	if err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, path, request, &out); err != nil {
		return PreviewInspectionResult{}, err
	}
	if !out.matches(app, request) {
		return PreviewInspectionResult{}, errors.New("preview inspection returned invalid release identity or response evidence")
	}
	return out, nil
}

func (r PreviewInspectionResult) matches(app string, request PreviewInspection) bool {
	root, err := PRPreviewSlug(app, r.PRNumber)
	return err == nil && r.RootSlug == root &&
		(request.PRNumber == 0 || request.PRNumber == r.PRNumber) &&
		(request.DeploymentID == "" || (PreviewVerificationRequest{DeploymentID: request.DeploymentID}).MatchesDeployment(r.DeploymentID)) &&
		ValidDeploymentResponseCheckID(r.DeploymentID) && ValidSourceConfigurationCommit(r.CommitSHA) &&
		r.matchesWorkload(app, request) && r.matchesTrace(app, request.Trace) && r.Path == request.Path && r.Method == request.HTTPMethod() &&
		r.HTTPStatus >= 200 && r.HTTPStatus <= 599 && len(r.Body) <= DeploymentResponseCheckMaxBodyBytes &&
		(r.Method != http.MethodHead || r.Body == "" && !r.BodyTruncated)
}

func (r PreviewInspectionResult) matchesWorkload(app string, request PreviewInspection) bool {
	// Older servers return only the root deployment and its commit.
	if r.PRHeadSHA == "" && r.Workload == "" && r.WorkloadApp == "" && r.WorkloadAppID == "" {
		return request.Workload == "" && len(request.AllowedWorkloadAppIDs) == 0
	}
	return ValidSourceConfigurationCommit(r.PRHeadSHA) && validPreviewInspectionWorkload(r.Workload) &&
		ValidAppSlug(r.WorkloadApp) && !IsPreviewAppSlug(r.WorkloadApp) && ValidDeploymentResponseCheckID(r.WorkloadAppID) &&
		(request.Workload == "" && r.WorkloadApp == app || request.Workload != "" && request.Workload == r.Workload) &&
		(len(request.AllowedWorkloadAppIDs) == 0 || slices.Contains(request.AllowedWorkloadAppIDs, r.WorkloadAppID))
}
