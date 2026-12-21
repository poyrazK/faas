package state

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const GitHubPushDeliveryLimit = 100

type GitHubPushDelivery struct {
	ID, Status, SkipReason string
	BranchRecorded         bool
}

type GitHubPushReleaseTarget struct {
	AccountID, AppID, Repository, Branch, Commit string
	InstallationID, RepositoryID                 int64
	ProductionBranch                             string
	ActionsOwned                                 bool
	CIGate                                       api.GitHubCIGate
}

type GitHubPushDeployment struct {
	DeploymentID, BuildID string
	Status                DeploymentStatus
	BuildStatus           BuildStatus
	HostingReceipt        []byte
	StageState            []byte
}

type GitHubPushReleaseStore interface {
	GitHubPushDeliveries(context.Context, GitHubPushReleaseTarget) ([]GitHubPushDelivery, error)
	GitHubPushDeployments(context.Context, GitHubPushReleaseTarget, []string) ([]GitHubPushDeployment, error)
}

// GitHubPushDeliveries uses only authenticated inbox metadata. Account
// outcomes are kept separate even when accounts share an installation.
func (s *PgStore) GitHubPushDeliveries(ctx context.Context, target GitHubPushReleaseTarget) ([]GitHubPushDelivery, error) {
	rows, err := sqlc.New().ListGitHubPushReleaseDeliveries(ctx, s.pool, sqlc.ListGitHubPushReleaseDeliveriesParams{
		AppID: mustPgUUID(target.AppID), AccountID: mustPgUUID(target.AccountID), InstallationID: target.InstallationID,
		Repository: target.Repository, CommitSha: target.Commit, PushRef: "refs/heads/" + target.Branch,
		MaxDeliveries: GitHubPushDeliveryLimit + 1,
	})
	if err != nil {
		return nil, err
	}
	deliveries := make([]GitHubPushDelivery, 0, len(rows))
	for _, row := range rows {
		deliveries = append(deliveries, GitHubPushDelivery{ID: row.DeliveryID, Status: row.Status,
			SkipReason: row.SkipReason, BranchRecorded: row.PushRef != ""})
	}
	return deliveries, nil
}

// GitHubPushDeployments also checks the native source and the build's parent.
// The caller supplies only IDs derived from the authenticated delivery inbox.
func (s *PgStore) GitHubPushDeployments(ctx context.Context, target GitHubPushReleaseTarget, ids []string) ([]GitHubPushDeployment, error) {
	deploymentIDs := make([]pgtype.UUID, 0, len(ids))
	for _, id := range ids {
		deploymentIDs = append(deploymentIDs, mustPgUUID(id))
	}
	rows, err := sqlc.New().ListGitHubPushReleaseDeployments(ctx, s.pool, sqlc.ListGitHubPushReleaseDeploymentsParams{
		AppID: mustPgUUID(target.AppID), AccountID: mustPgUUID(target.AccountID), InstallationID: target.InstallationID,
		Repository: target.Repository, CommitSha: target.Commit, Branch: target.Branch, DeploymentIds: deploymentIDs,
	})
	if err != nil {
		return nil, err
	}
	deployments := make([]GitHubPushDeployment, 0, len(rows))
	for _, row := range rows {
		deployments = append(deployments, GitHubPushDeployment{DeploymentID: row.DeploymentID, BuildID: row.BuildID,
			Status: DeploymentStatus(row.Status), BuildStatus: BuildStatus(row.BuildStatus),
			HostingReceipt: row.ApiHostingReceipt, StageState: row.StageState})
	}
	return deployments, nil
}
