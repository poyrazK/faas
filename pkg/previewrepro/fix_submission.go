package previewrepro

import (
	"context"
	"errors"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

type FixSubmissionTarget struct {
	Repository         string `json:"repository"`
	PRNumber           int    `json:"pr_number"`
	Preview            string `json:"preview"`
	FailedDeploymentID string `json:"failed_deployment_id"`
	FailedCommitSHA    string `json:"failed_commit_sha"`
	RecordedHeadSHA    string `json:"recorded_head_sha"`
	ReviewURL          string `json:"review_url"`
}

// ResolveFixSubmission binds the failed release to its authorized PR. Live
// branch and head resolution happens in the CLI with the user's GitHub login.
func ResolveFixSubmission(ctx context.Context, c *api.Client, preview api.AppResponse, failedID string) (FixSubmissionTarget, error) {
	env, err := c.GetPreviewRepairEnvironment(ctx, preview)
	if err != nil {
		return FixSubmissionTarget{}, err
	}
	if env == nil || env.Phase == "closed" {
		return FixSubmissionTarget{}, errors.New("submission requires an open, recorded PR preview workload")
	}
	deployment, err := c.GetDeployment(ctx, failedID)
	if err != nil {
		return FixSubmissionTarget{}, err
	}
	if normalizedDeploymentID(deployment.ID) != normalizedDeploymentID(failedID) || deployment.Status != "failed" {
		return FixSubmissionTarget{}, errors.New("submission requires the exact failed deployment")
	}
	plan, err := ForDeployment(preview, env.RepoFullName, deployment)
	if err != nil {
		return FixSubmissionTarget{}, err
	}
	if plan.RecordedBuild == nil && (plan.RecordedCheck == nil || plan.RecordedCheck.Verified) {
		return FixSubmissionTarget{}, errors.New("select a preview with a recorded HTTP check failure or supported build failure")
	}
	if env.TotalWorkloads > 1 && plan.RecordedBuild == nil {
		return FixSubmissionTarget{}, errors.New("multi-workload repair requires a recorded build failure")
	}
	plan.UseReviewHost(DashboardHost(c.BaseURL()))
	if plan.ReviewURL == "" {
		return FixSubmissionTarget{}, errors.New("the failed release has no review URL on this connection")
	}
	return FixSubmissionTarget{Repository: plan.RepoFullName, PRNumber: plan.PRNumber, Preview: preview.Slug,
		FailedDeploymentID: plan.DeploymentID, FailedCommitSHA: plan.CommitSHA,
		RecordedHeadSHA: env.CommitSHA, ReviewURL: plan.ReviewURL}, nil
}

func FixSubmissionCommand(reviewURL, commit string) string {
	return "gregale preview submit-fix " + safetext.ShellSingleQuote(reviewURL) + " --fix-commit " + safetext.ShellSingleQuote(commit)
}
