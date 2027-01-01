package githubd

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/githubpr"
	"github.com/onebox-faas/faas/pkg/state"
)

// A pull request's diff for an agent run (ADR-20261027090010 amendment 2).

// PullRequestDiffClient reads a pull request with an installation's token.
type PullRequestDiffClient interface {
	PullRequestDiff(ctx context.Context, q githubdgrpc.PullRequestDiffQuery) (githubdgrpc.PullRequestDiff, error)
}

type httpPullRequestDiffs struct {
	tokens *TokenCache
	client HTTPClient
}

// NewHTTPPullRequestDiffs reads pull requests from GitHub.
func NewHTTPPullRequestDiffs(tokens *TokenCache, client HTTPClient) PullRequestDiffClient {
	if client == nil {
		client = NewHTTPClient()
	}
	return &httpPullRequestDiffs{tokens: tokens, client: client}
}

var _ githubdgrpc.PullRequestDiffService = (*RealService)(nil)

// GetPullRequestDiff reads a pull request the account's installation can see.
func (s *RealService) GetPullRequestDiff(ctx context.Context, q githubdgrpc.PullRequestDiffQuery) (githubdgrpc.PullRequestDiff, error) {
	if s.PullRequestDiffs == nil {
		return githubdgrpc.PullRequestDiff{}, status.Error(codes.Unimplemented, "githubd: pull request diffs are not configured")
	}
	if q.AccountID == "" || q.InstallationID <= 0 || !validCIPullRequestInput(q.Repository, q.Number) ||
		q.HeadSHA != "" && !ci.ValidCommitSHA(q.HeadSHA) || q.MaxDiffBytes < 1 || q.MaxDiffBytes > api.AgentPullRequestDiffMaxBytes {
		return githubdgrpc.PullRequestDiff{}, api.ErrValidation("A pull request diff requires account, installation, repository, number and an exact commit SHA.")
	}
	inst, err := s.installForAccount(ctx, q.AccountID, q.InstallationID)
	if errors.Is(err, state.ErrNotFound) || err == nil && (inst.AccountID != q.AccountID || inst.InstallationID != q.InstallationID) {
		return githubdgrpc.PullRequestDiff{}, api.ErrGitHubInstallNotFound()
	}
	if err != nil {
		return githubdgrpc.PullRequestDiff{}, fmt.Errorf("githubd: pull request diff: resolve install: %w", err)
	}
	return s.PullRequestDiffs.PullRequestDiff(ctx, q)
}

// pullRequestReader reads pull requests with an installation's token.
func pullRequestReader(client HTTPClient, token string) githubpr.Client {
	return githubpr.Client{HTTP: client, API: GitHubAPI, Header: func(r *http.Request) { setGitHubHeaders(r, token) }}
}

func (c *httpPullRequestDiffs) PullRequestDiff(ctx context.Context, q githubdgrpc.PullRequestDiffQuery) (githubdgrpc.PullRequestDiff, error) {
	token, err := c.tokens.Token(ctx, q.InstallationID)
	if err != nil {
		return githubdgrpc.PullRequestDiff{}, fmt.Errorf("githubd: pull request diff: mint token: %w", err)
	}
	out, err := pullRequestReader(c.client, token).Read(ctx, githubpr.Query{Repository: q.Repository, Number: q.Number, HeadSHA: q.HeadSHA, Exact: q.ExactHead, MaxDiffBytes: q.MaxDiffBytes})
	if errors.Is(err, githubpr.ErrNotFound) {
		return out, status.Error(codes.NotFound, "githubd: "+err.Error())
	}
	return out, err
}
