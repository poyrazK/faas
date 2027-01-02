package githubdgrpc

import (
	"context"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	githubdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/githubd/v1"
	"github.com/onebox-faas/faas/pkg/api"
)

// AgentTarget is where an agent run's result goes (ADR-20261224190100).
type AgentTarget struct {
	AccountID      string
	InstallationID int64
	Repository     string
	Number         int64
	Commit         string
	Marker         string
}

// AgentFileChange is one file of an agent's pull request.
type AgentFileChange struct {
	Path, Mode string
	Content    []byte
	Deleted    bool
}

// AgentPullRequest is a pull request an agent run opens.
type AgentPullRequest struct {
	Branch, Title, Body string
	// Base is the branch it goes to when the target has no number; empty is
	// the default branch.
	Base string
	// Draft opens it as a draft; a githubd that cannot answers Unimplemented.
	// A draft is refused when Base does not hold the target's commit.
	Draft bool
	Files []AgentFileChange
}

// AgentResult is the review, check or pull request that was written.
type AgentResult struct {
	ID  int64
	URL string
}

// AgentResultService is optional, as IssueCommentService is, and its errors
// carry the same gRPC codes.
type AgentResultService interface {
	CreateAgentReview(ctx context.Context, t AgentTarget, review api.AgentReview) (AgentResult, error)
	WriteAgentCheck(ctx context.Context, t AgentTarget, name string, check api.AgentCheck) (AgentResult, error)
	OpenAgentPullRequest(ctx context.Context, t AgentTarget, pr AgentPullRequest) (AgentResult, error)
}

// AgentSourceService is optional too. AgentSourceBlobs answers the ID of the
// Git object at each path that is taken in t.Commit.
type AgentSourceService interface {
	AgentSourceBlobs(ctx context.Context, t AgentTarget, paths []string) (map[string]string, error)
}

// AgentSetupSourceService is optional too. AgentSetupSource is
// AgentSourceBlobs, and says whether t.Commit is on the repository's default
// branch (ADR-20261231150500 §6).
type AgentSetupSourceService interface {
	AgentSetupSource(ctx context.Context, t AgentTarget, paths []string) (objects map[string]string, onDefaultBranch bool, err error)
}

// GetAgentSourceBlobs serves the RPC of the same name.
func (s *Server) GetAgentSourceBlobs(ctx context.Context, req *githubdpb.GetAgentSourceBlobsRequest) (*githubdpb.GetAgentSourceBlobsResponse, error) {
	setups, hasSetups := s.svc.(AgentSetupSourceService)
	service, ok := s.svc.(AgentSourceService)
	if !ok || req.GetDefaultBranch() && !hasSetups {
		return nil, status.Error(codes.Unimplemented, "githubd: agent sources are not configured")
	}
	start := time.Now()
	resp := &githubdpb.GetAgentSourceBlobsResponse{}
	var err error
	if req.GetDefaultBranch() {
		resp.Objects, resp.OnDefaultBranch, err = setups.AgentSetupSource(ctx, targetFromPB(req.GetTarget()), req.GetPaths())
	} else {
		resp.Objects, err = service.AgentSourceBlobs(ctx, targetFromPB(req.GetTarget()), req.GetPaths())
	}
	s.ops.Observe("GetAgentSourceBlobs", time.Since(start), err)
	if err != nil {
		return nil, toStatusErr(err)
	}
	return resp, nil
}

// AgentSourceBlobs calls GetAgentSourceBlobs.
func (c *Client) AgentSourceBlobs(ctx context.Context, t AgentTarget, paths []string) (map[string]string, error) {
	resp, err := c.cli.GetAgentSourceBlobs(ctx, &githubdpb.GetAgentSourceBlobsRequest{Target: t.pb(), Paths: paths})
	if err != nil {
		return nil, err // keeps the gRPC status
	}
	return resp.GetObjects(), nil
}

// AgentSetupSource calls GetAgentSourceBlobs. A githubd that does not know the
// question answers that the commit is not on the default branch.
func (c *Client) AgentSetupSource(ctx context.Context, t AgentTarget, paths []string) (map[string]string, bool, error) {
	resp, err := c.cli.GetAgentSourceBlobs(ctx, &githubdpb.GetAgentSourceBlobsRequest{Target: t.pb(), Paths: paths, DefaultBranch: true})
	if err != nil {
		return nil, false, err // keeps the gRPC status
	}
	return resp.GetObjects(), resp.GetOnDefaultBranch(), nil
}

func (s *Server) agentResult(op string, write func(AgentResultService) (AgentResult, error)) (*githubdpb.AgentGitHubResultResponse, error) {
	service, ok := s.svc.(AgentResultService)
	if !ok {
		return nil, status.Error(codes.Unimplemented, "githubd: agent results are not configured")
	}
	start := time.Now()
	result, err := write(service)
	s.ops.Observe(op, time.Since(start), err)
	if err != nil {
		return nil, toStatusErr(err)
	}
	return &githubdpb.AgentGitHubResultResponse{Id: result.ID, HtmlUrl: result.URL}, nil
}

func targetFromPB(t *githubdpb.AgentGitHubTarget) AgentTarget {
	return AgentTarget{AccountID: t.GetAccountId(), InstallationID: t.GetInstallationId(), Repository: t.GetRepoFullName(),
		Number: t.GetNumber(), Commit: t.GetCommitSha(), Marker: t.GetMarkerKey()}
}

