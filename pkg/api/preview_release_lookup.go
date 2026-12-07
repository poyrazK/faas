package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
)

const (
	PreviewReleaseWaiting  = "waiting_for_preview"
	PreviewReleaseChoose   = "choose_preview"
	PreviewReleaseFound    = "preview_release"
	PreviewReleaseNotFound = "not_found"
	PreviewReleaseLimit    = 20
)

type PreviewReleaseSelector struct {
	Repository   string `json:"repo,omitempty"`
	CommitSHA    string `json:"commit_sha,omitempty"`
	App          string `json:"app,omitempty"`
	DeploymentID string `json:"deployment_id,omitempty"`
}

// NormalizePreviewReleaseRepository accepts a repository slug or a GitHub URL.
// The URL is parsed only as an identifier and is never fetched.
func NormalizePreviewReleaseRepository(raw string) string {
	if ValidAgentRepository(raw) {
		return strings.ToLower(raw)
	}
	if len(raw) > 1024 {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, "github.com") ||
		u.User != nil || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return ""
	}
	repo := strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(u.Path, "/"), "/"), ".git")
	if !ValidAgentRepository(repo) {
		return ""
	}
	return strings.ToLower(repo)
}

func (q PreviewReleaseSelector) Valid() bool {
	return NormalizePreviewReleaseRepository(q.Repository) != "" && ValidSourceConfigurationCommit(q.CommitSHA) &&
		(q.App == "" || ValidAppSlug(q.App)) && (q.DeploymentID == "" || ValidDeploymentResponseCheckID(q.DeploymentID))
}

// MatchesDeploymentID checks an optional exact selector by UUID value.
func (q PreviewReleaseSelector) MatchesDeploymentID(id string) bool {
	if q.DeploymentID == "" || q.DeploymentID == id {
		return true
	}
	want, err := uuid.Parse(q.DeploymentID)
	if err != nil || want == uuid.Nil {
		return false
	}
	got, err := uuid.Parse(id)
	return err == nil && got == want
}

type PreviewReleaseChoice struct {
	App          string `json:"app"`
	AppID        string `json:"app_id"`
	PreviewApp   string `json:"preview_app"`
	PRNumber     int    `json:"pr_number"`
	DeploymentID string `json:"deployment_id"`
	Status       string `json:"status"`
}

type PreviewReleaseLookup struct {
	Status     string                 `json:"status"`
	Repository string                 `json:"repo"`
	CommitSHA  string                 `json:"commit_sha"`
	Preview    *ReleasePreview        `json:"preview,omitempty"`
	Choices    []PreviewReleaseChoice `json:"preview_choices,omitempty"`
	More       bool                   `json:"more,omitempty"`
	SourceURL  string                 `json:"source_url,omitempty"`
}

func (r PreviewReleaseLookup) Matches(q PreviewReleaseSelector) bool {
	if r.Repository != NormalizePreviewReleaseRepository(q.Repository) || r.CommitSHA != q.CommitSHA {
		return false
	}
	if r.Status == PreviewReleaseFound {
		p := r.Preview
		if p == nil || !p.Valid() || p.SelectedHead() != q.CommitSHA || q.App != "" && p.ParentApp != q.App ||
			!q.MatchesDeploymentID(p.DeploymentID) || len(r.Choices) != 0 || r.More {
			return false
		}
		link, err := parsePreviewInspectionURL(r.SourceURL)
		if err != nil {
			return false
		}
		slug, id, err := previewDashboardDeployment(link)
		deployment := PreviewReleaseSelector{DeploymentID: p.DeploymentID}
		return err == nil && slug == p.PreviewApp && deployment.MatchesDeploymentID(id) &&
			(link.RawQuery == "" || PreviewVerificationReviewHead(link.RawQuery) == p.PRHeadSHA)
	}
	if r.Preview != nil || r.SourceURL != "" || len(r.Choices) > PreviewReleaseLimit {
		return false
	}
	if r.Status != PreviewReleaseChoose {
		return !r.More && len(r.Choices) == 0 &&
			(r.Status == PreviewReleaseWaiting && q.DeploymentID == "" || r.Status == PreviewReleaseNotFound && q.DeploymentID != "")
	}
	if q.DeploymentID != "" || len(r.Choices) < 2 && !r.More {
		return false
	}
	seen := make(map[string]bool, len(r.Choices))
	for _, choice := range r.Choices {
		slug, err := PRPreviewSlug(choice.App, choice.PRNumber)
		if err != nil || choice.PreviewApp != slug || !ValidDeploymentResponseCheckID(choice.AppID) ||
			!ValidDeploymentResponseCheckID(choice.DeploymentID) || choice.Status == "" ||
			q.App != "" && q.App != choice.App || seen[choice.DeploymentID] {
			return false
		}
		seen[choice.DeploymentID] = true
	}
	return true
}

func (c *Client) ResolvePreviewRelease(ctx context.Context, q PreviewReleaseSelector, appIDs []string) (PreviewReleaseLookup, error) {
	return c.ResolvePreviewReleaseWithBuildLogs(ctx, q, appIDs, PreviewBuildLogCursor{})
}

// ResolvePreviewReleaseWithBuildLogs reads an exact preview and a forward log page.
func (c *Client) ResolvePreviewReleaseWithBuildLogs(ctx context.Context, q PreviewReleaseSelector, appIDs []string, logs PreviewBuildLogCursor) (PreviewReleaseLookup, error) {
	var out PreviewReleaseLookup
	if logs != (PreviewBuildLogCursor{}) && (q.DeploymentID == "" || !logs.Valid()) {
		return out, ErrValidation("provide exact deployment and build IDs and a nonnegative after_seq")
	}
	if !q.Valid() {
		return out, errors.New("provide a GitHub repository and full commit SHA, with optional app and deployment ID")
	}
	values := url.Values{"repo": {NormalizePreviewReleaseRepository(q.Repository)}, "commit_sha": {q.CommitSHA}}
	logs.addQuery(values)
	if q.App != "" {
		values.Set("app", q.App)
	}
	if q.DeploymentID != "" {
		values.Set("deployment_id", q.DeploymentID)
	}
	if len(appIDs) != 0 {
		values["app_id"] = appIDs
	}
	err := c.doWithoutIdempotencyKey(ctx, http.MethodGet, "/v1/releases/rebuild-lookup?"+values.Encode(), nil, &out)
	return out, err
}
