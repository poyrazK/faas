// adr: 20270101160000 — an agent that uses pull request previews.
package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/previewtest"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const previewTesterCapability = "preview-tester"

func (s *server) registerPreviewTesterRoutes(mux *http.ServeMux) {
	read := func(h accountHandler) http.HandlerFunc {
		return s.authLimited(s.requireScope(api.ScopesReadSurface...)(h))
	}
	admin := func(h accountHandler) http.HandlerFunc {
		return s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(h)))
	}
	deploy := func(h accountHandler) http.HandlerFunc {
		return s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(h)))
	}
	mux.HandleFunc("GET /v1/apps/{slug}/preview-tester", read(s.getPreviewTester))
	mux.HandleFunc("PUT /v1/apps/{slug}/preview-tester", admin(s.putPreviewTester))
	mux.HandleFunc("DELETE /v1/apps/{slug}/preview-tester", admin(s.deletePreviewTester))
	mux.HandleFunc("GET /v1/apps/{slug}/preview-tests", read(s.listPreviewTests))
	mux.HandleFunc("POST /v1/apps/{slug}/preview-tests", deploy(s.idempotent(s.createPreviewTest)))
	mux.HandleFunc("GET /v1/apps/{slug}/preview-tests/{id}", read(s.getPreviewTest))
	mux.HandleFunc("POST /v1/apps/{slug}/preview-tests/{id}/cancel", deploy(s.cancelPreviewTest))
	mux.HandleFunc("GET /v1/apps/{slug}/preview-tests/{id}/pictures/{picture}", read(s.getPreviewTestPicture))
}

// previewTesterApp loads the store and the production app in the path.
func (s *server) previewTesterApp(w http.ResponseWriter, r *http.Request, acct state.Account) (state.PreviewTesterStore, state.App, bool) {
	store, ok := optional.As[state.PreviewTesterStore](s.store)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("the preview tester is unavailable"))
		return nil, state.App{}, false
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	return store, app, ok
}

func (s *server) previewTesterFailure(w http.ResponseWriter, operation string, err error) {
	logCustomerFailure(s.log, operation, err)
	api.WriteProblem(w, api.ErrInternal("Gregale could not read or change the preview tester.").WithHint("Retry in a moment."))
}

// previewTesterAllowed reports whether acct may test previews of app now.
func (s *server) previewTesterAllowed(acct state.Account, app state.App) bool {
	return api.PreviewTesterEnabled[acct.Plan.PlanIndex()] && s.capabilityEnabledFor(previewTesterCapability, acct, app)
}

// previewTesterReady says whether this host can start browser runs and reach
// releases at their own addresses.
func (s *server) previewTesterReady() bool {
	return s.sandboxAPI.PreviewRunsReady() && hostidentity.DeploySuffix() != ""
}

func previewTesterSettings(t state.PreviewTester, app string) api.PreviewTester {
	return api.PreviewTester{App: app, Enabled: true, IntegrationID: t.IntegrationID, Model: t.Model, Tasks: append([]string{}, t.Tasks...), Automatic: t.Automatic,
		MaxSteps: t.MaxSteps, Logins: t.Logins, UpdatedBy: t.UpdatedBy, UpdatedAt: &t.UpdatedAt}
}

// getPreviewTester serves GET /v1/apps/{slug}/preview-tester.
func (s *server) getPreviewTester(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, app, ok := s.previewTesterApp(w, r, acct)
	if !ok {
		return
	}
	t, err := store.PreviewTester(r.Context(), app.ID)
	switch {
	case errors.Is(err, state.ErrNotFound):
		writeJSON(w, http.StatusOK, api.PreviewTester{App: app.Slug, Tasks: []string{}, Automatic: api.PreviewTesterOff})
	case err != nil:
		s.previewTesterFailure(w, "read preview tester", err)
	default:
		writeJSON(w, http.StatusOK, previewTesterSettings(t, app.Slug))
	}
}

// putPreviewTester serves PUT /v1/apps/{slug}/preview-tester.
func (s *server) putPreviewTester(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, app, ok := s.previewTesterApp(w, r, acct)
	if !ok {
		return
	}
	var req api.SetPreviewTesterRequest
	if !decodeJSONLimit(w, r, &req, 32<<10) {
		return
	}
	if err := req.Normalize(); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	t := state.PreviewTester{AppID: app.ID, AccountID: app.AccountID, IntegrationID: req.IntegrationID, Model: req.Model, Tasks: req.Tasks,
		Automatic: req.Automatic, MaxSteps: req.MaxSteps, Logins: req.Logins, UpdatedBy: releaseApprovalActorLabel(r, acct)}
	if p := s.previewTesterProblem(r.Context(), acct, app, t); p != nil {
		api.WriteProblem(w, p)
		return
	}
	saved, err := store.SetPreviewTester(r.Context(), t, time.Now())
	if err != nil {
		s.previewTesterFailure(w, "save preview tester", err)
		return
	}
	s.audit.Emit(r.Context(), "preview_tester.set", &acct.ID, appaccess.AuditData(r.Context(), map[string]any{"app": app.Slug, "integration": saved.IntegrationID,
		"model": saved.Model, "automatic": saved.Automatic, "max_steps": saved.MaxSteps, "logins": len(saved.Logins), "actor": saved.UpdatedBy}))
	writeJSON(w, http.StatusOK, previewTesterSettings(saved, app.Slug))
}

