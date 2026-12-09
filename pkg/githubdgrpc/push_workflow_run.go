package githubdgrpc

import (
	"context"
	"time"

	githubdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/githubd/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type PushWorkflowTarget struct {
	AccountID, Repository, Branch, CommitSHA, Workflow string
	InstallationID, RepositoryID, RunID, Attempt       int64
	IncludeFailedJobs                                  bool
	CITriggerTitle, CreatedSince                       string
}

type PushWorkflowRun struct {
	RunID, Attempt               int64
	Status, Conclusion, Workflow string
	Ambiguous                    bool
	Failure                      *PushWorkflowFailure
	CITriggerTitle, StartedAt    string
}

type PushWorkflowFailure struct {
	Jobs      []PushWorkflowFailedJob
	Truncated bool
}

type PushWorkflowFailedJob struct {
	ID                           int64
	Name, Conclusion, FailedStep string
}

type PushWorkflowService interface {
	GetPushWorkflowRun(context.Context, PushWorkflowTarget) (PushWorkflowRun, error)
}

func (s *Server) GetPushWorkflowRun(ctx context.Context, req *githubdpb.GetPushWorkflowRunRequest) (*githubdpb.GetPushWorkflowRunResponse, error) {
	service, ok := s.svc.(PushWorkflowService)
	if !ok {
		return nil, status.Error(codes.Unimplemented, "githubd: push workflow lookup is not configured")
	}
	start := time.Now()
	run, err := service.GetPushWorkflowRun(ctx, PushWorkflowTarget{
		AccountID: req.GetAccountId(), InstallationID: req.GetInstallationId(), RepositoryID: req.GetRepositoryId(),
		Repository: req.GetRepoFullName(), Branch: req.GetBranch(), CommitSHA: req.GetCommitSha(), RunID: req.GetRunId(), Attempt: req.GetAttempt(), Workflow: req.GetWorkflow(),
		IncludeFailedJobs: req.GetIncludeFailedJobs(), CITriggerTitle: req.GetCiTriggerTitle(), CreatedSince: req.GetCreatedSince(),
	})
	s.ops.Observe("GetPushWorkflowRun", time.Since(start), err)
	if err != nil {
		return nil, toStatusErr(err)
	}
	out := &githubdpb.GetPushWorkflowRunResponse{RunId: run.RunID, Attempt: run.Attempt, Status: run.Status,
		Conclusion: run.Conclusion, Ambiguous: run.Ambiguous, Workflow: run.Workflow, CiTriggerTitle: run.CITriggerTitle, StartedAt: run.StartedAt}
	if failure := run.Failure; failure != nil {
		out.Failure = &githubdpb.PushWorkflowFailure{Truncated: failure.Truncated}
		for _, job := range failure.Jobs {
			out.Failure.Jobs = append(out.Failure.Jobs, &githubdpb.PushWorkflowFailedJob{
				Id: job.ID, Name: job.Name, Conclusion: job.Conclusion, FailedStep: job.FailedStep,
			})
		}
	}
	return out, nil
}

func (c *Client) GetPushWorkflowRun(ctx context.Context, target PushWorkflowTarget) (PushWorkflowRun, error) {
	run, err := c.cli.GetPushWorkflowRun(ctx, &githubdpb.GetPushWorkflowRunRequest{
		AccountId: target.AccountID, InstallationId: target.InstallationID, RepositoryId: target.RepositoryID,
		RepoFullName: target.Repository, Branch: target.Branch, CommitSha: target.CommitSHA, RunId: target.RunID, Attempt: target.Attempt, Workflow: target.Workflow,
		IncludeFailedJobs: target.IncludeFailedJobs, CiTriggerTitle: target.CITriggerTitle, CreatedSince: target.CreatedSince,
	})
	if err != nil {
		return PushWorkflowRun{}, liftErr(err)
	}
	out := PushWorkflowRun{RunID: run.GetRunId(), Attempt: run.GetAttempt(), Status: run.GetStatus(),
		Conclusion: run.GetConclusion(), Ambiguous: run.GetAmbiguous(), Workflow: run.GetWorkflow(), CITriggerTitle: run.GetCiTriggerTitle(), StartedAt: run.GetStartedAt()}
	if failure := run.GetFailure(); failure != nil {
		out.Failure = &PushWorkflowFailure{Truncated: failure.GetTruncated()}
		for _, job := range failure.GetJobs() {
			out.Failure.Jobs = append(out.Failure.Jobs, PushWorkflowFailedJob{
				ID: job.GetId(), Name: job.GetName(), Conclusion: job.GetConclusion(), FailedStep: job.GetFailedStep(),
			})
		}
	}
	return out, nil
}
