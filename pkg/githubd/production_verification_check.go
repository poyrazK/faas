package githubd

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// WriteProductionVerificationCheck publishes an exact release separately
// from the commit's existing build and deployment checks.
func (c *ChecksAPI) WriteProductionVerificationCheck(ctx context.Context, update state.GitHubProductionCheck, runs CheckRunStore) error {
	if runs == nil || c.Tokens == nil || c.AppID <= 0 || update.InstallationID <= 0 {
		return fmt.Errorf("githubd: production verification check identity is not configured")
	}
	name := fmt.Sprintf("gregale / %s / production r%d", update.AppSlug, update.Revision)
	summary := update.Message
	if path := update.ComparisonPath; path != "" {
		// Comparison paths are app-defined. Render their characters as text in
		// the check's Markdown summary, including potential mentions or links.
		escaped := strings.NewReplacer("&", "&amp;", "@", "&#64;", "<", "&lt;", ">", "&gt;",
			"[", "\\[", "]", "\\]", "`", "\\`", "*", "\\*", "_", "\\_").Replace(path)
		summary = strings.ReplaceAll(summary, path, escaped)
	}

	payload := checkRunRequest{
		Name: name, HeadSHA: update.CommitSHA, Status: "in_progress",
		DetailsURL: DashboardDeploymentURL(update.AppSlug, update.DeploymentID),
		Output:     &checkRunOutput{Title: "Production verification in progress", Summary: summary},
		ExternalID: update.Key(),
	}
	if update.ComparisonPath != "" && api.ValidDeploymentResponseCheckID(update.DeploymentID) {
		payload.DetailsURL = "https://" + PlatformDomain() + api.ReleaseDashboardPath(update.DeploymentID)
	}
	if update.InvestigationPath != "" && update.InvestigationPath == api.ProductionRolloutAttemptPath(update.AppSlug, update.AttemptID) {
		payload.DetailsURL = "https://" + PlatformDomain() + update.InvestigationPath
		payload.Output.Summary += "\n\n[Open rollout investigation and repair](" + payload.DetailsURL + ")"
	}
	switch update.Status {
	case api.ReleaseGitHubCheckVerified:
		payload.Status, payload.Conclusion, payload.Output.Title = statusCompleted, "success", "Production response verified"
	case api.ReleaseGitHubCheckAborted:
		payload.Status, payload.Conclusion, payload.Output.Title = statusCompleted, "failure", "Production canary aborted"
	case api.ReleaseGitHubCheckFailed:
		payload.Status, payload.Conclusion, payload.Output.Title = statusCompleted, "failure", "Production verification failed"
	case api.ReleaseGitHubCheckSuperseded:
		payload.Status, payload.Conclusion, payload.Output.Title = statusCompleted, "neutral", "Production release superseded"
	}
	token, err := c.Tokens.Token(ctx, update.InstallationID)
	if err != nil {
		return fmt.Errorf("githubd: get production verification installation token: %w", err)
	}
	return c.upsertCheckRun(ctx, token, update.Repository, update.CommitSHA, update.Key(), payload, runs, true)
}

// Recover a create that GitHub accepted before the process stored its ID.
// The provider's app ID and Gregale deployment key both have to match.
func (c *ChecksAPI) recoverProductionCheckID(ctx context.Context, token, repo string, payload checkRunRequest) (int64, error) {
	query := url.Values{
		"check_name": {payload.Name}, "filter": {"all"}, "per_page": {"100"},
		"app_id": {strconv.FormatInt(c.AppID, 10)},
	}
	endpoint := fmt.Sprintf("%s/repos/%s/commits/%s/check-runs?%s", GitHubAPI, repo, payload.HeadSHA, query.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, err
	}
	setCheckRunHeaders(req, token)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, fmt.Errorf("githubd: recover production check-run: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("githubd: recover production check-run: status=%d", resp.StatusCode)
	}
	var out struct {
		TotalCount int `json:"total_count"`
		Runs       []struct {
			ID         int64  `json:"id"`
			HeadSHA    string `json:"head_sha"`
			ExternalID string `json:"external_id"`
			App        struct {
				ID int64 `json:"id"`
			} `json:"app"`
		} `json:"check_runs"`
	}
	if err := decodeGitHubJSON(resp.Body, &out); err != nil {
		return 0, fmt.Errorf("githubd: decode production check-run list: %w", err)
	}
	for _, run := range out.Runs {
		if run.ID > 0 && run.App.ID == c.AppID && run.ExternalID == payload.ExternalID && run.HeadSHA == payload.HeadSHA {
			return run.ID, nil
		}
	}
	if out.Runs == nil || out.TotalCount > len(out.Runs) {
		return 0, fmt.Errorf("githubd: incomplete production check-run list")
	}
	return 0, nil
}