// previewTesterProblem refuses settings no test could run with.
func (s *server) previewTesterProblem(ctx context.Context, acct state.Account, app state.App, t state.PreviewTester) *api.Problem {
	switch {
	case !api.PreviewTesterEnabled[acct.Plan.PlanIndex()]:
		return api.ErrPlanPreviewTesterNotAllowed(acct.Plan)
	case !s.previewTesterReady():
		return api.ErrCapacity("the preview tester is not available on this platform yet")
	case app.PreviewOfSlug != "":
		return api.ErrValidation(fmt.Sprintf("%s is a preview itself; set the tester on %s", app.Slug, app.PreviewOfSlug))
	}
	// The address is only for the checks; no run starts here.
	body, err := previewtest.Request(t, t.Tasks, previewtest.PullRequest{}, "https://preview.example.com")
	if err != nil {
		return api.ErrValidation(err.Error())
	}
	return s.sandboxAPI.PreviewRunRefusal(ctx, acct, body)
}

// deletePreviewTester serves DELETE /v1/apps/{slug}/preview-tester.
func (s *server) deletePreviewTester(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, app, ok := s.previewTesterApp(w, r, acct)
	if !ok {
		return
	}
	if err := store.DeletePreviewTester(r.Context(), app.ID); err != nil && !errors.Is(err, state.ErrNotFound) {
		s.previewTesterFailure(w, "turn preview tester off", err)
		return
	}
	s.audit.Emit(r.Context(), "preview_tester.removed", &acct.ID, appaccess.AuditData(r.Context(), map[string]any{
		"app": app.Slug, "actor": releaseApprovalActorLabel(r, acct)}))
	w.WriteHeader(http.StatusNoContent)
}

// createPreviewTest serves POST /v1/apps/{slug}/preview-tests.
func (s *server) createPreviewTest(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, app, ok := s.previewTesterApp(w, r, acct)
	if !ok {
		return
	}
	var req api.CreatePreviewTestRequest
	if !decodeJSONLimit(w, r, &req, 16<<10) {
		return
	}
	if err := req.Normalize(); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	tester, err := store.PreviewTester(r.Context(), app.ID)
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.ErrPreviewTesterOff(app.Slug))
		return
	} else if err != nil {
		s.previewTesterFailure(w, "read preview tester", err)
		return
	}
	if p := s.previewTesterProblem(r.Context(), acct, app, tester); p != nil {
		api.WriteProblem(w, p)
		return
	}
	t, p := s.queuePreviewTest(r, acct, store, app, tester, req)
	if p != nil {
		api.WriteProblem(w, p)
		return
	}
	s.audit.Emit(r.Context(), "preview_test.requested", &acct.ID, appaccess.AuditData(r.Context(), map[string]any{
		"app": app.Slug, "test": t.ID, "pull_request": t.PullRequest, "actor": t.RequestedBy}))
	writeJSON(w, http.StatusAccepted, previewtest.View(t, app.Slug))
}

func (s *server) queuePreviewTest(r *http.Request, acct state.Account, store state.PreviewTesterStore, app state.App, tester state.PreviewTester, req api.CreatePreviewTestRequest) (state.PreviewTest, *api.Problem) {
	now := time.Now()
	release, err := store.LatestPullRequestPreview(r.Context(), app.ID, req.PullRequest, now)
	if errors.Is(err, state.ErrNotFound) {
		return state.PreviewTest{}, api.ErrPreviewNotServing(req.PullRequest)
	}
	var t state.PreviewTest
	if err == nil {
		tasks := req.Tasks
		if len(tasks) == 0 {
			tasks = tester.Tasks
		}
		t, err = store.CreatePreviewTest(r.Context(), state.PreviewTest{AppID: app.ID, AccountID: app.AccountID, PullRequest: req.PullRequest,
			DeploymentID: release.DeploymentID, CommitSHA: release.CommitSHA, Tasks: tasks, RequestedBy: releaseApprovalActorLabel(r, acct)}, now)
	}
	if errors.Is(err, state.ErrPreviewTestActive) {
		return t, api.ErrPreviewTestActive(req.PullRequest)
	}
	if err != nil {
		logCustomerFailure(s.log, "start preview test", err)
		return t, api.ErrInternal("Gregale could not start the test.").WithHint("Retry in a moment.")
	}
	return t, nil
}

