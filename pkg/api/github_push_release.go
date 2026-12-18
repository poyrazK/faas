package api

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

type GitHubPushRelease struct {
	App                      string                        `json:"app"`
	AppID                    string                        `json:"app_id"`
	Repository               string                        `json:"repository"`
	CommitSHA                string                        `json:"commit_sha"`
	Branch                   string                        `json:"branch"`
	Status                   string                        `json:"status"`
	Terminal                 bool                          `json:"terminal"`
	Message                  string                        `json:"message"`
	DeliveryStatus           string                        `json:"delivery_status,omitempty"`
	SkipReason               string                        `json:"skip_reason,omitempty"`
	DeploymentID             string                        `json:"deployment_id,omitempty"`
	DeploymentStatus         string                        `json:"deployment_status,omitempty"`
	BuildID                  string                        `json:"build_id,omitempty"`
	BuildStatus              string                        `json:"build_status,omitempty"`
	DeploymentIDs            []string                      `json:"deployment_ids,omitempty"`
	HTTPCheck                *GitHubPushReleaseCheck       `json:"http_check,omitempty"`
	CurrentProduction        *GitHubPushProduction         `json:"current_production,omitempty"`
	ProductionCheckAvailable bool                          `json:"production_check_available,omitempty"`
	ProductionProof          *PromotionServingVerification `json:"production_proof,omitempty"`
	ActionsRun               *GitHubPushActionsRun         `json:"actions_run,omitempty"`
	CIRun                    *GitHubPushActionsRun         `json:"ci_run,omitempty"`
}

// GitHubPushProduction identifies the release assigned all production traffic.
type GitHubPushProduction struct {
	DeploymentID string `json:"deployment_id"`
	CommitSHA    string `json:"commit_sha,omitempty"`
}

type GitHubPushReleaseCheck struct {
	DeploymentID string `json:"deployment_id"`
	Path         string `json:"path"`
	HTTPStatus   int    `json:"http_status"`
}

// GitHubPushActionsRun identifies one attempt of the bound push workflow.
type GitHubPushActionsRun struct {
	ID         string                `json:"id"`
	Attempt    string                `json:"attempt"`
	Status     string                `json:"status"`
	Workflow   string                `json:"workflow,omitempty"`
	Conclusion string                `json:"conclusion,omitempty"`
	URL        string                `json:"url"`
	Failure    *GitHubPushRunFailure `json:"failure,omitempty"`
}

const GitHubCIDeployRunNamePrefix = "Gregale CI deploy "

// GitHubPushRunSelection optionally pins both workflow attempts of a CI-gated push.
type GitHubPushRunSelection struct {
	RunID, RunAttempt             string
	DeployRunID, DeployRunAttempt string
}

func (s GitHubPushRunSelection) Valid() bool {
	return ValidGitHubPushRunSelection(s.RunID, s.RunAttempt) &&
		ValidGitHubPushRunSelection(s.DeployRunID, s.DeployRunAttempt) &&
		(s.DeployRunID == "" || s.RunID != "")
}

func (s GitHubPushRunSelection) Matches(r GitHubPushRelease) bool {
	return r.WatchedRun().Matches(s.RunID, s.RunAttempt) &&
		(s.DeployRunID == "" || r.CIRun != nil && r.ActionsRun.Matches(s.DeployRunID, s.DeployRunAttempt))
}

type GitHubPushRunFailure struct {
	Jobs      []GitHubPushFailedJob `json:"jobs"`
	Truncated bool                  `json:"truncated,omitempty"`
}

type GitHubPushFailedJob struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Conclusion string `json:"conclusion"`
	FailedStep string `json:"failed_step,omitempty"`
	URL        string `json:"url"`
}

// WatchedRun returns the attempt selected by run_id and run_attempt.
func (r GitHubPushRelease) WatchedRun() *GitHubPushActionsRun {
	if r.CIRun != nil {
		return r.CIRun
	}
	return r.ActionsRun
}

