package api

import (
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"
)

const (
	PreviewBrowserCheckRunning = "running"
	PreviewBrowserCheckPassed  = "passed"
	PreviewBrowserCheckFailed  = "failed"
)

var githubActionsRunNumber = regexp.MustCompile(`^[1-9][0-9]{0,18}$`)
var browserCheckSpec = regexp.MustCompile(`^[a-zA-Z0-9_.-]+(/[a-zA-Z0-9_.-]+)*\.(spec|test)\.(js|ts|mjs|cjs|mts|cts)$`)
var browserCheckTitle = regexp.MustCompile(`^[[:alnum:]][[:alnum:] ._:/()-]{0,119}$`)
var browserSpecDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

func ValidBrowserSpecDigest(value string) bool {
	return browserSpecDigest.MatchString(value)
}

type PreviewBrowserCheckRequest struct {
	DeploymentID       string   `json:"deployment_id"`
	GitHubDeploymentID int64    `json:"github_deployment_id"`
	CheckID            string   `json:"check_id,omitempty"`
	Environment        bool     `json:"environment,omitempty"`
	ObservedWorkloads  []string `json:"observed_workloads,omitempty"`
	PRNumber           int      `json:"pr_number,omitempty"`
	Spec               string   `json:"spec,omitempty"`
	SpecSHA256         string   `json:"spec_sha256,omitempty"`
	Outcome            string   `json:"outcome,omitempty"`
	ObservedDeployment string   `json:"observed_deployment_id,omitempty"`
	FirstFailure       string   `json:"first_failure,omitempty"`
}

// PreviewBrowserWorkload identifies a deployment selected for a browser check.
type PreviewBrowserWorkload struct {
	Workload     string `json:"workload"`
	ParentApp    string `json:"parent_app"`
	Preview      string `json:"preview"`
	DeploymentID string `json:"deployment_id"`
	CommitSHA    string `json:"commit_sha"`
}

type PreviewBrowserAccess struct {
	PreviewBrowserWorkload
	AccessURL string `json:"access_url"`
	ProbePath string `json:"probe_path,omitempty"`
}

type PreviewBrowserCheck struct {
	FailedRequest      *PreviewBrowserRequestFailure `json:"failed_request,omitempty"`
	ID                 string                        `json:"id,omitempty"`
	Repository         string                        `json:"repository,omitempty"`
	Spec               string                        `json:"spec,omitempty"`
	SpecSHA256         string                        `json:"spec_sha256,omitempty"`
	Workloads          []PreviewBrowserWorkload      `json:"workloads,omitempty"`
	ObservedWorkloads  []string                      `json:"observed_workloads,omitempty"`
	RunAttempt         int64                         `json:"run_attempt,omitempty"`
	CommitSHA          string                        `json:"commit_sha"`
	DeploymentID       string                        `json:"deployment_id"`
	Outcome            string                        `json:"outcome"`
	ObservedDeployment string                        `json:"observed_deployment_id,omitempty"`
	WorkflowRunID      string                        `json:"workflow_run_id"`
	FirstFailure       string                        `json:"first_failure,omitempty"`
	UpdatedAt          time.Time                     `json:"updated_at"`
}

type PreviewBrowserCheckGrant struct {
	Check          PreviewBrowserCheck    `json:"check"`
	AccessURL      string                 `json:"access_url,omitempty"`
	ProbePath      string                 `json:"probe_path,omitempty"`
	WorkloadAccess []PreviewBrowserAccess `json:"workload_access,omitempty"`
}

func ValidGitHubActionsRunNumber(value string) bool {
	return githubActionsRunNumber.MatchString(value)
}

func ValidPreviewBrowserCheckTitle(value string) bool {
	return browserCheckTitle.MatchString(value)
}

func (c PreviewBrowserCheck) WorkflowURL(repository string) string {
	if !ValidGitHubActionsRunNumber(c.WorkflowRunID) || !ValidAgentRepository(repository) {
		return ""
	}
	return "https://github.com/" + repository + "/actions/runs/" + c.WorkflowRunID
}

// ValidBrowserCheckSpec accepts one repository-relative Playwright spec.
func ValidBrowserCheckSpec(spec string) bool {
	return len(spec) <= 240 && browserCheckSpec.MatchString(spec) &&
		path.Clean(spec) == spec && !strings.HasPrefix(spec, "../")
}

func (c *PreviewBrowserCheck) PassedFor(commit, deployment string) bool {
	return c != nil && c.Outcome == PreviewBrowserCheckPassed && c.CommitSHA == commit &&
		c.DeploymentID == deployment && c.ObservedDeployment == deployment
}

// PreviewBrowserRequestFailure points to the first failed GET observed under
// the browser run's grant. The protected request journal contains the logs.
type PreviewBrowserRequestFailure struct {
	Workload       string                  `json:"workload"`
	WorkloadApp    string                  `json:"workload_app"`
	DeploymentID   string                  `json:"deployment_id"`
	HTTPStatus     int                     `json:"http_status"`
	Lookup         PreviewRequestURLLookup `json:"lookup"`
	DiagnosticsURL string                  `json:"diagnostics_url,omitempty"`
}

// FailureDiagnosticsURL links to the signed-in view from the root release.
// A root deployment can be reused by several runs, so the check ID is needed.
func (c PreviewBrowserCheck) FailureDiagnosticsURL(host, root string) string {
	if c.Outcome != PreviewBrowserCheckFailed || c.FailedRequest == nil || !ValidDeploymentResponseCheckID(c.ID) {
		return ""
	}
	for _, workload := range c.Workloads {
		if workload.Preview != root {
			continue
		}
		link, err := url.Parse(PreviewDeploymentReviewURL(host, root, workload.DeploymentID))
		if err != nil || link.Host == "" {
			return ""
		}
		link.RawQuery = url.Values{"diagnose_browser": {c.ID}}.Encode()
		link.Fragment = "preview-diagnostics"
		return link.String()
	}
	return ""
}
