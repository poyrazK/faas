package apihostingreceipt

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewaccess"
)

// StagedBrowserCheckExpired is an observed status for an unfinished check
// whose browser access window has elapsed.
const StagedBrowserCheckExpired = "expired"

// StagedResponse is the redacted, deployment-pinned evidence for a release
// deliberately held at zero production traffic.
type StagedResponse struct {
	Path                    string                   `json:"path"`
	PredecessorDeploymentID string                   `json:"predecessor_deployment_id"`
	Status                  string                   `json:"status"`
	HTTPStatus              int                      `json:"http_status,omitempty"`
	GitHubCheckRequired     bool                     `json:"github_check_required,omitempty"`
	BrowserCheckRequired    bool                     `json:"browser_check_required,omitempty"`
	BrowserCheck            *api.PreviewBrowserCheck `json:"browser_check,omitempty"`
	BrowserRunURL           string                   `json:"browser_run_url,omitempty"`
}

func StagedDeploymentResponse(d api.DeploymentResponse) *StagedResponse {
	var stages struct {
		Path         string                   `json:"staged_response_path"`
		Predecessor  string                   `json:"staged_predecessor_deployment_id"`
		GitHubCheck  json.RawMessage          `json:"staged_github_check"`
		BrowserSpec  string                   `json:"staged_browser_check_spec"`
		BrowserCheck *api.PreviewBrowserCheck `json:"staged_browser_check"`
	}
	if json.Unmarshal(d.StageState, &stages) != nil || !api.ValidDeploymentResponseCheckPath(stages.Path) ||
		!api.ValidDeploymentResponseCheckID(stages.Predecessor) || !api.ValidDeploymentResponseCheckID(d.ID) {
		return nil
	}
	evidence := &StagedResponse{Path: stages.Path, PredecessorDeploymentID: stages.Predecessor, Status: "pending",
		BrowserCheckRequired: stages.BrowserSpec != "", GitHubCheckRequired: len(stages.GitHubCheck) > 0 && string(stages.GitHubCheck) != "null"}
	if check := stages.BrowserCheck; evidence.BrowserCheckRequired && check != nil && check.CommitSHA == d.CommitSHA && check.DeploymentID == d.ID {
		evidence.BrowserCheck = check
		if repo, ok := strings.CutPrefix(d.SourceURL, "github://"); ok {
			repo, _, _ = strings.Cut(repo, "@")
			evidence.BrowserRunURL = check.WorkflowURL(repo)
		}
	}
	if d.Status == "failed" || d.Status == "cancelled" || d.Status == "superseded" {
		evidence.Status = "unavailable"
	}
	receipt, err := Decode(d.APIHostingReceipt)
	if err != nil || receipt.AppID != d.AppID || receipt.DeploymentID != d.ID ||
		receipt.Smoke.DeploymentID != d.ID || receipt.Smoke.Path != stages.Path ||
		receipt.Smoke.Verification != VerificationHTTPHealth || receipt.Smoke.Authentication != AuthenticationPlatformChallenge ||
		receipt.Smoke.StatusCode < 200 || receipt.Smoke.StatusCode > 599 {
		return evidence
	}
	evidence.HTTPStatus = receipt.Smoke.StatusCode
	switch {
	case evidence.HTTPStatus >= 300:
		evidence.Status = "failed"
	case receipt.Smoke.Status == SmokeVerified && (d.Status == "live" || d.Status == "superseded"):
		evidence.Status = "verified"
	}
	return evidence
}

// BrowserCheckStatus observes the grant deadline without altering the saved result.
func (s StagedResponse) BrowserCheckStatus() string {
	if s.BrowserCheck == nil {
		return "pending"
	}
	check := s.BrowserCheck
	if check.Outcome == api.PreviewBrowserCheckRunning && !check.UpdatedAt.IsZero() &&
		!check.UpdatedAt.Add(previewaccess.BrowserCheckGrantTTL).After(time.Now()) {
		return StagedBrowserCheckExpired
	}
	return check.Outcome
}

func (s StagedResponse) BrowserCheckDetail() string {
	var firstFailure string
	if s.BrowserCheck != nil {
		firstFailure = s.BrowserCheck.FirstFailure
	}
	return StagedBrowserCheckDetail(s.BrowserCheckStatus(), firstFailure, s.BrowserRunURL)
}

// StagedBrowserCheckDetail describes an observed check and its GitHub Actions run.
func StagedBrowserCheckDetail(status, firstFailure, runURL string) string {
	message := "Required browser check " + status + "."
	if status == StagedBrowserCheckExpired {
		message = "The required browser check expired before reporting a result. Rerun the GitHub Actions job for this deployment."
	} else if api.ValidPreviewBrowserCheckTitle(firstFailure) {
		message += " First failure: " + firstFailure + "."
	}
	if runURL != "" {
		message += " GitHub Actions run: " + runURL
	}
	return message
}
