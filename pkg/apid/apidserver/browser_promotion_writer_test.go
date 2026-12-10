// adr: 644 — verified MCP promotion and resource policy.
package apidserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/apid/managedpg"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestMCPBrowserPromotionApprovalRejectsReplacedWriterRun(t *testing.T) {
	ctx := t.Context()
	srv, store := apidserver.NewCLIAuthTestServerForTest(t)
	acct, err := store.CreateAccount(ctx, "writer-reviewer@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	const repo, root = "example/shop", "apps/checkout"
	project, err := store.CreateProject(ctx, state.Project{
		AccountID: acct.ID, Slug: "shop", ProductionBranch: "main", ScanSource: state.ProjectScanSourceCompose,
	})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{
		AccountID: acct.ID, ProjectID: project.ID, Slug: "shop-checkout", WorkloadName: "checkout",
		RootDir: root, Type: state.AppTypeApp, Status: state.AppActive,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{
		AccountID: acct.ID, ProjectID: project.ID, Slug: "staging",
	}); err != nil {
		t.Fatal(err)
	}
	binding := state.GitHubBinding{
		AppID: app.ID, AccountID: acct.ID, BindingID: "9926f622-5923-4b47-b5f6-b1a645274070",
		RepoFullName: repo, OwnerID: 2, RepoID: 3, InstallID: 4, ProductionBranch: "main",
	}
	if err := store.UpsertGithubInstallBinding(ctx, binding); err != nil {
		t.Fatal(err)
	}
	manifest := api.ProjectPromotionPostgresWriterEvidence{
		SchemaVersion: 1, App: app.Slug, PR: 42, Migration: root + "/migrations/042.sql",
		BaseSHA: strings.Repeat("a", 40), HeadSHA: strings.Repeat("b", 40),
	}
	for scope, commit := range map[string]string{"staging": manifest.HeadSHA, "production": manifest.BaseSHA} {
		d, err := store.CreateDeployment(ctx, state.Deployment{
			AppID: app.ID, Scope: scope, Status: state.DeployPending, Kind: state.DeploymentKindGitHub,
			CommitSHA: commit, SourceSHA256: commit, SourceRoot: root, SourceURL: "github://" + repo + "@" + commit,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.SetDeploymentRootfs(ctx, d.ID, "/rootfs/"+scope, "apps/"+scope+".ext4", 42); err != nil {
			t.Fatal(err)
		}
		if err := store.MarkDeploymentLive(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
	}

	rollout, err := managedpg.ParseRollout("writer_rehearsal", "*")
	if err != nil {
		t.Fatal(err)
	}
	const originalRun = "3226f622-5923-4b47-b5f6-b1a645274070"
	run := originalRun
	var lookupErr error
	srv.SetRetainedPostgresWriterForTest(rollout,
		func(_ context.Context, gotApp state.App, gotBinding state.GitHubBinding, pr int64, base, head string) (api.PostgresMigrationPullRequest, error) {
			if gotApp.ID != app.ID || gotBinding.BindingID != binding.BindingID || pr != manifest.PR || base != manifest.BaseSHA || head != manifest.HeadSHA {
				t.Fatalf("writer lookup widened the reviewed selection: %s #%d %s..%s", gotApp.ID, pr, base, head)
			}
			if lookupErr != nil {
				return api.PostgresMigrationPullRequest{}, lookupErr
			}
			smoke := &api.PostgresMigrationSmoke{Status: "passed"}
			return api.PostgresMigrationPullRequest{
				App: app.Slug, PR: pr, BaseSHA: base, HeadSHA: head, AppRoot: root, Status: "passed",
				Run: &api.PostgresMigrationRehearsal{
					RunID: run, BaseSHA: base, HeadSHA: head, Status: "passed", Step: "complete",
					BaseSmoke: smoke, HeadSmoke: smoke, TestedPostgresMajor: 16,
				},
				WriterCompatibility: &api.PostgresMigrationWriterCompatibility{
					Status: "passed", Code: postgresrehearsal.WriterGatePassed, Path: manifest.Migration,
					FixturePath: root + "/rehearsal/writers/042.json", RunID: postgresrehearsal.WriterRehearsalID(run), PostgresMajor: 16,
					Cases: []api.PostgresMigrationWriterCase{{PostgresMigrationWriterCaseResult: api.PostgresMigrationWriterCaseResult{
						Name: "private-writer-case", Status: "passed", Code: "writer_case_passed", RowsAffected: 1,
					}}},
				},
			}, nil
		})

	token, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateAPIKey(ctx, acct.ID, hash, "writer-review", []string{
		api.ScopeAppsRead, api.ScopeDeployWrite, api.ScopeManagedPostgresRead,
	}); err != nil {
		t.Fatal(err)
	}
	const prefix = "/v1/projects/shop/environments/production/"
	apiCall := func(method, path string, input any) *httptest.ResponseRecorder {
		t.Helper()
		var payload []byte
		if input != nil {
			payload, err = json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
		}
		r := httptest.NewRequest(method, prefix+path, bytes.NewReader(payload))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		return w
	}
	rawManifest, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	query := url.Values{"from": {"staging"}, "postgres_writer_evidence": {string(rawManifest)}}
	response := apiCall(http.MethodGet, "promotion-preview?"+query.Encode(), nil)
	var preview api.ProjectEnvironmentPromotionPreviewResponse
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &preview) != nil ||
		preview.PostgresWriter == nil || !preview.PostgresWriter.EnforcedAtPromotion {
		t.Fatalf("writer preview=%d %s", response.Code, response.Body.String())
	}
	response = apiCall(http.MethodPost, "approval-requests", api.BrowserPromotionApprovalRequest{
		PromotionToken: preview.PromotionToken, Reason: "Review staged checkout migration",
	})
	var review api.BrowserPromotionApprovalResponse
	if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &review) != nil {
		t.Fatalf("request review=%d %s", response.Code, response.Body.String())
	}
	session := srv.IssueBrowserSessionCookieForTest(t, acct.Email)
	page := httptest.NewRequest(http.MethodGet, review.ReviewURL, nil)
	page.AddCookie(session)
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, page)
	html := w.Body.String()
	for _, want := range []string{"PostgreSQL writer evidence", "writer_cases_passed", manifest.App, "#42", manifest.Migration, manifest.BaseSHA, manifest.HeadSHA} {
		if w.Code != http.StatusOK || !strings.Contains(html, want) {
			t.Fatalf("review lacks %q: %d %s", want, w.Code, html)
		}
	}
	for _, private := range []string{review.ExchangeCode, "private-writer-case", postgresrehearsal.WriterRehearsalID(originalRun)} {
		if strings.Contains(html, private) {
			t.Fatalf("review exposed private writer or exchange evidence: %q", private)
		}
	}
	csrfField := regexp.MustCompile(`name="csrf_token" value="([^"]+)"`).FindStringSubmatch(html)
	var csrfCookie *http.Cookie
	for _, cookie := range w.Result().Cookies() {
		if cookie.Name == middleware.CookieNameAuthenticated {
			csrfCookie = cookie
		}
	}
	if len(csrfField) != 2 || csrfCookie == nil {
		t.Fatal("passing review did not issue the authorization form")
	}

	submit := func() *httptest.ResponseRecorder {
		form := url.Values{"approval": {review.Ticket}, "csrf_token": {csrfField[1]}}
		r := httptest.NewRequest(http.MethodPost, "/cli-auth", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.AddCookie(session)
		r.AddCookie(csrfCookie)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		return w
	}
	exchange := api.BrowserPromotionApprovalExchange{Ticket: review.Ticket, ExchangeCode: review.ExchangeCode}
	assertExchangeProblem := func(status int, code string) {
		t.Helper()
		w := apiCall(http.MethodPost, "approval-requests/exchange", exchange)
		var problem api.Problem
		if w.Code != status || json.Unmarshal(w.Body.Bytes(), &problem) != nil || problem.Code != code || strings.Contains(w.Body.String(), "approval_token") {
			t.Fatalf("approval exchange=%d %s, want %d %s", w.Code, w.Body.String(), status, code)
		}
	}

	lookupErr = errors.New("private datastore failure")
	w = submit()
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "Reload review") ||
		strings.Contains(w.Body.String(), "private datastore failure") || strings.Contains(w.Body.String(), "Approve this promotion") {
		t.Fatalf("retryable review=%d %s", w.Code, w.Body.String())
	}
	assertExchangeProblem(http.StatusServiceUnavailable, api.CodePromotionPostgresWriterUnavailable)

	lookupErr = nil
	run = "4226f622-5923-4b47-b5f6-b1a645274070"
	w = submit()
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "postgres_writer_run_changed") ||
		!strings.Contains(w.Body.String(), "Ask the agent for a new plan") || strings.Contains(w.Body.String(), "Approve this promotion") {
		t.Fatalf("stale review=%d %s", w.Code, w.Body.String())
	}
	assertExchangeProblem(http.StatusConflict, api.CodePromotionPostgresWriterNeedsReview)
	run = originalRun
	assertExchangeProblem(http.StatusNotFound, api.CodeBrowserApprovalPending)
}
