// adr: 20261226173000, 20261224190100
package apidserver

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/githubconnect"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
)

// Handlers find these by type assertion and turn the feature off when it
// fails, so a method liveClient lacks must fail the build here instead.
var (
	_ githubdgrpc.AgentResultService            = (*liveClient)(nil)
	_ githubdgrpc.AgentSourceService            = (*liveClient)(nil)
	_ githubdgrpc.CIChangedFilesService         = (*liveClient)(nil)
	_ githubdgrpc.CIPullRequestService          = (*liveClient)(nil)
	_ githubdgrpc.InstallationRepositoryService = (*liveClient)(nil)
	_ githubdgrpc.IssueCommentService           = (*liveClient)(nil)
	_ githubdgrpc.MergeBaseService              = (*liveClient)(nil)
	_ githubdgrpc.PostgresMigrationCheckService = (*liveClient)(nil)
	_ githubdgrpc.PushWorkflowService           = (*liveClient)(nil)
	_ githubdgrpc.ReleaseJobService             = (*liveClient)(nil)
	_ githubconnect.AccessClient                = (*liveClient)(nil)
	_ githubdActivityClient                     = (*liveClient)(nil)
	_ githubdActivityRecoveryClient             = (*liveClient)(nil)
	_ githubdPublicSourceClient                 = (*liveClient)(nil)
	_ githubdRecoveryClient                     = (*liveClient)(nil)
	_ githubdRepositoryClient                   = (*liveClient)(nil)
)

func (l *liveClient) CreateAgentReview(ctx context.Context, t githubdgrpc.AgentTarget, review api.AgentReview) (githubdgrpc.AgentResult, error) {
	return l.c.CreateAgentReview(ctx, t, review)
}

func (l *liveClient) WriteAgentCheck(ctx context.Context, t githubdgrpc.AgentTarget, name string, check api.AgentCheck) (githubdgrpc.AgentResult, error) {
	return l.c.WriteAgentCheck(ctx, t, name, check)
}

func (l *liveClient) OpenAgentPullRequest(ctx context.Context, t githubdgrpc.AgentTarget, pr githubdgrpc.AgentPullRequest) (githubdgrpc.AgentResult, error) {
	return l.c.OpenAgentPullRequest(ctx, t, pr)
}

func (l *liveClient) AgentSourceBlobs(ctx context.Context, t githubdgrpc.AgentTarget, paths []string) (map[string]string, error) {
	return l.c.AgentSourceBlobs(ctx, t, paths)
}

func (l *liveClient) GetPushWorkflowRun(ctx context.Context, target githubdgrpc.PushWorkflowTarget) (githubdgrpc.PushWorkflowRun, error) {
	return l.c.GetPushWorkflowRun(ctx, target)
}
