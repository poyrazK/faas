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
func (s *server) issueToFix(w http.ResponseWriter, r *http.Request, acct state.Account) (agents.IssueToFix, *agents.Handler, bool) {
	app, detail, ok := s.issueToExplain(w, r, acct)
	if !ok {
		return agents.IssueToFix{}, nil, false
	}
	h, ok := s.agentHandlers(w)
	repo := s.issueRepository(r.Context(), acct, app)
	return agents.IssueToFix{AppID: app.ID, AppSlug: app.Slug, IDs: issueGroupIDs(detail), Browser: issueHasBrowserEvidence(detail),
		Repository: repo.name, InstallationID: repo.installationID, Branch: repo.branch}, h, ok
}

func (s *server) createIssueFix(w http.ResponseWriter, r *http.Request, acct state.Account) {
	issue, h, ok := s.issueToFix(w, r, acct)
	if ok && issue.Browser {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "issue_fix_browser_evidence", "No draft fix for browser errors",
			"anyone who opens the page can send a browser error, so an agent does not change code because of one"))
		return
	}
	if ok {
		h.CreateIssueFix(w, r, acct, issue)
	}
}

func (s *server) listIssueFixes(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if issue, h, ok := s.issueToFix(w, r, acct); ok {
		h.ListIssueFixes(w, r, acct, issue)
	}
}

func (s *server) getIssueFix(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if issue, h, ok := s.issueToFix(w, r, acct); ok {
		h.GetIssueFix(w, r, acct, issue, r.PathValue("id"))
	}
}

func (s *server) openIssueFixPullRequest(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if issue, h, ok := s.issueToFix(w, r, acct); ok {
		h.OpenIssueFixPullRequest(w, r, acct, issue, r.PathValue("id"))
	}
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
		Objects: func(ctx context.Context, t githubdgrpc.AgentTarget, paths []string) (map[string]string, error) {
			source, ok := s.githubd.(githubdgrpc.AgentSourceService)
			if !ok {
				return nil, status.Error(codes.Unimplemented, "githubd cannot read a commit's files")
			}
			return source.AgentSourceBlobs(ctx, t, paths)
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
