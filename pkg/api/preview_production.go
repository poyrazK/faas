package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// PreviewProductionHandoff follows a recorded PR preview to the production
// release built from its GitHub-confirmed merge commit.
type PreviewProductionHandoff struct {
	ReviewURL                      string                      `json:"review_url,omitempty"`
	PreviewRetired                 bool                        `json:"preview_retired,omitempty"`
	Preview                        string                      `json:"preview"`
	AppID                          string                      `json:"app_id"`
	App                            string                      `json:"app"`
	Repository                     string                      `json:"repository"`
	PRNumber                       int                         `json:"pr_number"`
	PreviewCommitSHA               string                      `json:"preview_commit_sha"`
	PreviewDeploymentID            string                      `json:"preview_deployment_id,omitempty"`
	PreviewVerifiedAt              *time.Time                  `json:"preview_verified_at,omitempty"`
	PreviewVerificationPathMatches bool                        `json:"preview_verification_path_matches,omitempty"`
	PreviewBrowserCheckID          string                      `json:"preview_browser_check_id,omitempty"`
	ProductionBranch               string                      `json:"production_branch,omitempty"`
	MergeCommitSHA                 string                      `json:"merge_commit_sha,omitempty"`
	Status                         string                      `json:"status"`
	Summary                        string                      `json:"summary"`
	Candidate                      *PreviewProductionCandidate `json:"candidate,omitempty"`
}

type PreviewProductionCandidate struct {
	DeploymentID string           `json:"deployment_id"`
	Revision     int              `json:"revision"`
	Phase        string           `json:"phase"`
	Summary      string           `json:"summary"`
	URL          string           `json:"url"`
	Evidence     *ReleaseEvidence `json:"release_evidence,omitempty"`
}

// GetRecordedPreviewProduction checks that the handoff and preview review
// describe the same app and PR head.
func (c *Client) GetRecordedPreviewProduction(ctx context.Context, preview PreviewResourceResponse, environment *PreviewEnvironmentStatusResponse) (PreviewProductionHandoff, error) {
	if environment == nil {
		return PreviewProductionHandoff{}, fmt.Errorf("production handoff requires a recorded GitHub app-mode preview")
	}
	out, err := c.GetPreviewProduction(ctx, preview.App.Slug)
	if err != nil {
		return out, err
	}
	if !out.MatchesPreview(preview, environment) {
		return PreviewProductionHandoff{}, fmt.Errorf("production handoff does not match this preview review, retry the lookup")
	}
	return out, nil
}

func (out PreviewProductionHandoff) MatchesPreview(preview PreviewResourceResponse, environment *PreviewEnvironmentStatusResponse) bool {
	return environment != nil && out.Preview == preview.App.Slug && out.App == preview.App.PreviewOfSlug &&
		(preview.Parent == nil || out.AppID == preview.Parent.ID) &&
		out.PRNumber == environment.PRNumber && out.PreviewCommitSHA == environment.CommitSHA &&
		strings.EqualFold(out.Repository, environment.RepoFullName)
}

// ReleaseDashboardPath opens the signed-in release evidence and timeline.
func ReleaseDashboardPath(deploymentID string) string {
	return "/dashboard/releases/" + url.PathEscape(deploymentID)
}

// PreviewProductionReviewPath is the stable signed-in review page linked
// from the GitHub pull request.
func PreviewProductionReviewPath(app, id string) string {
	return "/dashboard/apps/" + url.PathEscape(app) + "/preview-production/" + url.PathEscape(id)
}

// ParsePRPreviewSlug recovers a canonical PR selector without loading the
// preview app, which may have been torn down.
func ParsePRPreviewSlug(slug string) (string, int) {
	value, _ := strings.CutPrefix(slug, "pr-")
	number, _, _ := strings.Cut(value, "-")
	pr, _ := strconv.Atoi(number)
	return PRPreviewParentSlug(slug, pr), pr
}

func (c *Client) GetPreviewProduction(ctx context.Context, slug string) (PreviewProductionHandoff, error) {
	return c.GetPreviewProductionForRepository(ctx, slug, "")
}

func (c *Client) GetPreviewProductionForRepository(ctx context.Context, slug, repository string) (PreviewProductionHandoff, error) {
	return c.getPreviewProduction(ctx, slug, repository, "")
}

