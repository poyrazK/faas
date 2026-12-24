package githubdgrpc

import (
	"context"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	githubdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/githubd/v1"
	"github.com/onebox-faas/faas/pkg/ci"
)

// MergeBaseService finds the merge base of two commits of a repository.
type MergeBaseService interface {
	GetMergeBase(ctx context.Context, account string, installation int64, repository, base, head string) (string, error)
}

func (s *Server) GetMergeBase(ctx context.Context, req *githubdpb.GetMergeBaseRequest) (*githubdpb.GetMergeBaseResponse, error) {
	service, ok := s.svc.(MergeBaseService)
	if !ok {
		return nil, status.Error(codes.Unimplemented, "githubd: merge base lookup is not configured")
	}
	start := time.Now()
	sha, err := service.GetMergeBase(ctx, req.GetAccountId(), req.GetInstallationId(), req.GetRepoFullName(), req.GetBaseSha(), req.GetHeadSha())
	s.ops.Observe("GetMergeBase", time.Since(start), err)
	if err != nil {
		return nil, toStatusErr(err)
	}
	return &githubdpb.GetMergeBaseResponse{MergeBaseSha: sha}, nil
}

func (c *Client) GetMergeBase(ctx context.Context, account string, installation int64, repository, base, head string) (string, error) {
	response, err := c.cli.GetMergeBase(ctx, &githubdpb.GetMergeBaseRequest{AccountId: account, InstallationId: installation, RepoFullName: repository, BaseSha: base, HeadSha: head})
	if err != nil {
		return "", liftErr(err)
	}
	if !ci.ValidCommitSHA(response.GetMergeBaseSha()) {
		return "", status.Error(codes.Unavailable, "githubd: invalid merge base response")
	}
	return response.GetMergeBaseSha(), nil
}
