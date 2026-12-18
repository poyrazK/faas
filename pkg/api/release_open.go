package api

import (
	"context"
	"net/http"
	"net/url"
)

const ReleaseRebuildChoiceLimit = 20

// ReleaseRebuildChoice identifies a saved rebuild without selecting it.
type ReleaseRebuildChoice struct {
	App                  string `json:"app"`
	AppID                string `json:"app_id"`
	OriginalDeploymentID string `json:"original_deployment_id"`
	RebuildID            string `json:"rebuild_id"`
	DeploymentID         string `json:"deployment_id,omitempty"`
	BuildID              string `json:"build_id,omitempty"`
	BuildStatus          string `json:"build_status,omitempty"`
	CommitSHA            string `json:"commit_sha"`
	CacheMode            string `json:"cache_mode"`
	Status               string `json:"status"`
}

type ReleaseRebuildLookup struct {
	SourceURL string                 `json:"source_url"`
	Choices   []ReleaseRebuildChoice `json:"choices"`
	More      bool                   `json:"more,omitempty"`
	Preview   *ReleasePreview        `json:"preview,omitempty"`
}

type PreviewReleaseReadiness string

const (
	PreviewReadinessPending    PreviewReleaseReadiness = "pending"
	PreviewReadinessReady      PreviewReleaseReadiness = "ready"
	PreviewReadinessFailed     PreviewReleaseReadiness = "failed"
	PreviewReadinessSuperseded PreviewReleaseReadiness = "superseded"
)

type ReleasePreview struct {
	ParentApp      string                       `json:"parent_app"`
	ParentAppID    string                       `json:"parent_app_id"`
	PreviewApp     string                       `json:"preview_app"`
	PreviewAppID   string                       `json:"preview_app_id"`
	PRNumber       int                          `json:"pr_number"`
	DeploymentID   string                       `json:"deployment_id"`
	CommitSHA      string                       `json:"commit_sha"`
	PRHeadSHA      string                       `json:"pr_head_sha,omitempty"`
	Status         string                       `json:"status"`
	Readiness      PreviewReleaseReadiness      `json:"readiness,omitempty"`
	BuildID        string                       `json:"build_id,omitempty"`
	BuildStatus    string                       `json:"build_status,omitempty"`
	BuildLogPage   *PreviewBuildLogPage         `json:"build_log_page,omitempty"`
	BuildLogs      *ReleasePreviewBuildLogs     `json:"build_logs,omitempty"`
	Verification   *PreviewVerificationResponse `json:"verification,omitempty"`
	FailureRequest *PreviewRequestLookup        `json:"failure_request,omitempty"`
}

type ReleasePreviewBuildLogs struct {
	Lines     []string `json:"lines"`
	Truncated bool     `json:"truncated"`
}

// SelectedHead is the PR revision being followed. CommitSHA remains the
// immutable source revision of the selected deployment and its build logs.
func (p ReleasePreview) SelectedHead() string {
	if p.PRHeadSHA != "" {
		return p.PRHeadSHA
	}
	return p.CommitSHA
}

func (p ReleasePreview) Terminal() bool {
	switch p.Status {
	case "live":
		return p.Readiness == PreviewReadinessReady || p.Readiness == PreviewReadinessFailed || p.Readiness == PreviewReadinessSuperseded
	case "failed", "superseded", "cancelled", "deleted":
		return true
	}
	return false
}

func (p ReleasePreview) Succeeded() bool {
	return p.Status == "live" && p.Readiness == PreviewReadinessReady && (p.Verification == nil || p.Verification.Verified)
}

func (p ReleasePreview) validReadiness() bool {
	switch p.Readiness {
	case "": // Compatible with snapshots from older servers.
		return true
	case PreviewReadinessPending, PreviewReadinessReady, PreviewReadinessFailed, PreviewReadinessSuperseded:
		return p.Status == "live"
	default:
		return false
	}
}

// Matches identifies the same exact preview when reopening a link.
func (p ReleasePreview) Matches(other ReleasePreview) bool {
	return p.ParentApp == other.ParentApp && p.ParentAppID == other.ParentAppID &&
		p.PreviewApp == other.PreviewApp && p.PreviewAppID == other.PreviewAppID &&
		p.PRNumber == other.PRNumber && p.DeploymentID == other.DeploymentID && p.CommitSHA == other.CommitSHA && p.SelectedHead() == other.SelectedHead()
}

func (p ReleasePreview) Valid() bool {
	return validReleasePreviewApp(p.ParentApp, p.PreviewApp, p.PRNumber) && (p.PRNumber != 0 || p.PRHeadSHA == "") && ValidDeploymentResponseCheckID(p.ParentAppID) &&
		ValidDeploymentResponseCheckID(p.PreviewAppID) && ValidDeploymentResponseCheckID(p.DeploymentID) &&
		ValidSourceConfigurationCommit(p.CommitSHA) && ValidSourceConfigurationCommit(p.SelectedHead()) && p.Status != "" && p.validReadiness() &&
		(p.BuildID == "" || ValidDeploymentResponseCheckID(p.BuildID)) &&
		(p.BuildLogs == nil || p.BuildID != "") &&
		(p.Verification == nil || p.Verification.Matches(p.PreviewApp, p.SelectedHead(), p.DeploymentID)) &&
		(p.FailureRequest == nil || p.FailureRequest.Validate() == nil && p.Verification != nil && !p.Verification.Verified &&
			p.FailureRequest.App == p.ParentApp && p.FailureRequest.WorkloadApp == p.ParentApp && p.FailureRequest.DeploymentID == p.DeploymentID)
}

func validReleasePreviewApp(parent, preview string, pr int) bool {
	if pr == 0 {
		return ValidAppSlug(parent) && ValidRepositoryPreviewSlug(preview) && parent != preview
	}
	slug, err := PRPreviewSlug(parent, pr)
	return err == nil && slug == preview
}

// ResolveReleaseRebuild reads an exact dashboard preview or finds saved
// rebuilds. App IDs can narrow the result to an existing connection grant.
func (c *Client) ResolveReleaseRebuild(ctx context.Context, link, rebuildID string, appIDs []string) (ReleaseRebuildLookup, error) {
	return c.ResolveReleaseRebuildWithBuildLogs(ctx, link, rebuildID, appIDs, PreviewBuildLogCursor{})
}

// ResolveReleaseRebuildWithBuildLogs reads a forward log page on an exact preview link.
func (c *Client) ResolveReleaseRebuildWithBuildLogs(ctx context.Context, link, rebuildID string, appIDs []string, logs PreviewBuildLogCursor) (ReleaseRebuildLookup, error) {
	var out ReleaseRebuildLookup
	if logs != (PreviewBuildLogCursor{}) && !logs.Valid() {
		return out, ErrValidation("provide an exact build ID and a nonnegative after_seq")
	}
	q := url.Values{"url": {link}}
	logs.addQuery(q)
	if rebuildID != "" {
		q.Set("rebuild_id", rebuildID)
	}
	if len(appIDs) != 0 {
		q["app_id"] = appIDs
	}
	err := c.doWithoutIdempotencyKey(ctx, http.MethodGet, "/v1/releases/rebuild-lookup?"+q.Encode(), nil, &out)
	return out, err
}
