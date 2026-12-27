package githubd

import (
	"context"
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

// Context packages can follow a branch (ADR-20261218233807 amendment 10), and
// code contexts are built again when theirs moves (ADR-20261027090019
// amendment 6). githubd only requests the work; apid syncs the package and
// agentd resolves the build. A repository
// needs no project or app for it, so this runs before the deploy path
// decides whether the delivery is anyone's.

// AgentContextSyncs requests syncs of the packages that follow a branch, and
// builds of the contexts that read it.
type AgentContextSyncs interface {
	RequestGitSyncs(ctx context.Context, change agentcontexts.GitChange) (int64, error)
	RequestPushBuilds(ctx context.Context, change agentcontexts.GitChange, allowed func(accountID string, plan api.Plan) bool) (int64, error)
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
	change := agentcontexts.GitChange{InstallationID: ev.Installation.ID, Repository: ev.Repository.FullName, Branch: branch}
	// Both are safe to repeat, so a failure of either retries the delivery.
	if err := s.requestAgentContextSyncs(ctx, change); err != nil {
		return err
	}
	// apid decides again before it syncs a package. Nothing does before a
	// context is built, so an account without the capability asks for none.
	allowed := func(accountID string, plan api.Plan) bool {
		return s.capabilityAllowed(CapabilityAgentContexts, platformflags.Subject{AccountID: accountID, Plan: string(plan)})
	}
	if _, err := s.AgentContexts.RequestPushBuilds(ctx, change, allowed); err != nil {
		return fmt.Errorf("githubd: %w", err)
	}
	return nil
}

// syncAgentContextsForPullRequest skips forks: their authors cannot push to
// the repository, and a comment would be an answer to a stranger. A closed pull
// request ends the check that still runs for it.
func (s *Service) syncAgentContextsForPullRequest(ctx context.Context, ev PullRequestEvent) error {
	commit := strings.ToLower(ev.PullRequest.HeadSHA)
	closed := ev.PullRequest.State == "closed"
	if s.AgentContexts == nil || !ev.Action.IsPreviewAction() || closed && ev.Action != PullRequestActionClosed || ev.IsFork() ||
		ev.Number <= 0 || !ci.ValidCommitSHA(commit) {
		return nil
	}
	return s.requestAgentContextSyncs(ctx, agentcontexts.GitChange{InstallationID: ev.Installation.ID,
		Repository: ev.Repository.FullName, Branch: ev.PullRequest.Base.Ref, PullRequest: ev.Number, Commit: commit, Closed: closed})
}

func (s *Service) requestAgentContextSyncs(ctx context.Context, change agentcontexts.GitChange) error {
	if _, err := s.AgentContexts.RequestGitSyncs(ctx, change); err != nil {
		return fmt.Errorf("githubd: %w", err)
	}
	return nil
}
