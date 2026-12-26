package apidserver

import (
	"context"
	"errors"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

// observePullRequestEvent hands a verified pull request event to the features
// that keep their own durable record of it. githubd retries a failed one, and
// both records ignore a repeat.
func (s *server) observePullRequestEvent(ctx context.Context, acct state.Account, event api.GitHubPullRequestEvent) error {
	return errors.Join(s.trackPostgresMigrationPR(ctx, acct, event), s.recordSandboxJobPullRequest(ctx, acct, event))
}

func (s *server) recordSandboxJobPullRequest(ctx context.Context, acct state.Account, event api.GitHubPullRequestEvent) error {
	if s.sandboxAPI == nil || !s.agentStepsAllowed(acct) {
		return nil
	}
	return s.sandboxAPI.RecordPullRequest(ctx, acct, event)
}

func (s *server) rerunSandboxJobPullRequest(ctx context.Context, acct state.Account, event api.GitHubCheckRerunEvent) error {
	if s.sandboxAPI == nil {
		return nil
	}
	return s.sandboxAPI.RerunPullRequest(ctx, acct, event)
}

func (s *server) recordSandboxJobPush(ctx context.Context, acct state.Account, event api.GitHubPushEvent) error {
	if s.sandboxAPI == nil {
		return nil
	}
	return s.sandboxAPI.RecordPush(ctx, acct, event)
}

func (s *server) sandboxJobPullRequest(ctx context.Context, accountID string, installationID int64, repository string, number int64) (ci.PullRequestState, error) {
	provider, ok := s.githubd.(githubdgrpc.CIPullRequestService)
	if !ok {
		return ci.PullRequestState{}, ci.ErrGitHubUnavailable
	}
	return provider.GetCIPullRequest(ctx, accountID, installationID, repository, number)
}
