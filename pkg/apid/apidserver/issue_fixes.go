// adr: 20261226173000
package apidserver

import (
	"context"
	"errors"
	"io"
	"net/http"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) registerIssueFixRoutes(mux *http.ServeMux) {
	const base = "/v1/apps/{slug}/issues/{issue_id}/fixes"
	mux.HandleFunc("POST "+base, s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createIssueFix)))))
	mux.HandleFunc("GET "+base, s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listIssueFixes)))
	mux.HandleFunc("GET "+base+"/{id}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getIssueFix)))
	mux.HandleFunc("POST "+base+"/{id}/pull-request", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.openIssueFixPullRequest))))
}

// issueToFix loads the caller's issue as explanations do.
func (s *server) issueToFix(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, agents.IssueToFix, *agents.Handler, bool) {
	app, detail, ok := s.issueToExplain(w, r, acct)
	if !ok {
		return app, agents.IssueToFix{}, nil, false
	}
	h, ok := s.agentHandlers(w)
	return app, agents.IssueToFix{AppID: app.ID, AppSlug: app.Slug, IDs: issueGroupIDs(detail)}, h, ok
}

func (s *server) createIssueFix(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if _, issue, h, ok := s.issueToFix(w, r, acct); ok {
		h.CreateIssueFix(w, r, acct, issue)
	}
}

func (s *server) listIssueFixes(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if _, issue, h, ok := s.issueToFix(w, r, acct); ok {
		h.ListIssueFixes(w, r, acct, issue)
	}
}

func (s *server) getIssueFix(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if _, issue, h, ok := s.issueToFix(w, r, acct); ok {
		h.GetIssueFix(w, r, acct, issue, r.PathValue("id"))
	}
}

func (s *server) openIssueFixPullRequest(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, issue, h, ok := s.issueToFix(w, r, acct)
	if !ok {
		return
	}
	repo := s.issueRepository(r.Context(), acct, app)
	h.OpenIssueFixPullRequest(w, r, acct, issue, r.PathValue("id"), repo.name, repo.branch)
}

// issueFixGitHub reads s.githubd on each call: it is set after the handlers.
func (s *server) issueFixGitHub() *agents.IssueFixGitHub {
	return &agents.IssueFixGitHub{
		Archive: func(ctx context.Context, accountID string, installationID int64, repository, commit string, max int64) (io.ReadCloser, func() bool, error) {
			if s.githubd == nil {
				return nil, nil, errors.New("githubd is not configured")
			}
			return s.agentContextArchive(ctx, accountID, installationID, repository, commit, max)
		},
		Open: func(ctx context.Context, t githubdgrpc.AgentTarget, pr githubdgrpc.AgentPullRequest) (githubdgrpc.AgentResult, error) {
			results, ok := s.githubd.(githubdgrpc.AgentResultService)
			if !ok {
				return githubdgrpc.AgentResult{}, status.Error(codes.Unimplemented, "githubd cannot open pull requests")
			}
			return results.OpenAgentPullRequest(ctx, t, pr)
		},
	}
}
