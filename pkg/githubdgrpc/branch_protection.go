package githubdgrpc

import (
	"context"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	githubdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/githubd/v1"
)

// BranchProtectionService reports whether GitHub protects a branch. found is
// false when the branch does not exist.
type BranchProtectionService interface {
	GetBranchProtection(ctx context.Context, account string, installation int64, repository, branch string) (protected, found bool, err error)
}

func (s *Server) GetBranchProtection(ctx context.Context, req *githubdpb.GetBranchHeadRequest) (*githubdpb.GetBranchProtectionResponse, error) {
	service, ok := s.svc.(BranchProtectionService)
	if !ok {
		return nil, status.Error(codes.Unimplemented, "githubd: branch protection lookup is not configured")
	}
	start := time.Now()
	protected, found, err := service.GetBranchProtection(ctx, req.GetAccountId(), req.GetInstallationId(), req.GetRepoFullName(), req.GetBranch())
	s.ops.Observe("GetBranchProtection", time.Since(start), err)
	if err != nil {
		return nil, toStatusErr(err)
	}
	if !found {
		return nil, status.Error(codes.NotFound, "githubd: branch not found")
	}
	return &githubdpb.GetBranchProtectionResponse{Protected: protected}, nil
}

func (c *Client) GetBranchProtection(ctx context.Context, account string, installation int64, repository, branch string) (protected, found bool, err error) {
	response, err := c.cli.GetBranchProtection(ctx, &githubdpb.GetBranchHeadRequest{AccountId: account, InstallationId: installation, RepoFullName: repository, Branch: branch})
	if status.Code(err) == codes.NotFound {
		return false, false, nil
	}
	if err != nil {
		return false, false, liftErr(err)
	}
	return response.GetProtected(), true, nil
}
