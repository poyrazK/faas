package githubd

import (
	"context"
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

// Context packages can follow a branch (ADR-20261218233807 amendment 10).
// githubd only requests the sync; apid reads the repository. A repository
// needs no project or app for it, so this runs before the deploy path
// decides whether the delivery is anyone's.

// AgentContextSyncs requests syncs of the packages that follow a branch.
type AgentContextSyncs interface {
	RequestGitSyncs(ctx context.Context, change agentcontexts.GitChange) (int64, error)
}

// AgentContextInstallations moves packages to an account's new installation.
type AgentContextInstallations interface {
	AdoptInstallation(ctx context.Context, installationID int64, repositories []string) error
}

func (s *Service) syncAgentContextsForPush(ctx context.Context, ev PushEvent) error {
	branch := refToBranch(ev.Ref)
	if s.AgentContexts == nil || ev.Deleted || branch == "" {
		return nil
	}
	return s.requestAgentContextSyncs(ctx, agentcontexts.GitChange{InstallationID: ev.Installation.ID,
		Repository: ev.Repository.FullName, Branch: branch})
}

// syncAgentContextsForPullRequest skips forks: their authors cannot push to
// the repository, and a comment would be an answer to a stranger.
func (s *Service) syncAgentContextsForPullRequest(ctx context.Context, ev PullRequestEvent) error {
	commit := strings.ToLower(ev.PullRequest.HeadSHA)
	if s.AgentContexts == nil || !ev.Action.IsPreviewAction() || ev.PullRequest.State == "closed" || ev.IsFork() ||
		ev.Number <= 0 || !ci.ValidCommitSHA(commit) {
		return nil
	}
	return s.requestAgentContextSyncs(ctx, agentcontexts.GitChange{InstallationID: ev.Installation.ID,
		Repository: ev.Repository.FullName, Branch: ev.PullRequest.Base.Ref, PullRequest: ev.Number, Commit: commit})
}

func (s *Service) requestAgentContextSyncs(ctx context.Context, change agentcontexts.GitChange) error {
	if _, err := s.AgentContexts.RequestGitSyncs(ctx, change); err != nil {
		return fmt.Errorf("githubd: %w", err)
	}
	return nil
}
