package githubdgrpc

import (
	"context"
	"time"

	githubdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/githubd/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type ReleaseJobTarget struct {
	AccountID          string
	InstallationID     int64
	RepositoryID       int64
	Repository         string
	Branch             string
	CommitSHA          string
	Selector           string
	GitHubDeploymentID int64
}

type ReleaseJob struct {
	Status     string
	RunID      int64
	Attempt    int64
	JobID      int64
	CheckRunID int64
}

type ReleaseJobService interface {
	GetReleaseJob(context.Context, ReleaseJobTarget) (ReleaseJob, error)
}

func (s *Server) GetReleaseJob(ctx context.Context, req *githubdpb.GetReleaseJobRequest) (*githubdpb.GetReleaseJobResponse, error) {
	service, ok := s.svc.(ReleaseJobService)
	if !ok {
		return nil, status.Error(codes.Unimplemented, "githubd: release job lookup is not configured")
	}
	start := time.Now()
	job, err := service.GetReleaseJob(ctx, ReleaseJobTarget{
		AccountID: req.GetAccountId(), InstallationID: req.GetInstallationId(), RepositoryID: req.GetRepositoryId(),
		Repository: req.GetRepoFullName(), Branch: req.GetBranch(), CommitSHA: req.GetCommitSha(), Selector: req.GetSelector(),
		GitHubDeploymentID: req.GetGithubDeploymentId(),
	})
	s.ops.Observe("GetReleaseJob", time.Since(start), err)
	if err != nil {
		return nil, toStatusErr(err)
	}
	return &githubdpb.GetReleaseJobResponse{Status: job.Status, RunId: job.RunID, Attempt: job.Attempt, JobId: job.JobID, CheckRunId: job.CheckRunID}, nil
}

func (c *Client) GetReleaseJob(ctx context.Context, target ReleaseJobTarget) (ReleaseJob, error) {
	job, err := c.cli.GetReleaseJob(ctx, &githubdpb.GetReleaseJobRequest{
		AccountId: target.AccountID, InstallationId: target.InstallationID, RepositoryId: target.RepositoryID,
		RepoFullName: target.Repository, Branch: target.Branch, CommitSha: target.CommitSHA, Selector: target.Selector,
		GithubDeploymentId: target.GitHubDeploymentID,
	})
	if err != nil {
		return ReleaseJob{}, liftErr(err)
	}
	return ReleaseJob{Status: job.GetStatus(), RunID: job.GetRunId(), Attempt: job.GetAttempt(), JobID: job.GetJobId(), CheckRunID: job.GetCheckRunId()}, nil
}
