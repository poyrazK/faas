package apidserver

import (
	"context"

	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
)

func (stubGithubdClient) GetCIChangedFiles(context.Context, string, int64, string, string, string) (githubdgrpc.CIChangedFiles, error) {
	return ci.ChangedFiles{}, ci.ErrGitHubUnavailable
}
func (l *liveClient) GetCIChangedFiles(ctx context.Context, account string, installation int64, repository, base, head string) (githubdgrpc.CIChangedFiles, error) {
	return l.c.GetCIChangedFiles(ctx, account, installation, repository, base, head)
}
func (l *liveClient) GetMergeBase(ctx context.Context, account string, installation int64, repository, base, head string) (string, error) {
	return l.c.GetMergeBase(ctx, account, installation, repository, base, head)
}
func (l *liveClient) GetBranchProtection(ctx context.Context, account string, installation int64, repository, branch string) (bool, bool, error) {
	return l.c.GetBranchProtection(ctx, account, installation, repository, branch)
}
func (s *server) githubBranchProtection(ctx context.Context, account string, installation int64, repository, branch string) (protected, found bool, err error) {
	provider, ok := s.githubd.(githubdgrpc.BranchProtectionService)
	if !ok {
		return false, false, ci.ErrGitHubUnavailable
	}
	return provider.GetBranchProtection(ctx, account, installation, repository, branch)
}
func (s *server) resolveCIAutomationChanges(ctx context.Context, binding ci.GitHubBinding, base, head string) (ci.ChangedFiles, error) {
	provider, ok := s.githubd.(githubdgrpc.CIChangedFilesService)
	if !ok {
		return ci.ChangedFiles{}, ci.ErrGitHubUnavailable
	}
	changes, err := provider.GetCIChangedFiles(ctx, binding.AccountID, binding.InstallationID, binding.Repository, base, head)
	if err != nil {
		return ci.ChangedFiles{}, ci.ErrGitHubUnavailable
	}
	return changes, nil
}
