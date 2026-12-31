package githubd

import (
	"context"
	"errors"
	"fmt"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

// BranchProtectionClient reads GitHub's own answer for a branch, which covers
// both branch protection rules and rulesets.
type BranchProtectionClient interface {
	BranchProtected(ctx context.Context, installation int64, repository, branch string) (bool, error)
}

func (c *httpBranchHeads) BranchProtected(ctx context.Context, installation int64, repository, branch string) (bool, error) {
	head, err := c.read(ctx, installation, repository, branch)
	if err != nil {
		return false, err
	}
	// GitHub redirects a renamed branch, which would answer for another one.
	if head.Name != branch || head.Protected == nil {
		return false, fmt.Errorf("%w: no protection for the branch", ErrBranchHeadUnavailable)
	}
	return *head.Protected, nil
}

// GetBranchProtection implements githubdgrpc.BranchProtectionService.
func (s *RealService) GetBranchProtection(ctx context.Context, account string, installation int64, repository, branch string) (protected, found bool, err error) {
	inst, err := s.installForAccount(ctx, account, installation)
	if errors.Is(err, state.ErrNotFound) || err == nil && (inst.AccountID != account || inst.InstallationID != installation) {
		return false, false, api.ErrGitHubInstallNotFound()
	}
	client, ok := s.BranchHeads.(BranchProtectionClient)
	if err != nil || !ok {
		return false, false, api.ErrSourceRefUnavailable("The branch protection is unavailable.")
	}
	protected, err = client.BranchProtected(ctx, installation, repository, branch)
	if errors.Is(err, ErrBranchHeadNotFound) {
		return false, false, nil
	}
	if err != nil {
		return false, false, api.ErrSourceRefUnavailable("The branch protection is unavailable.")
	}
	return protected, true, nil
}

// GetBranchProtection forwards the lookup; see StreamPublicSourceRef.
func (s *RecoveryService) GetBranchProtection(ctx context.Context, account string, installation int64, repository, branch string) (protected, found bool, err error) {
	service, ok := s.Service.(githubdgrpc.BranchProtectionService)
	if !ok {
		return false, false, status.Error(codes.Unimplemented, "githubd: branch protection lookup is not configured")
	}
	return service.GetBranchProtection(ctx, account, installation, repository, branch)
}