// listPreviewTests serves GET /v1/apps/{slug}/preview-tests.
func (s *server) listPreviewTests(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, app, ok := s.previewTesterApp(w, r, acct)
	if !ok {
		return
	}
	number := 0
	if q := r.URL.Query().Get("pull_request"); q != "" {
		n, err := strconv.ParseInt(q, 10, 32)
		if err != nil || n < 1 {
			api.WriteProblem(w, api.ErrValidation("pull_request must be the number of a pull request"))
			return
		}
		number = int(n)
	}
	tests, err := store.PreviewTests(r.Context(), app.ID, number, api.PreviewTestListMax)
	if err != nil {
		s.previewTesterFailure(w, "list preview tests", err)
		return
	}
	out := api.PreviewTestList{Tests: make([]api.PreviewTest, 0, len(tests))}
	for _, t := range tests {
		out.Tests = append(out.Tests, previewtest.View(t, app.Slug))
	}
	writeJSON(w, http.StatusOK, out)
}

// loadPreviewTest loads the test in the path.
func (s *server) loadPreviewTest(w http.ResponseWriter, r *http.Request, acct state.Account) (state.PreviewTesterStore, state.App, state.PreviewTest, bool) {
	store, app, ok := s.previewTesterApp(w, r, acct)
	if !ok {
		return nil, app, state.PreviewTest{}, false
	}
	t, err := store.PreviewTest(r.Context(), app.ID, r.PathValue("id"))
	if errors.Is(err, state.ErrNotFound) {
		s.notFound(w, "no such preview test")
		return nil, app, t, false
	}
	if err != nil {
		s.previewTesterFailure(w, "read preview test", err)
		return nil, app, t, false
	}
	return store, app, t, true
}

// getPreviewTest serves GET /v1/apps/{slug}/preview-tests/{id}.
func (s *server) getPreviewTest(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if _, app, t, ok := s.loadPreviewTest(w, r, acct); ok {
		writeJSON(w, http.StatusOK, previewtest.View(t, app.Slug))
	}
}

// cancelPreviewTest serves POST /v1/apps/{slug}/preview-tests/{id}/cancel. A
// test that ended answers as it is.
func (s *server) cancelPreviewTest(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, app, before, ok := s.loadPreviewTest(w, r, acct)
	if !ok {
		return
	}
	actor := releaseApprovalActorLabel(r, acct)
	t, err := store.CancelPreviewTest(r.Context(), app.ID, before.ID, "cancelled by "+actor, time.Now())
	if errors.Is(err, state.ErrNotFound) {
		// It ended between the two reads, or before.
		s.getPreviewTest(w, r, acct)
		return
	}
	if err != nil {
		s.previewTesterFailure(w, "cancel preview test", err)
		return
	}
	if t.RunID != "" {
		if err := s.sandboxAPI.CancelPreviewRun(r.Context(), acct, t.SandboxID, t.RunID); err != nil {
			// The session's own lifetime still ends it.
			s.log.Warn("preview test: stop the browser run", "test", t.ID, "run", t.RunID, "err", err)
		}
	}
	s.audit.Emit(r.Context(), "preview_test.cancelled", &acct.ID, appaccess.AuditData(r.Context(), map[string]any{
		"app": app.Slug, "test": t.ID, "pull_request": t.PullRequest, "actor": actor}))
	writeJSON(w, http.StatusOK, previewtest.View(t, app.Slug))
}

// getPreviewTestPicture serves one screenshot the report names as JPEG.
func (s *server) getPreviewTestPicture(w http.ResponseWriter, r *http.Request, acct state.Account) {
	_, app, t, ok := s.loadPreviewTest(w, r, acct)
	if !ok {
		return
	}
	picture, err := strconv.Atoi(r.PathValue("picture"))
	if err != nil || picture < 1 || !slices.ContainsFunc(t.Report.Problems, func(p api.PreviewTestProblem) bool { return p.Picture == picture }) {
		s.notFound(w, "no such picture")
		return
	}
	if !s.sandboxAPI.PreviewRunsReady() {
		api.WriteProblem(w, api.ErrCapacity("pictures are unavailable on this control-plane host"))
		return
	}
	// The app's owner had the browser, whoever reads the report.
	owner, err := state.AppResourceAccount(r.Context(), s.store, app)
	if err != nil {
		s.previewTesterFailure(w, "read app owner", err)
		return
	}
	body, p := s.sandboxAPI.RunActionScreenshot(r.Context(), owner, t.SandboxID, picture, "", "")
	if p != nil {
		api.WriteProblem(w, p)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "image/jpeg")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, max-age=3600")
	_, _ = w.Write(body)
}

