// adr: 20261225190000 — release notes.
package apidserver

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/releasediff"
	"github.com/onebox-faas/faas/pkg/apid/releasenotes"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

func (s *server) registerReleaseNotesRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/deployments/{id}/release-notes", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getReleaseNotes)))
	mux.HandleFunc("GET /v1/deployments/{id}/release-notes/summary", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getReleaseNotesSummary)))
	// A summary spends the account's AI allowance, so reading is not enough.
	mux.HandleFunc("POST /v1/deployments/{id}/release-notes/summary", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createReleaseNotesSummary)))))
}

// releaseNotesPair is a release and the one its notes start from; From is nil
// for a first release.
type releaseNotesPair struct {
	App      state.App
	From     *state.Deployment
	To       state.Deployment
	Baseline api.ReleaseDiffBaseline
}

func (s *server) loadReleaseNotesPair(w http.ResponseWriter, r *http.Request, acct state.Account, against string) (releaseNotesPair, bool) {
	to, app, ok := s.loadCanaryDeployment(w, r, acct)
	if !ok {
		return releaseNotesPair{}, false
	}
	from, baseline, problem := s.releaseDiffBase(r.Context(), app, to, strings.TrimSpace(against), "")
	if problem != nil {
		api.WriteProblem(w, problem)
		return releaseNotesPair{}, false
	}
	return releaseNotesPair{App: app, From: from, To: to, Baseline: baseline}, true
}

// getReleaseNotes serves GET /v1/deployments/{id}/release-notes[?against=].
func (s *server) getReleaseNotes(w http.ResponseWriter, r *http.Request, acct state.Account) {
	pair, ok := s.loadReleaseNotesPair(w, r, acct, r.URL.Query().Get("against"))
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.withReleaseNotesSummary(r.Context(), pair, s.releaseNotes(r.Context(), acct, pair)))
}

// withReleaseNotesSummary adds the AI summary someone asked for, if any.
func (s *server) withReleaseNotesSummary(ctx context.Context, pair releaseNotesPair, notes api.ReleaseNotes) api.ReleaseNotes {
	store, ok := optional.As[state.ReleaseNotesStore](s.store)
	if !ok || pair.From == nil {
		return notes
	}
	summary, err := store.LatestReleaseNoteSummary(ctx, pair.To.ID, pair.From.ID, true)
	switch {
	case err == nil:
		notes.Summary = &summary.ReleaseNotesSummary
	case !errors.Is(err, state.ErrNotFound):
		logCustomerFailure(s.log, "read release notes summary", err)
	}
	return notes
}

// releaseNotes gathers the facts. Commits that cannot be read leave a note.
func (s *server) releaseNotes(ctx context.Context, acct state.Account, pair releaseNotesPair) api.ReleaseNotes {
	notes := api.ReleaseNotes{App: pair.App.Slug, Commits: []api.ReleaseNotesCommit{}, PullRequests: []api.ReleaseNotesPullRequest{}, Authors: []string{}}
	if pair.From == nil {
		if diff, ok := s.retainedActivationDiff(ctx, pair.App, pair.To, pair.Baseline); ok {
			notes.Changes = diff
		} else {
			notes.Changes = s.computeReleaseDiff(ctx, pair.App, nil, pair.To, pair.Baseline, false, nil)
		}
		notes.CommitsNote = "there is no earlier release to compare with"
		return notes
	}
	notes.Changes = s.computeReleaseDiff(ctx, pair.App, pair.From, pair.To, pair.Baseline, true, nil)
	if pair.From.CommitSHA != "" && pair.From.CommitSHA == pair.To.CommitSHA {
		notes.CommitsKnown = true
		return notes
	}
	repository, installation, note := s.releaseNotesRepository(ctx, acct, pair)
	if note != "" {
		notes.CommitsNote = note
		return notes
	}
	if err := s.fillReleaseCommits(ctx, acct, pair, repository, installation, &notes); err != nil {
		notes.CommitsNote = releasenotes.GitHubUnavailable
		if errors.Is(err, githubd.ErrCommitsNotFound) {
			notes.CommitsNote = "GitHub no longer has one of these commits, or the Gregale GitHub App cannot read the repository"
		} else {
			logCustomerFailure(s.log, "read release commits", err)
		}
	}
	return notes
}

// releaseNotesRepository names the repository both releases came from. Only
// the project's own connected repository is read: an installation may reach
// others the caller has no business with.
func (s *server) releaseNotesRepository(ctx context.Context, acct state.Account, pair releaseNotesPair) (string, int64, string) {
	repository, ok := releasediff.CompareRepository(pair.From.SourceURL, pair.To.SourceURL, pair.From.CommitSHA, pair.To.CommitSHA)
	if !ok {
		return "", 0, "these releases were not both deployed from one GitHub repository"
	}
	const unconnected = "the releases' GitHub repository is not connected to this project"
	if pair.App.ProjectID == "" {
		return "", 0, unconnected
	}
	project, err := s.store.ProjectByID(ctx, pair.App.ProjectID)
	if err != nil || project.AccountID != acct.ID || project.InstallID <= 0 || !strings.EqualFold(project.RepoFullName, repository) {
		return "", 0, unconnected
	}
	return project.RepoFullName, project.InstallID, ""
}