func (c *Client) GetPreviewProductionForVerificationPath(ctx context.Context, slug, repository, verificationPath string) (PreviewProductionHandoff, error) {
	if !ValidPreviewReviewPath(verificationPath) {
		return PreviewProductionHandoff{}, ErrValidation("a preview verification path without a query is required")
	}
	return c.getPreviewProduction(ctx, slug, repository, verificationPath)
}

func (c *Client) getPreviewProduction(ctx context.Context, slug, repository, verificationPath string) (PreviewProductionHandoff, error) {
	var out PreviewProductionHandoff
	path := "/v1/preview/" + url.PathEscape(slug) + "/production"
	query := url.Values{}
	if repository != "" {
		query.Set("repository", repository)
	}
	if verificationPath != "" {
		query.Set("verification_path", verificationPath)
	}
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

// GetPullRequestProduction uses the app's authorized PR review to identify
// the historical candidate. It never substitutes a newer deployment.
func (c *Client) GetPullRequestProduction(ctx context.Context, app, rawURL string) (PreviewProductionHandoff, error) {
	repo, number, err := ParseGitHubPullRequestURL(rawURL)
	if err != nil {
		return PreviewProductionHandoff{}, err
	}
	slug, err := PRPreviewSlug(app, number)
	if err != nil {
		return PreviewProductionHandoff{}, err
	}
	out, err := c.GetPreviewProductionForRepository(ctx, slug, repo)
	if err != nil {
		return out, err
	}
	if out.App != app || !ValidDeploymentResponseCheckID(out.AppID) || out.PRNumber != number ||
		!strings.EqualFold(out.Repository, repo) {
		return PreviewProductionHandoff{}, fmt.Errorf("production review belongs to a different app or pull request")
	}
	if out.Status != "tracking_candidate" || out.Candidate == nil ||
		!ValidDeploymentResponseCheckID(out.Candidate.DeploymentID) || !ValidSourceConfigurationCommit(out.MergeCommitSHA) {
		problem := NewProblem(http.StatusConflict, "preview_production_candidate_unavailable",
			"Production candidate unavailable", out.Summary)
		if out.ReviewURL != "" {
			_ = problem.WithHint("Open " + out.ReviewURL + " for the current production review.")
		}
		return out, &APIError{Problem: *problem}
	}
	return out, nil
}

// CheckPullRequestPromotion checks the handoff's release evidence against the
// current review and identifies the sole predecessor.
func (out PreviewProductionHandoff) CheckPullRequestPromotion(review AppReleaseReview) (string, error) {
	if out.Candidate == nil || review.AppID != out.AppID || review.Scope != DefaultEnvScope ||
		review.EnvironmentID != "" || review.Protected || review.ConfigurationHash == "" {
		return "", ErrValidation("the pull request review must identify the exact default production scope")
	}
	if review.LatestDeploymentID != out.Candidate.DeploymentID {
		return "", ErrStalePullRequestPromotion()
	}
	if len(review.ServingDeploymentIDs) != 1 || !ValidDeploymentResponseCheckID(review.ServingDeploymentIDs[0]) ||
		review.ServingDeploymentIDs[0] == out.Candidate.DeploymentID {
		return "", &APIError{Problem: *NewProblem(http.StatusConflict, "preview_production_predecessor_unavailable",
			"Production is not ready for guarded promotion", "The review requires a single serving predecessor.")}
	}
	predecessor := review.ServingDeploymentIDs[0]
	var action *ReleaseNextAction
	if out.Candidate.Evidence != nil {
		action = out.Candidate.Evidence.NextAction
	}
	if action == nil || action.Kind != ReleaseActionReviewPromotion ||
		action.TargetDeploymentID != out.Candidate.DeploymentID || action.ExpectedCurrentDeploymentID != predecessor {
		detail, hint := out.Candidate.Summary, out.ReviewURL
		if action != nil {
			detail = action.Message
			if action.URL != "" {
				hint = action.URL
			}
		}
		return "", &APIError{Problem: *NewProblem(http.StatusConflict, "preview_production_checks_pending",
			"Production promotion is blocked", detail).WithHint(hint)}
	}
	return predecessor, nil
}

func ErrStalePullRequestPromotion() *APIError {
	return &APIError{Problem: *NewProblem(http.StatusConflict, CodeReleaseReviewChanged, "Pull request promotion is stale",
		"Production configuration, the serving release, or the latest staged candidate changed. Reopen the production review.")}
}
