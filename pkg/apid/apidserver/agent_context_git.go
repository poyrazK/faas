package apidserver

import (
	"context"
	"errors"
	"io"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	agentcontextsapi "github.com/onebox-faas/faas/pkg/apid/agentcontexts"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

// runAgentContextGitSync syncs context packages with the branches they
// follow (ADR-20261218233807 amendment 10). Every replica runs it; leases
// keep them apart.
func (s *server) runAgentContextGitSync(ctx context.Context) {
	w := s.agentContextGitWorker()
	if w == nil {
		return
	}
	if checks, ok := s.agentContexts.Store.(agentcontextsapi.CheckStore); ok {
		w.Checks = checks
		go agentcontextsapi.RunChecks(ctx, checks, s.log)
	}
	w.Run(ctx)
}

// agentContextGitWorker is nil where the store or githubd cannot serve it.
func (s *server) agentContextGitWorker() *agentcontextsapi.GitWorker {
	if s.agentContexts == nil || s.githubd == nil {
		return nil
	}
	st, ok := s.agentContexts.Store.(agentcontextsapi.GitWorkStore)
	changes, ok1 := s.githubd.(githubdgrpc.CIChangedFilesService)
	comments, ok2 := s.githubd.(githubdgrpc.IssueCommentService)
	branches, ok3 := s.githubd.(interface {
		GetBranchHead(context.Context, string, int64, string, string) (string, bool, error)
	})
	bases, ok4 := s.githubd.(githubdgrpc.MergeBaseService)
	pulls, ok5 := s.githubd.(githubdgrpc.CIPullRequestService)
	if !ok || !ok1 || !ok2 || !ok3 || !ok4 || !ok5 {
		s.log.Warn("agent contexts: git sync is off; the store or the githubd client cannot serve it")
		return nil
	}
	w := &agentcontextsapi.GitWorker{Store: st, Log: s.log, Allowed: s.agentContextsAllowed}
	w.Repos = agentcontextsapi.GitRepositories{
		Head:      branches.GetBranchHead,
		Archive:   s.agentContextArchive,
		MergeBase: bases.GetMergeBase,
		Changes: func(ctx context.Context, accountID string, installationID int64, repository, base, head string) (agentcontextsapi.ChangedPaths, error) {
			c, err := changes.GetCIChangedFiles(ctx, accountID, installationID, repository, base, head)
			out := agentcontextsapi.ChangedPaths{MergeBase: c.MergeBaseSHA}
			for _, f := range c.Files {
				out.Paths = append(out.Paths, f.Path)
				if f.PreviousPath != "" {
					out.Paths = append(out.Paths, f.PreviousPath)
				}
			}
			return out, err
		},
		PullRequest: func(ctx context.Context, accountID string, installationID int64, repository string, number int64) (agentcontextsapi.PullRequestHead, error) {
			pr, err := pulls.GetCIPullRequest(ctx, accountID, installationID, repository, number)
			return agentcontextsapi.PullRequestHead{Open: pr.State == "open", BaseBranch: pr.BaseBranch, Commit: pr.HeadSHA}, err
		},
		Comment: func(ctx context.Context, accountID string, installationID int64, repository string, number int64, marker, body string) error {
			_, err := comments.UpsertIssueComment(ctx, accountID, installationID, repository, number, marker, body)
			return err
		},
	}
	return w
}

// agentContextPublisher opens pull requests with githubd's agent results
// (ADR-20261218233807 amendment 12).
func (s *server) agentContextPublisher() *agentcontextsapi.GitPublisher {
	results, ok := s.githubd.(githubdgrpc.AgentResultService)
	if !ok {
		return nil
	}
	w := s.agentContextGitWorker()
	if w == nil {
		return nil
	}
	return &agentcontextsapi.GitPublisher{Worker: w, Open: func(ctx context.Context, accountID string, src api.AgentContextGitSource, pr agentcontextsapi.PullRequest) (api.AgentContextPullRequest, error) {
		req := githubdgrpc.AgentPullRequest{Branch: pr.Branch, Title: pr.Title, Body: pr.Body, Base: pr.Base}
		for _, f := range pr.Files {
			mode := agentrunproto.ModeFile
			if f.Executable {
				mode = agentrunproto.ModeExecutable
			}
			req.Files = append(req.Files, githubdgrpc.AgentFileChange{Path: f.Path, Mode: mode, Content: f.Content, Deleted: f.Deleted})
		}
		out, err := results.OpenAgentPullRequest(ctx, githubdgrpc.AgentTarget{AccountID: accountID, InstallationID: src.InstallationID,
			Repository: src.Repository, Commit: pr.Commit, Marker: pr.Marker}, req)
		return api.AgentContextPullRequest{Number: out.ID, URL: out.URL}, err
	}}
}

func (s *server) agentContextArchive(ctx context.Context, accountID string, installationID int64, repository, commit string, max int64) (io.ReadCloser, func() bool, error) {
	res, err := s.githubd.StreamSourceRef(ctx, accountID, installationID, repository, commit, max)
	if err != nil {
		return nil, nil, err
	}
	if res == nil || res.Body == nil {
		return nil, nil, errors.New("githubd returned no archive")
	}
	return res.Body, func() bool { return res.Stats != nil && res.Stats.Truncated }, nil
}

// agentContextsAllowed decides the capability for work that no request
// carries. Only an active account's packages are synced.
func (s *server) agentContextsAllowed(ctx context.Context, accountID string) (bool, error) {
	acct, err := s.store.AccountByID(ctx, accountID)
	if errors.Is(err, state.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return acct.Status == state.AccountActive && s.capabilityEnabledFor("agent-contexts", acct, state.App{}), nil
}