// runPreviewTests tests the previews of the apps that asked.
func (s *server) runPreviewTests(ctx context.Context) {
	store, ok := optional.As[state.PreviewTesterStore](s.store)
	if !ok || !s.previewTesterReady() {
		return
	}
	w := &previewtest.Worker{Store: struct {
		state.PreviewTesterStore
		visualCheckReader
	}{store, s.store}, Runs: s.sandboxAPI, Origin: s.mcpReadinessPreview, Allowed: s.previewTesterAllowed,
		Account: func(ctx context.Context, app state.App) (state.Account, error) {
			return state.AppResourceAccount(ctx, s.store, app)
		},
		PullRequest: s.previewPullRequest, ServerErrors: s.previewServerErrors, Comment: s.commentPreviewTest, Log: s.log, Now: time.Now}
	tick := time.NewTicker(api.PreviewTestIntervalSecs * time.Second)
	defer tick.Stop()
	for {
		w.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// previewRepository is the repository whose pull requests have previews of app.
func (s *server) previewRepository(ctx context.Context, app state.App) (string, int64, error) {
	if app.ProjectID == "" {
		return "", 0, previewtest.ErrNoRepository
	}
	project, err := s.store.ProjectByID(ctx, app.ProjectID)
	if err != nil {
		return "", 0, fmt.Errorf("read project: %w", err)
	}
	if project.RepoFullName == "" || project.InstallID == 0 {
		return "", 0, previewtest.ErrNoRepository
	}
	return project.RepoFullName, project.InstallID, nil
}

func (s *server) previewPullRequest(ctx context.Context, acct state.Account, app state.App, number int) (previewtest.PullRequest, error) {
	repository, installation, err := s.previewRepository(ctx, app)
	if err != nil {
		return previewtest.PullRequest{}, err
	}
	github, ok := s.githubd.(githubdgrpc.PullRequestDiffService)
	if !ok {
		return previewtest.PullRequest{}, errors.New("githubd cannot read pull requests")
	}
	pr, err := github.GetPullRequestDiff(ctx, githubdgrpc.PullRequestDiffQuery{AccountID: acct.ID, InstallationID: installation, Repository: repository,
		Number: int64(number), MaxDiffBytes: api.AgentPullRequestDiffMaxBytes})
	if err != nil {
		return previewtest.PullRequest{}, err
	}
	return previewtest.PullRequest{Title: pr.Title, Body: pr.Body, Files: previewtest.ChangedFiles(string(pr.Diff))}, nil
}

// previewServerErrors reads the routes of d that answered 5xx. The agent asks
// for the release itself, so requests pinned to a release count.
func (s *server) previewServerErrors(ctx context.Context, d state.Deployment, from, until time.Time) ([]api.PreviewServerError, error) {
	var app, deployment pgtype.UUID
	if err := errors.Join(app.Scan(d.AppID), deployment.Scan(d.ID)); err != nil {
		return nil, fmt.Errorf("read release ids: %w", err)
	}
	rows, err := s.store.RequestTelemetryErrorsByRoute(ctx, sqlc.RequestTelemetryErrorsByRouteParams{AppID: app, DeploymentID: deployment,
		ReceivedAt: pgtype.Timestamptz{Time: from, Valid: true}, ReceivedAt_2: pgtype.Timestamptz{Time: until, Valid: true}, Column5: false})
	if err != nil {
		return nil, err
	}
	out := []api.PreviewServerError{}
	for _, row := range rows {
		if row.ErrorRequests > 0 {
			out = append(out, api.PreviewServerError{Route: row.Route, Errors: row.ErrorRequests})
		}
	}
	slices.SortFunc(out, func(a, b api.PreviewServerError) int { return strings.Compare(a.Route, b.Route) })
	return out[:min(len(out), api.PreviewTestProblemsMax)], nil
}

func (s *server) commentPreviewTest(ctx context.Context, acct state.Account, app state.App, number int, marker, body string) (string, error) {
	repository, installation, err := s.previewRepository(ctx, app)
	if err != nil {
		return "", err
	}
	github, ok := s.githubd.(githubdgrpc.IssueCommentService)
	if !ok {
		return "", errors.New("githubd cannot write comments")
	}
	comment, err := github.UpsertIssueComment(ctx, acct.ID, installation, repository, int64(number), marker, body)
	return comment.URL, err
}
