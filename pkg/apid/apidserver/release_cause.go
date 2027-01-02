// adr: 20270101150000 — which change broke a release, and its revert.
package apidserver

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/releasecause"
	"github.com/onebox-faas/faas/pkg/apid/releasenotes"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

func (s *server) registerReleaseCauseRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/deployments/{id}/release-cause", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getReleaseCause)))
	// A revert writes to the customer's repository, so reading is not enough.
	mux.HandleFunc("POST /v1/deployments/{id}/release-cause/revert", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.openReleaseRevert)))))
}

func (s *server) releaseCauseService() releasecause.Service {
	out := releasecause.Service{Store: s.store, GitHub: releasecause.LiveGitHub(), Now: timeNow}
	out.Issues, _ = optional.As[state.ReleaseCauseStore](s.store)
	out.Rollbacks, _ = optional.As[state.RollbackOutcomeStore](s.store)
	if s.releaseCauseGitHub != nil {
		out.GitHub = *s.releaseCauseGitHub
	}
	return out
}

// releaseCausePair loads the release and the one before it, if any.
func (s *server) releaseCausePair(w http.ResponseWriter, r *http.Request, acct state.Account) (releaseNotesPair, bool) {
	pair, ok := s.loadReleaseNotesPair(w, r, acct, "")
	if !ok {
		return pair, false
	}
	if problem := s.authorizeNamedApp(r, acct, pair.App); problem != nil {
		api.WriteProblem(w, problem)
		return pair, false
	}
	return pair, true
}

func (s *server) releaseCauseSource(ctx context.Context, acct state.Account, pair releaseNotesPair) (releasecause.Source, int64) {
	repository, installation, note := s.releaseNotesRepository(ctx, acct, pair)
	return releasecause.Source{Repository: repository, Note: note, Token: func(ctx context.Context) (string, error) {
		if s.githubd == nil {
			return "", errors.New("githubd is not configured")
		}
		token, _, err := s.githubd.MintInstallationToken(ctx, acct.ID, installation)
		return token, err
	}}, installation
}

// getReleaseCause serves GET /v1/deployments/{id}/release-cause.
func (s *server) getReleaseCause(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	pair, ok := s.releaseCausePair(w, r, acct)
	if !ok {
		return
	}
	if pair.From == nil {
		writeJSON(w, http.StatusOK, releasecause.First(pair.App, pair.To))
		return
	}
	source, _ := s.releaseCauseSource(r.Context(), acct, pair)
	diff := s.computeReleaseDiff(r.Context(), pair.App, pair.From, pair.To, pair.Baseline, true, nil)
	out, err := s.releaseCauseService().Explain(r.Context(), releasecause.Release{App: pair.App, From: *pair.From, To: pair.To, Diff: diff}, source)
	if err != nil {
		writeCustomerInternalProblem(w, r, s.log, "find the change that broke a release",
			"Gregale could not read this release's errors and requests.", "Retry in a moment.", err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// openReleaseRevert serves POST /v1/deployments/{id}/release-cause/revert.
func (s *server) openReleaseRevert(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.OpenReleaseRevertRequest
	if !decodeJSONLimit(w, r, &req, 4<<10) {
		return
	}
	if !ci.ValidCommitSHA(req.CommitSHA) {
		api.WriteProblem(w, api.ErrValidation("commit_sha must be a full commit ID"))
		return
	}
	pair, ok := s.releaseCausePair(w, r, acct)
	if !ok {
		return
	}
	if pair.From == nil {
		api.WriteProblem(w, releasecause.RevertProblem(releasecause.ErrNotInRelease))
		return
	}
	source, installation := s.releaseCauseSource(r.Context(), acct, pair)
	if source.Note != "" {
		api.WriteProblem(w, releasecause.Refused(source.Note))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.ReleaseRevertTimeoutSecs*time.Second)
	defer cancel()
	out, err := s.openRevert(ctx, acct, pair, source, installation, req.CommitSHA)
	if err != nil {
		logCustomerFailure(s.log, "open a release revert", err)
		api.WriteProblem(w, releasecause.RevertProblem(err))
		return
	}
	if s.audit != nil {
		s.audit.Emit(r.Context(), "release.revert_opened", &acct.ID, map[string]any{"deployment_id": pair.To.ID, "app_id": pair.App.ID,
			"commit_sha": out.CommitSHA, "repository": source.Repository, "number": out.PullRequest})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) openRevert(ctx context.Context, acct state.Account, pair releaseNotesPair, source releasecause.Source, installation int64, commit string) (api.ReleaseRevert, error) {
	results, ok := s.githubd.(githubdgrpc.AgentResultService)
	if !ok {
		return api.ReleaseRevert{}, errors.New(releasenotes.GitHubUnavailable)
	}
	token, err := source.Token(ctx)
	if err != nil {
		return api.ReleaseRevert{}, err
	}
	project, err := s.store.ProjectByID(ctx, pair.App.ProjectID)
	if err != nil {
		return api.ReleaseRevert{}, err
	}
	release := releasecause.Release{App: pair.App, From: *pair.From, To: pair.To}
	change, revert, err := s.releaseCauseService().Revert(ctx, release, source, token, project.ProductionBranch, commit)
	if err != nil {
		return api.ReleaseRevert{}, err
	}
	pr := releasecause.PullRequest(release, change, revert)
	opened, err := results.OpenAgentPullRequest(ctx, githubdgrpc.AgentTarget{AccountID: acct.ID, InstallationID: installation,
		Repository: source.Repository, Commit: revert.Head, Marker: "revert-" + change.Commit.SHA}, pr)
	if err != nil {
		return api.ReleaseRevert{}, err
	}
	return api.ReleaseRevert{CommitSHA: change.Commit.SHA, PullRequest: opened.ID, URL: opened.URL, Branch: pr.Branch, BaseBranch: revert.Branch}, nil
}
