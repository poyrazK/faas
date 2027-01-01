package githubdgrpc

import (
	"context"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	githubdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/githubd/v1"
	"github.com/onebox-faas/faas/pkg/githubpr"
)

// PullRequestDiffQuery names a pull request and the commit to compare with
// its base branch. The pull request's current head is used when HeadSHA is
// empty or not one of its commits; the answer says which was. With ExactHead,
// HeadSHA is used as it is (githubpr.Query.Exact).
type PullRequestDiffQuery struct {
	AccountID      string
	InstallationID int64
	Repository     string
	Number         int64
	HeadSHA        string
	ExactHead      bool
	MaxDiffBytes   int64
}

// PullRequestDiff is a pull request's text and its diff at HeadSHA.
type PullRequestDiff = githubpr.Diff

// PullRequestDiffService is optional, as PublicSourceRefService is.
type PullRequestDiffService interface {
	GetPullRequestDiff(ctx context.Context, q PullRequestDiffQuery) (PullRequestDiff, error)
}

// GetPullRequestDiff serves the RPC of the same name.
func (s *Server) GetPullRequestDiff(ctx context.Context, req *githubdpb.GetPullRequestDiffRequest) (*githubdpb.GetPullRequestDiffResponse, error) {
	service, ok := s.svc.(PullRequestDiffService)
	if !ok {
		return nil, status.Error(codes.Unimplemented, "githubd: pull request diffs are not configured")
	}
	start := time.Now()
	d, err := service.GetPullRequestDiff(ctx, PullRequestDiffQuery{AccountID: req.GetAccountId(), InstallationID: req.GetInstallationId(),
		Repository: req.GetRepoFullName(), Number: req.GetNumber(), HeadSHA: req.GetHeadSha(), ExactHead: req.GetExactHead(), MaxDiffBytes: req.GetMaxDiffBytes()})
	s.ops.Observe("GetPullRequestDiff", time.Since(start), err)
	if err != nil {
		return nil, toStatusErr(err)
	}
	return &githubdpb.GetPullRequestDiffResponse{Title: d.Title, Body: d.Body, BaseRef: d.BaseRef, BaseSha: d.BaseSHA,
		HeadSha: d.HeadSHA, Diff: d.Diff, Truncated: d.Truncated, TooLarge: d.TooLarge}, nil
}

// GetPullRequestDiff calls the RPC of the same name.
func (c *Client) GetPullRequestDiff(ctx context.Context, q PullRequestDiffQuery) (PullRequestDiff, error) {
	r, err := c.cli.GetPullRequestDiff(ctx, &githubdpb.GetPullRequestDiffRequest{AccountId: q.AccountID, InstallationId: q.InstallationID,
		RepoFullName: q.Repository, Number: q.Number, HeadSha: q.HeadSHA, ExactHead: q.ExactHead, MaxDiffBytes: q.MaxDiffBytes})
	if err != nil {
		return PullRequestDiff{}, liftErr(err)
	}
	return PullRequestDiff{Title: r.GetTitle(), Body: r.GetBody(), BaseRef: r.GetBaseRef(), BaseSHA: r.GetBaseSha(), HeadSHA: r.GetHeadSha(),
		Diff: r.GetDiff(), Truncated: r.GetTruncated(), TooLarge: r.GetTooLarge()}, nil
}
