package deploymentrebuild

import "github.com/onebox-faas/faas/pkg/api"

// FailedReleaseReview identifies the build behind a proposed rebuild review.
// The existing plan operation still checks production eligibility and consent.
type FailedReleaseReview struct {
	App          string `json:"app"`
	DeploymentID string `json:"deployment_id"`
	BuildID      string `json:"build_id"`
	CommitSHA    string `json:"commit_sha"`
	CacheMode    string `json:"cache_mode"`
}

func ReviewFailedRelease(release api.GitHubPushRelease) *FailedReleaseReview {
	if !release.Terminal || release.Status != "failed" || release.BuildStatus != "failed" ||
		!api.ValidAppSlug(release.App) || !api.ValidDeploymentResponseCheckID(release.DeploymentID) ||
		!api.ValidDeploymentResponseCheckID(release.BuildID) || !api.ValidSourceConfigurationCommit(release.CommitSHA) {
		return nil
	}
	return &FailedReleaseReview{App: release.App, DeploymentID: release.DeploymentID, BuildID: release.BuildID,
		CommitSHA: release.CommitSHA, CacheMode: api.DeploymentRebuildCacheReuse}
}

func (r FailedReleaseReview) Command() string {
	return "gregale release rebuild " + r.DeploymentID + " --cache " + r.CacheMode
}