func (s *server) fillReleaseCommits(ctx context.Context, acct state.Account, pair releaseNotesPair, repository string, installation int64, notes *api.ReleaseNotes) error {
	ctx, cancel := context.WithTimeout(ctx, api.ReleaseNotesCompareTimeoutSecs*time.Second)
	defer cancel()
	token, _, err := s.githubd.MintInstallationToken(ctx, acct.ID, installation)
	if err != nil {
		return err
	}
	compare := s.compareCommits
	if compare == nil {
		compare = releasenotes.GitHubCompare
	}
	added, err := compare(ctx, token, repository, pair.From.CommitSHA, pair.To.CommitSHA)
	if err != nil {
		return err
	}
	var removed []githubd.ComparedCommit
	if added.Behind > 0 {
		back, err := compare(ctx, token, repository, pair.To.CommitSHA, pair.From.CommitSHA)
		if err != nil {
			return err
		}
		removed = back.Commits
	}
	releasenotes.Fill(notes, repository, added, removed)
	return nil
}

// getReleaseNotesSummary serves the newest summary without asking GitHub, so
// a client can poll it.
func (s *server) getReleaseNotesSummary(w http.ResponseWriter, r *http.Request, acct state.Account) {
	pair, ok := s.loadReleaseNotesPair(w, r, acct, r.URL.Query().Get("against"))
	if !ok {
		return
	}
	store, ok := optional.As[state.ReleaseNotesStore](s.store)
	if !ok || pair.From == nil {
		s.notFound(w, "this release has no summary")
		return
	}
	summary, err := store.LatestReleaseNoteSummary(r.Context(), pair.To.ID, pair.From.ID, false)
	switch {
	case errors.Is(err, state.ErrNotFound):
		s.notFound(w, "this release has no summary")
	case err != nil:
		s.releaseNotesFailure(w, "read release notes summary", err)
	default:
		writeJSON(w, http.StatusOK, summary.ReleaseNotesSummary)
	}
}

// createReleaseNotesSummary asks a model to summarize the commits. The worker
// in outboundd writes the text.
func (s *server) createReleaseNotesSummary(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.CreateReleaseNotesSummaryRequest
	if r.ContentLength != 0 && !decodeJSONLimit(w, r, &req, 4<<10) {
		return
	}
	pair, ok := s.loadReleaseNotesPair(w, r, acct, req.Against)
	if !ok {
		return
	}
	store, ok := optional.As[state.ReleaseNotesStore](s.store)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("release summaries are unavailable"))
		return
	}
	notes := s.releaseNotes(r.Context(), acct, pair)
	if len(notes.Commits)+len(notes.RemovedCommits) == 0 {
		detail := "there are no commits between these releases to summarize"
		if notes.CommitsNote != "" {
			detail = "the commits between these releases are not available: " + notes.CommitsNote
		}
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeReleaseNotesCommitsUnavailable, "No commits to summarize", detail))
		return
	}
	model, problem, err := releasenotes.ChooseModel(r.Context(), store, s.releaseNotesModels(acct), acct.ID, req.IntegrationID, req.Model)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if err != nil {
		s.releaseNotesFailure(w, "choose release notes model", err)
		return
	}
	regenerate := req.Regenerate || releaseNotesModelChanged(r.Context(), store, pair, req)
	s.requestReleaseNotesSummary(w, r, acct, store, state.ReleaseNoteSummary{AccountID: acct.ID, DeploymentID: pair.To.ID, BaselineID: pair.From.ID,
		IntegrationID: model.IntegrationID, Facts: releasenotes.SummaryInput(notes), ReleaseNotesSummary: api.ReleaseNotesSummary{Model: model.Model}}, regenerate)
}

// releaseNotesModelChanged reports whether the caller named a model or an
// integration that did not write the finished summary: they get a new one, not
// the other model's text.
func releaseNotesModelChanged(ctx context.Context, store state.ReleaseNotesStore, pair releaseNotesPair, req api.CreateReleaseNotesSummaryRequest) bool {
	if req.Model == "" && req.IntegrationID == "" {
		return false
	}
	ready, err := store.LatestReleaseNoteSummary(ctx, pair.To.ID, pair.From.ID, true)
	return err == nil && ready.State == api.ReleaseNotesSummaryReady &&
		(req.Model != "" && ready.Model != req.Model || req.IntegrationID != "" && !strings.EqualFold(ready.IntegrationID, req.IntegrationID))
}

func (s *server) requestReleaseNotesSummary(w http.ResponseWriter, r *http.Request, acct state.Account, store state.ReleaseNotesStore, in state.ReleaseNoteSummary, regenerate bool) {
	out, created, err := store.RequestReleaseNoteSummary(r.Context(), in, regenerate, api.ReleaseNotesSummariesPerDay[acct.Plan.PlanIndex()])
	if err != nil {
		if p := releasenotes.SummaryProblem(err, acct.Plan); p != nil {
			api.WriteProblem(w, p)
			return
		}
		s.releaseNotesFailure(w, "request release notes summary", err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusAccepted
		if s.audit != nil {
			s.audit.Emit(r.Context(), "release_notes.summary_requested", &acct.ID, map[string]any{"summary_id": out.ID,
				"deployment_id": out.DeploymentID, "baseline_id": out.BaselineID, "model": out.Model})
		}
	}
	writeJSON(w, status, out.ReleaseNotesSummary)
}

func (s *server) releaseNotesModels(acct state.Account) releasenotes.Models {
	if s.gregaleModels.Store == nil || s.gregaleModels.Enabled == nil || !s.gregaleModels.Enabled(acct) {
		return nil
	}
	return s.gregaleModels.Store
}

func (s *server) releaseNotesFailure(w http.ResponseWriter, operation string, err error) {
	logCustomerFailure(s.log, operation, err)
	api.WriteProblem(w, api.ErrInternal("Gregale could not prepare the release notes summary.").WithHint("Retry in a moment."))
}