func ValidGitHubPushRunSelection(run, attempt string) bool {
	return run == "" && attempt == "" || ValidGitHubActionsRunNumber(run) && ValidGitHubActionsRunNumber(attempt)
}

func (r *GitHubPushActionsRun) Matches(run, attempt string) bool {
	return run == "" && attempt == "" || r != nil && r.ID == run && r.Attempt == attempt
}

func ValidGitHubPushBranch(branch string) bool {
	return branch != "" && len(branch) <= 255 && utf8.ValidString(branch) &&
		strings.IndexFunc(branch, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) < 0
}

// ProductionResponseVerified reports an attributed successful response from
// this push's deployment while it was assigned all production traffic.
func (r GitHubPushRelease) ProductionResponseVerified() bool {
	p := r.ProductionProof
	return p != nil && r.CurrentProduction != nil && p.Status == PromotionServingVerified &&
		p.MatchesExpectedDeployment(r.DeploymentID) && p.MatchesExpectedDeployment(r.CurrentProduction.DeploymentID) &&
		p.VerifiesExpectedDeployment() && p.ProductionVerificationPath() != "" && !p.CheckedAt.IsZero()
}

// Matches lets readers check the response before continuing to poll a push.
func (r GitHubPushRelease) Matches(app, commit, branch, deployment string) bool {
	return r.App == app && ValidDeploymentResponseCheckID(r.AppID) && ValidAgentRepository(r.Repository) &&
		r.CommitSHA == commit && ValidGitHubPushBranch(r.Branch) && (branch == "" || r.Branch == branch) &&
		(deployment == "" || strings.ReplaceAll(deployment, "-", "") == strings.ReplaceAll(r.DeploymentID, "-", ""))
}

func (c *Client) GetGitHubPushRelease(ctx context.Context, app, commit, branch, deployment string) (GitHubPushRelease, error) {
	return c.GetGitHubPushReleaseAttempt(ctx, app, commit, branch, deployment, "", "")
}

func (c *Client) GetGitHubPushReleaseAttempt(ctx context.Context, app, commit, branch, deployment, run, attempt string) (GitHubPushRelease, error) {
	return c.GetGitHubPushReleaseSelection(ctx, app, commit, branch, deployment, GitHubPushRunSelection{RunID: run, RunAttempt: attempt})
}

func (c *Client) GetGitHubPushReleaseSelection(ctx context.Context, app, commit, branch, deployment string, selection GitHubPushRunSelection) (GitHubPushRelease, error) {
	return c.githubPushReleaseSelection(ctx, http.MethodGet, app, commit, branch, deployment, selection)
}

func (c *Client) VerifyGitHubPushRelease(ctx context.Context, app, commit, branch, deployment string, selection GitHubPushRunSelection) (GitHubPushRelease, error) {
	return c.githubPushReleaseSelection(ctx, http.MethodPost, app, commit, branch, deployment, selection)
}

func (c *Client) githubPushReleaseSelection(ctx context.Context, method, app, commit, branch, deployment string, selection GitHubPushRunSelection) (GitHubPushRelease, error) {
	path := "/v1/apps/" + url.PathEscape(app) + "/github/pushes/" + url.PathEscape(commit)
	query := url.Values{}
	if branch != "" {
		query.Set("branch", branch)
	}
	if deployment != "" {
		query.Set("deployment_id", deployment)
	}
	if selection.RunID != "" {
		query.Set("run_id", selection.RunID)
		query.Set("run_attempt", selection.RunAttempt)
	}
	if selection.DeployRunID != "" {
		query.Set("deploy_run_id", selection.DeployRunID)
		query.Set("deploy_run_attempt", selection.DeployRunAttempt)
	}
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	var out GitHubPushRelease
	err := c.doWithoutIdempotencyKey(ctx, method, path, nil, &out)
	return out, err
}