func (t AgentTarget) pb() *githubdpb.AgentGitHubTarget {
	return &githubdpb.AgentGitHubTarget{AccountId: t.AccountID, InstallationId: t.InstallationID, RepoFullName: t.Repository,
		Number: t.Number, CommitSha: t.Commit, MarkerKey: t.Marker}
}

// CreateAgentReview serves the RPC of the same name.
func (s *Server) CreateAgentReview(ctx context.Context, req *githubdpb.CreateAgentReviewRequest) (*githubdpb.AgentGitHubResultResponse, error) {
	review := api.AgentReview{Body: req.GetBody()}
	for _, c := range req.GetComments() {
		review.Comments = append(review.Comments, api.AgentReviewComment{Path: c.GetPath(), Line: int(c.GetLine()),
			StartLine: int(c.GetStartLine()), Side: c.GetSide(), Body: c.GetBody()})
	}
	return s.agentResult("CreateAgentReview", func(svc AgentResultService) (AgentResult, error) {
		return svc.CreateAgentReview(ctx, targetFromPB(req.GetTarget()), review)
	})
}

// WriteAgentCheck serves the RPC of the same name.
func (s *Server) WriteAgentCheck(ctx context.Context, req *githubdpb.WriteAgentCheckRequest) (*githubdpb.AgentGitHubResultResponse, error) {
	return s.agentResult("WriteAgentCheck", func(svc AgentResultService) (AgentResult, error) {
		return svc.WriteAgentCheck(ctx, targetFromPB(req.GetTarget()), req.GetName(),
			api.AgentCheck{Conclusion: req.GetConclusion(), Title: req.GetTitle(), Summary: req.GetSummary()})
	})
}

// OpenAgentPullRequest serves the RPC of the same name.
func (s *Server) OpenAgentPullRequest(ctx context.Context, req *githubdpb.OpenAgentPullRequestRequest) (*githubdpb.AgentGitHubResultResponse, error) {
	return s.openAgentPullRequest(ctx, "OpenAgentPullRequest", req, false)
}

// OpenAgentDraftPullRequest serves the RPC of the same name.
func (s *Server) OpenAgentDraftPullRequest(ctx context.Context, req *githubdpb.OpenAgentPullRequestRequest) (*githubdpb.AgentGitHubResultResponse, error) {
	return s.openAgentPullRequest(ctx, "OpenAgentDraftPullRequest", req, true)
}

func (s *Server) openAgentPullRequest(ctx context.Context, op string, req *githubdpb.OpenAgentPullRequestRequest, draft bool) (*githubdpb.AgentGitHubResultResponse, error) {
	pr := AgentPullRequest{Branch: req.GetBranch(), Title: req.GetTitle(), Body: req.GetBody(), Base: req.GetBaseBranch(), Draft: draft}
	for _, f := range req.GetFiles() {
		pr.Files = append(pr.Files, AgentFileChange{Path: f.GetPath(), Mode: f.GetMode(), Content: f.GetContent(), Deleted: f.GetDeleted()})
	}
	return s.agentResult(op, func(svc AgentResultService) (AgentResult, error) {
		return svc.OpenAgentPullRequest(ctx, targetFromPB(req.GetTarget()), pr)
	})
}

func agentResultFrom(r *githubdpb.AgentGitHubResultResponse, err error) (AgentResult, error) {
	if err != nil {
		return AgentResult{}, err // keeps the gRPC status, as UpsertIssueComment does
	}
	if r.GetId() <= 0 {
		return AgentResult{}, status.Error(codes.Unknown, "githubdgrpc: githubd named no written object")
	}
	return AgentResult{ID: r.GetId(), URL: r.GetHtmlUrl()}, nil
}

// CreateAgentReview calls the RPC of the same name.
func (c *Client) CreateAgentReview(ctx context.Context, t AgentTarget, review api.AgentReview) (AgentResult, error) {
	req := &githubdpb.CreateAgentReviewRequest{Target: t.pb(), Body: review.Body}
	for _, r := range review.Comments {
		req.Comments = append(req.Comments, &githubdpb.AgentReviewComment{Path: r.Path, Line: int32(r.Line), //nolint:gosec // bounded by GitHub's file sizes; githubd checks it
			StartLine: int32(r.StartLine), Side: r.Side, Body: r.Body}) //nolint:gosec // as above
	}
	return agentResultFrom(c.cli.CreateAgentReview(ctx, req))
}

// WriteAgentCheck calls the RPC of the same name.
func (c *Client) WriteAgentCheck(ctx context.Context, t AgentTarget, name string, check api.AgentCheck) (AgentResult, error) {
	return agentResultFrom(c.cli.WriteAgentCheck(ctx, &githubdpb.WriteAgentCheckRequest{Target: t.pb(), Name: name,
		Conclusion: check.Conclusion, Title: check.Title, Summary: check.Summary}))
}

// OpenAgentPullRequest calls the RPC of the same name, or the one for drafts.
func (c *Client) OpenAgentPullRequest(ctx context.Context, t AgentTarget, pr AgentPullRequest) (AgentResult, error) {
	req := &githubdpb.OpenAgentPullRequestRequest{Target: t.pb(), Branch: pr.Branch, Title: pr.Title, Body: pr.Body, BaseBranch: pr.Base}
	for _, f := range pr.Files {
		req.Files = append(req.Files, &githubdpb.AgentFileChange{Path: f.Path, Mode: f.Mode, Content: f.Content, Deleted: f.Deleted})
	}
	if pr.Draft {
		return agentResultFrom(c.cli.OpenAgentDraftPullRequest(ctx, req))
	}
	return agentResultFrom(c.cli.OpenAgentPullRequest(ctx, req))
}
