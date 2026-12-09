//go:build !no_pg

package apidserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
	"github.com/onebox-faas/faas/pkg/oidc"
	"github.com/onebox-faas/faas/pkg/previewaccess"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/session"
	"github.com/onebox-faas/faas/pkg/sessioncookie"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestPreviewBrowserProbeUsesInheritedOpenAPI(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	account, err := store.CreateAccount(ctx, "browser-openapi@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	parent, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "browser-api", Type: state.AppTypeApp, Status: state.AppActive, RAMMB: 128})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := store.CreateApp(ctx, state.App{
		AccountID: account.ID, Slug: "pr-42-browser-api", PreviewOfSlug: parent.Slug, PreviewPrNumber: 42,
		Type: state.AppTypeApp, Status: state.AppActive, RAMMB: 128, OnlyAllowDeclaredRoutes: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	document := []byte(`{"openapi":"3.0.0","paths":{"/aaa/{id}":{"get":{}},"/beta":{"post":{}},"/zeta":{"get":{}},"/healthz":{"get":{}}}}`)
	if err := store.UpsertAppOpenAPIDoc(ctx, parent.ID, account.ID, document, 4, "3.0.0"); err != nil {
		t.Fatal(err)
	}
	s := &server{store: store}
	dep := state.Deployment{AppID: preview.ID, Scope: api.DefaultEnvScope}
	if path, err := s.previewBrowserProbePath(ctx, preview, dep, nil); err != nil || path != "/healthz" {
		t.Fatalf("inherited OpenAPI probe = %q, %v", path, err)
	}
	preview.DeclaredRoutes = []state.DeclaredRoute{{Path: "/ready", Methods: []string{http.MethodGet}}}
	if path, err := s.previewBrowserProbePath(ctx, preview, dep, nil); err != nil || path != "/ready" {
		t.Fatalf("explicit probe = %q, %v", path, err)
	}
}

func TestPrivatePreviewEnvironmentBrowserCheck(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.OpenMigrated(t)
	store := state.NewPgStore(pool)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	account, err := store.CreateAccount(ctx, "browser-proof@example.test", api.PlanPro)
	must(err)
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "browser-proof", ProductionBranch: "main"})
	must(err)
	policy := state.DefaultGitHubDeployPolicy(project.ID, account.ID)
	policy.PreviewBrowserSpec = "tests/preview.spec.ts"
	_, err = store.UpsertGitHubDeployPolicy(ctx, policy)
	must(err)
	create := func(slug string) (state.App, state.App) {
		t.Helper()
		parent, err := store.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: project.ID, Slug: slug, WorkloadName: slug,
			Type: state.AppTypeApp, Status: state.AppActive, RAMMB: 128})
		must(err)
		child, err := store.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: project.ID, Slug: "pr-42-" + slug, WorkloadName: slug,
			Type: state.AppTypeApp, Status: state.AppActive, RAMMB: 128, PreviewOfSlug: slug, PreviewPrNumber: 42,
			PreviewPrState: state.PreviewPrStateOpen, RequireAuthn: true})
		must(err)
		return parent, child
	}
	parent, frontend := create("browser-web")
	apiParent, backend := create("browser-api")
	enabled := true
	routes := []state.DeclaredRoute{
		{Path: "/items/{id}", Methods: []string{http.MethodGet}},
		{Path: "/submit", Methods: []string{http.MethodPost}},
		{Path: "/ready", Methods: []string{http.MethodGet}},
		{Path: "/catalog", Methods: []string{http.MethodGet}},
	}
	_, err = store.UpdateApp(ctx, apiParent.ID, state.UpdateAppParams{
		RequireAuthn: &enabled, SetRequireAuthn: true,
		OnlyAllowDeclaredRoutes: &enabled, SetOnlyAllowDeclaredRoutes: true,
		DeclaredRoutes: &routes, SetDeclaredRoutes: true,
	})
	must(err)
	backend, err = store.AppByID(ctx, backend.ID)
	must(err)
	if !previewBrowserAppEligible(backend) || !backend.OnlyAllowDeclaredRoutes || !slices.ContainsFunc(backend.DeclaredRoutes, func(route state.DeclaredRoute) bool {
		return route.Path == "/ready" && slices.Contains(route.Methods, http.MethodGet)
	}) {
		t.Fatal("preview did not inherit the production app's route policy")
	}
	head := strings.Repeat("a", 40)
	frontendHead := head
	specDigest := strings.Repeat("1", 64)
	repairRepo := os.Getenv("GREGALE_TEST_BROWSER_REPAIR_REPO")
	if repairRepo != "" {
		head = browserRepairGitHead(ctx, t, repairRepo, "HEAD")
		frontendHead = browserRepairGitHead(ctx, t, repairRepo, "HEAD^")
		spec, err := os.ReadFile(filepath.Join(repairRepo, policy.PreviewBrowserSpec))
		must(err)
		specDigest = fmt.Sprintf("%x", sha256.Sum256(spec))
	}
	set := state.PRPreviewSet{InstallationID: 77, RepoFullName: "octo/browser", PRNumber: 42,
		CommitSHA: head, RootAppID: frontend.ID, MemberAppIDs: []string{frontend.ID, backend.ID}}
	must(store.PutPRPreviewSet(ctx, set))
	if frontendHead != head {
		must(store.PinPRPreviewMembers(ctx, state.PRPreviewHead{InstallationID: set.InstallationID, RepoFullName: set.RepoFullName,
			PRNumber: set.PRNumber, CommitSHA: head}, map[string]string{frontend.ID: frontendHead}))
	}
	deploy := func(app state.App, providerID int64) string {
		t.Helper()
		_, err := pool.Exec(ctx, "update deployments set status = 'superseded', traffic_percent = 0 where app_id = $1 and status = 'live'", app.ID)
		must(err)
		id := uuid.NewString()
		commit, sourceRoot := set.CommitSHA, "api"
		if app.ID == frontend.ID {
			commit, sourceRoot = frontendHead, "web"
		}
		_, err = pool.Exec(ctx, `insert into deployments (id, app_id, image_digest, kind, status, commit_sha, pr_number, revision, source_root, source_url, stage_state)
            select $1, $2, 'browser-fixture', 'preview', 'live', $3, 42, coalesce(max(revision), 0) + 1, $4, $5,
                   '{"history":[{"name":"readiness","status":"completed"}]}'::jsonb
            from deployments where app_id = $2`, id, app.ID, commit, sourceRoot, "github://"+set.RepoFullName+"@"+commit)
		must(err)
		_, err = pool.Exec(ctx, "insert into github_deployments (deployment_id, github_deployment_id) values ($1,$2)", id, providerID)
		must(err)
		return id
	}
	web := deploy(frontend, 701)
	broken := deploy(backend, 702)
	sessions, err := session.NewEphemeralManager(sessionCookieLifetime)
	must(err)
	server := newServerWithDeps(store, slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelError})), "gregale.dev",
		noopNotifier{}, "", noopMailer{}, stubGithubdClient{}, sessions, nil, time.Minute, "")
	customer := httptest.NewServer(server.handler())
	t.Cleanup(customer.Close)
	token, hash, err := api.GenerateAPIKey()
	must(err)
	_, err = store.CreateAPIKey(ctx, account.ID, hash, "browser-proof", []string{api.ScopeAgent, api.ScopeAppsRead})
	must(err)
	client := api.NewClient(customer.URL, token)
	var failed api.PreviewBrowserCheck
	assertReleaseReadiness := func(id string, want api.PreviewReleaseReadiness, terminal, succeeded bool) {
		t.Helper()
		link := api.PreviewDeploymentReviewURL("gregale.dev", backend.Slug, id)
		result, err := client.ResolveReleaseRebuild(ctx, link, "", nil)
		must(err)
		p := result.Preview
		if p == nil || p.DeploymentID != id || p.Readiness != want || p.Terminal() != terminal || p.Succeeded() != succeeded {
			t.Fatalf("preview readiness for %s = %+v, want %s (terminal %v, succeeded %v)", id, p, want, terminal, succeeded)
		}
	}

	get := func(phase string, ready bool) api.PreviewEnvironmentStatusResponse {
		t.Helper()
		environment, err := client.GetPreviewEnvironmentStatus(ctx, frontend.Slug)
		must(err)
		if environment.Phase != phase || environment.Ready != ready || !environment.BrowserCheckRequired {
			t.Fatalf("unexpected environment phase: %+v", environment)
		}
		return environment
	}
	run := func(anchor, runID string, providerID int64, fail bool) api.PreviewBrowserCheck {
		t.Helper()
		request := api.PreviewBrowserCheckRequest{Environment: true, DeploymentID: anchor, GitHubDeploymentID: providerID,
			PRNumber: 42, Spec: policy.PreviewBrowserSpec, SpecSHA256: specDigest}
		claims := oidc.Claims{SHA: set.CommitSHA, Repository: set.RepoFullName, RunID: runID, RunAttempt: "1"}
		grant, problem := server.exchangePreviewBrowserCheck(ctx, account, parent.ID, claims, request)
		if problem != nil || len(grant.WorkloadAccess) != 2 || grant.Check.ID == "" {
			t.Fatalf("unexpected grant result: %v", problem)
		}
		for _, workload := range grant.WorkloadAccess {
			wantPath := "/"
			if workload.ParentApp == backend.PreviewOfSlug {
				wantPath = "/ready"
			}
			if workload.ProbePath != wantPath {
				t.Fatalf("workload %s probe = %q, want %q", workload.ParentApp, workload.ProbePath, wantPath)
			}
		}
		get("building", false)
		if !fail {
			req := api.PreviewBrowserFixRequest{FailedCheckID: failed.ID, FixCommitSHA: set.CommitSHA}
			waiting, err := client.ComparePreviewBrowserFix(ctx, frontend.Slug, req)
			must(err)
			if waiting.Outcome != api.PreviewBrowserFixPending || waiting.Recheck.FixCheckID != grant.Check.ID {
				t.Fatalf("running comparison did not pin the fix run: %+v", waiting)
			}
			if cli := os.Getenv("GREGALE_TEST_BROWSER_ENVIRONMENT_CLI"); cli != "" {
				cmd := exec.CommandContext(ctx, cli, "--non-interactive", "--json", "preview", "verify-fix", frontend.Slug,
					"--failed-browser-check", failed.ID, "--fix-commit", set.CommitSHA, "--wait-for-fix", "--timeout", "2s")
				cmd.Env = append(os.Environ(), "GREGALE_API_URL="+customer.URL, "GREGALE_TOKEN="+token)
				out, err := cmd.Output()
				var exit *exec.ExitError
				var receipt struct {
					api.PreviewBrowserFixComparison
					WaitStatus    string `json:"wait_status"`
					ResumeCommand string `json:"resume_command"`
				}
				if !errors.As(err, &exit) || exit.ExitCode() != 3 || json.Unmarshal(out, &receipt) != nil ||
					receipt.WaitStatus != "timed_out" || receipt.Recheck.FixCheckID != grant.Check.ID ||
					receipt.ComparisonURL != waiting.ComparisonURL || !strings.Contains(receipt.ResumeCommand, waiting.ComparisonURL) {
					t.Fatalf("preview verify-fix did not return a pinned resume link: %s (%v)", out, err)
				}
			}
		}
		observed := []string{web, anchor}
		failure := ""
		if fail {
			failure = "Catalog renders"
		}
		if runner := os.Getenv("GREGALE_TEST_BROWSER_ENVIRONMENT_RUNNER"); runner != "" {
			observed, failure = runPrivateEnvironmentBrowserFixture(ctx, t, store, grant, frontend, backend, broken, runner)
		}
		if (failure != "") != fail {
			t.Fatalf("unexpected browser outcome for %s: %q", anchor, failure)
		}
		request.CheckID, request.ObservedWorkloads, request.FirstFailure = grant.Check.ID, observed, failure
		request.Outcome = api.PreviewBrowserCheckPassed
		if fail {
			request.Outcome = api.PreviewBrowserCheckFailed
		} else {
			incomplete := request
			incomplete.ObservedWorkloads = observed[:1]
			if _, problem := server.exchangePreviewBrowserCheck(ctx, account, parent.ID, claims, incomplete); problem == nil {
				t.Fatal("passing result omitted a selected workload")
			}
		}
		result, problem := server.exchangePreviewBrowserCheck(ctx, account, parent.ID, claims, request)
		if problem != nil {
			t.Fatal(problem)
		}
		return result.Check
	}

	get("building", false)
	failed = run(broken, "101", 702, true)
	afterFailure := get("failed", false)
	verifyRoot := func() (api.PreviewVerificationResponse, error) {
		t.Helper()
		env, err := store.PRPreviewEnvironmentByRoot(ctx, frontend.ID)
		must(err)
		proof := api.PreviewVerificationResponse{RootSlug: frontend.Slug, DeploymentID: web,
			CommitSHA: set.CommitSHA, CheckedPath: "/items/5", CheckedAt: time.Now().UTC(), HTTPStatus: 200, Verified: true}
		return proof, store.RecordReadyPRPreviewVerification(ctx, account.ID, env, proof)
	}
	if _, err := verifyRoot(); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("recorded verification with failed browser gate: %v", err)
	}
	assertReleaseReadiness(broken, api.PreviewReadinessFailed, true, false)
	traceFixture := os.Getenv("GREGALE_TEST_BROWSER_ENVIRONMENT_LOG") != ""
	var originalRequest *api.PreviewBrowserRequestFailure
	if afterFailure.BrowserCheck == nil || afterFailure.BrowserCheck.ID != failed.ID ||
		afterFailure.BrowserCheck.Workloads[0].DeploymentID != web || afterFailure.BrowserCheck.Workloads[1].DeploymentID != broken {
		t.Fatalf("missing exact failed check: %+v", afterFailure.BrowserCheck)
	}
	if traceFixture {
		originalRequest = afterFailure.BrowserCheck.FailedRequest
		if originalRequest == nil || originalRequest.DeploymentID != broken || originalRequest.HTTPStatus != http.StatusInternalServerError ||
			originalRequest.WorkloadApp != backend.PreviewOfSlug || originalRequest.DiagnosticsURL == "" {
			t.Fatalf("status lost the backend request: %+v", originalRequest)
		}
	}
	var submission browserRepairSubmissionFixture
	if cli := os.Getenv("GREGALE_TEST_BROWSER_ENVIRONMENT_CLI"); cli != "" {
		cmd := exec.CommandContext(ctx, cli, "--non-interactive", "--json", "preview", "wait", frontend.Slug, "--commit", head)
		cmd.Env = append(os.Environ(), "GREGALE_API_URL="+customer.URL, "GREGALE_TOKEN="+token)
		out, err := cmd.Output()
		if err == nil || !bytes.Contains(out, []byte(failed.ID)) || !bytes.Contains(out, []byte(failed.FirstFailure)) {
			t.Fatalf("preview wait did not return the failing browser run: %s (%v)", out, err)
		}
		if traceFixture && !bytes.Contains(out, []byte(originalRequest.Lookup.RequestID)) {
			t.Fatalf("preview wait did not return the request lookup: %s", out)
		}
		if repairRepo != "" {
			submission = verifyLocalBrowserRepair(t, cli, customer.URL, token, frontend.Slug, failed, repairRepo, frontendHead)
		}
	}
	set.CommitSHA = strings.Repeat("b", 40)
	if submission.FixCommit != "" {
		set.CommitSHA = submission.FixCommit
	}
	must(store.PutPRPreviewSet(ctx, set))
	must(store.PinPRPreviewMembers(ctx, state.PRPreviewHead{InstallationID: set.InstallationID, RepoFullName: set.RepoFullName,
		PRNumber: set.PRNumber, CommitSHA: set.CommitSHA}, map[string]string{frontend.ID: frontendHead}))
	fixed := deploy(backend, 703)
	assertReleaseReadiness(fixed, api.PreviewReadinessPending, false, false)
	passed := run(fixed, "102", 703, false)
	get("live", true)
	_, err = pool.Exec(ctx, `update deployments set stage_state = '{"history":[{"name":"readiness","status":"running"}]}' where id = $1`, fixed)
	must(err)
	assertReleaseReadiness(fixed, api.PreviewReadinessPending, false, false)
	_, err = pool.Exec(ctx, `update deployments set stage_state = '{"history":[{"name":"readiness","status":"completed"}]}' where id = $1`, fixed)
	must(err)
	assertReleaseReadiness(fixed, api.PreviewReadinessReady, true, true)
	recordedPin, err := store.PreviewReleaseWasReused(ctx, web, set.CommitSHA)
	must(err)
	if !recordedPin {
		t.Fatal("reused root did not retain its head before verification")
	}
	rootProof, err := verifyRoot()
	must(err)
	reused, err := client.ResolvePreviewRelease(ctx, api.PreviewReleaseSelector{
		Repository: set.RepoFullName, CommitSHA: set.CommitSHA, App: parent.Slug,
	}, nil)
	must(err)
	if reused.Preview == nil || reused.Preview.PRHeadSHA != set.CommitSHA || reused.Preview.CommitSHA != frontendHead ||
		reused.Preview.DeploymentID != web || !reused.Preview.Succeeded() || reused.Preview.Verification == nil ||
		!reused.Preview.Verification.Matches(frontend.Slug, set.CommitSHA, web) {
		t.Fatalf("cannot follow reused root: %+v with preview %+v", reused, reused.Preview)
	}
	if passed.Workloads[0].CommitSHA != frontendHead || passed.Workloads[0].DeploymentID != web || passed.Workloads[1].DeploymentID != fixed {
		t.Fatalf("browser observed the wrong releases: %+v", passed.Workloads)
	}
	verify := api.PreviewBrowserFixRequest{FailedCheckID: failed.ID, FixCommitSHA: set.CommitSHA}
	comparison, err := client.ComparePreviewBrowserFix(ctx, frontend.Slug, verify)
	must(err)
	if comparison.Outcome != api.PreviewBrowserFixVerified || comparison.ComparisonURL == "" ||
		comparison.Before.ID != failed.ID || comparison.After == nil || comparison.After.ID != passed.ID ||
		comparison.After.Workloads[0].DeploymentID != web || comparison.After.Workloads[1].DeploymentID != fixed {
		t.Fatalf("missing exact browser comparison: %+v", comparison)
	}
	changed := passed
	changed.SpecSHA256 = strings.Repeat("2", 64)
	if out := state.ComparePreviewBrowserFix(frontend.Slug, verify, failed, &changed); out.Outcome != api.PreviewBrowserFixChanged {
		t.Fatalf("changed Playwright spec verified the fix: %+v", out)
	}
	changed.SpecSHA256 = ""
	if out := state.ComparePreviewBrowserFix(frontend.Slug, verify, failed, &changed); out.Outcome != api.PreviewBrowserFixUnverified {
		t.Fatalf("unrecorded Playwright spec verified the fix: %+v", out)
	}

	set.CommitSHA = strings.Repeat("c", 40)
	must(store.PutPRPreviewSet(ctx, set))
	reviewURL := comparison.ComparisonURL
	if submission.TrackingURL != "" {
		reviewURL = submission.TrackingURL
	}
	if cli := os.Getenv("GREGALE_TEST_BROWSER_ENVIRONMENT_CLI"); cli != "" {
		cmd := exec.CommandContext(ctx, cli, "--non-interactive", "--json", "preview", "verify-fix", reviewURL)
		cmd.Env = append(os.Environ(), "GREGALE_API_URL="+customer.URL, "GREGALE_TOKEN="+token)
		raw, err := cmd.Output()
		var receipt api.PreviewBrowserFixComparison
		if err != nil {
			t.Fatalf("preview verify-fix could not reopen the comparison: %s (%v)", raw, err)
		}
		must(json.Unmarshal(raw, &receipt))
		if receipt.Outcome != comparison.Outcome || receipt.Recheck != comparison.Recheck {
			t.Fatalf("preview verify-fix changed the pinned comparison: %s", raw)
		}
	}
	review := httptest.NewRequestWithContext(ctx, http.MethodGet, reviewURL, nil)
	sessionValue, _, err := server.issueDashboardSession(ctx, review, account.ID, false, "password")
	must(err)
	sessioncookie.AddToRequest(review, sessionValue)
	receiptPage, _, _ := strings.Cut(reused.SourceURL, "#")
	rootReview := httptest.NewRequestWithContext(ctx, http.MethodGet, receiptPage, nil)
	sessioncookie.AddToRequest(rootReview, sessionValue)
	rootPage := httptest.NewRecorder()
	customer.Config.Handler.ServeHTTP(rootPage, rootReview)
	if rootPage.Code != http.StatusOK || !strings.Contains(rootPage.Body.String(), rootProof.CommitSHA) ||
		!strings.Contains(rootPage.Body.String(), rootProof.CheckedPath) {
		t.Fatalf("review link lost the exact reused-root receipt after a push (HTTP %d)", rootPage.Code)
	}
	pageResponse := httptest.NewRecorder()
	customer.Config.Handler.ServeHTTP(pageResponse, review)
	if pageResponse.Code != http.StatusOK || !strings.Contains(pageResponse.Body.String(), comparison.Detail) ||
		!strings.Contains(pageResponse.Body.String(), broken) || !strings.Contains(pageResponse.Body.String(), fixed) {
		t.Fatalf("browser comparison dashboard did not render the exact pair (HTTP %d)", pageResponse.Code)
	}
	mcpServer := httptest.NewUnstartedServer(nil)
	t.Cleanup(mcpServer.Close)
	mcpURL := "https://" + mcpServer.Listener.Addr().String() + "/mcp"
	mcpServer.Config.Handler, err = mcpmanagement.NewHTTPHandler(mcpmanagement.HTTPOptions{
		APIBase: customer.URL, ResourceURL: mcpURL, RedirectURIs: []string{"http://127.0.0.1/callback"},
		Hosted: true, AgentKeys: true, AgentKeyToolsetSelection: true, Toolsets: []string{mcpmanagement.ToolsetCore, mcpmanagement.ToolsetDiagnose},
	})
	must(err)
	mcpServer.StartTLS()
	httpClient := *mcpServer.Client()
	httpClient.Transport = previewInspectionBearer{base: httpClient.Transport, token: token, toolsets: "core,diagnose"}
	conn, err := mcp.NewClient(&mcp.Implementation{Name: "browser-proof-test", Version: "1"}, nil).
		Connect(ctx, &mcp.StreamableClientTransport{Endpoint: mcpURL, HTTPClient: &httpClient, DisableStandaloneSSE: true},
			&mcp.ClientSessionOptions{ProtocolVersion: api.MCPProtocolVersion})
	must(err)
	defer conn.Close()
	rootResult, err := conn.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_open_release", Arguments: map[string]any{"url": reused.SourceURL}})
	must(err)
	rootJSON, err := json.Marshal(rootResult.StructuredContent)
	must(err)
	var rootLookup struct {
		Preview *api.ReleasePreview `json:"preview"`
	}
	must(json.Unmarshal(rootJSON, &rootLookup))
	if rootResult.IsError || rootLookup.Preview == nil || rootLookup.Preview.DeploymentID != web ||
		rootLookup.Preview.CommitSHA != frontendHead || rootLookup.Preview.PRHeadSHA != rootProof.CommitSHA ||
		rootLookup.Preview.Verification == nil || !rootLookup.Preview.Verification.Matches(frontend.Slug, rootProof.CommitSHA, web) {
		t.Fatalf("fresh MCP could not reopen the exact reused-root receipt: %s", rootJSON)
	}
	reopened, err := conn.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_get_preview", Arguments: map[string]any{
		"fix_verification": map[string]any{"review_url": reviewURL},
	}})
	must(err)
	compared, err := json.Marshal(reopened.StructuredContent)
	must(err)
	var restored struct {
		Comparison api.PreviewBrowserFixComparison `json:"preview_fix_verification"`
	}
	must(json.Unmarshal(compared, &restored))
	if reopened.IsError || restored.Comparison.Outcome != comparison.Outcome ||
		restored.Comparison.Recheck != comparison.Recheck || restored.Comparison.Before.Workloads[1].DeploymentID != broken ||
		restored.Comparison.After == nil || restored.Comparison.After.Workloads[1].DeploymentID != fixed {
		t.Fatalf("fresh MCP could not reopen the exact browser comparison: %s", compared)
	}
	t.Logf("Browser comparison kept failed run %s and fix run %s after another push.", failed.ID, passed.ID)
	result, err := conn.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_get_preview", Arguments: map[string]any{
		"app": parent.Slug, "preview": frontend.Slug, "browser_check_id": failed.ID}})
	must(err)
	raw, err := json.Marshal(result.StructuredContent)
	must(err)
	var view struct {
		Check   api.PreviewBrowserCheck `json:"browser_check"`
		RunURL  string                  `json:"browser_run_url"`
		Command string                  `json:"browser_reproduction_command"`
	}
	must(json.Unmarshal(raw, &view))
	if result.IsError || view.Check.ID != failed.ID || view.Check.Outcome != api.PreviewBrowserCheckFailed ||
		view.Check.CommitSHA != head || len(view.Check.Workloads) != 2 ||
		view.Check.Workloads[0].DeploymentID != web || view.Check.Workloads[1].DeploymentID != broken ||
		view.RunURL != failed.WorkflowURL(set.RepoFullName) || view.Command == "" ||
		view.Command != previewrepro.BrowserRepairCommand(frontend.Slug, failed) {
		t.Fatalf("fresh hosted MCP lost the original browser outcome: %s", raw)
	}
	if traceFixture {
		if view.Check.FailedRequest == nil || view.Check.FailedRequest.Lookup.RequestID != originalRequest.Lookup.RequestID {
			t.Fatal("fresh MCP session lost the original request lookup")
		}
		requests, err := conn.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_get_preview_request_evidence", Arguments: map[string]any{
			"url": originalRequest.Lookup.URL, "request_id": originalRequest.Lookup.RequestID,
		}})
		must(err)
		encoded, err := json.Marshal(requests.StructuredContent)
		must(err)
		var evidence api.PreviewRequestEvidence
		must(json.Unmarshal(encoded, &evidence))
		if requests.IsError || evidence.RequestID != originalRequest.Lookup.RequestID || evidence.DeploymentID != broken ||
			evidence.HTTPStatus != http.StatusInternalServerError || evidence.CommitSHA != head ||
			len(evidence.Logs) != 1 || !strings.Contains(evidence.Logs[0].Message, "catalog failed in FastAPI") {
			t.Fatalf("MCP did not open the exact request and runtime logs: %s", encoded)
		}
		dashboardURL, err := url.Parse(originalRequest.DiagnosticsURL)
		must(err)
		dashboardURL.Fragment = ""
		page := httptest.NewRequestWithContext(ctx, http.MethodGet, dashboardURL.String(), nil)
		anonymous := httptest.NewRecorder()
		customer.Config.Handler.ServeHTTP(anonymous, page.Clone(ctx))
		if strings.Contains(anonymous.Body.String(), evidence.RequestID) ||
			strings.Contains(anonymous.Body.String(), "catalog failed in FastAPI") {
			t.Fatal("anonymous dashboard response exposed private request evidence")
		}
		sessionValue, _, err := server.issueDashboardSession(ctx, page, account.ID, false, "password")
		must(err)
		sessioncookie.AddToRequest(page, sessionValue)
		diagnostics := httptest.NewRecorder()
		customer.Config.Handler.ServeHTTP(diagnostics, page)
		body := diagnostics.Body.String()
		if diagnostics.Code != http.StatusOK || !strings.Contains(body, `id="preview-diagnostics"`) ||
			!strings.Contains(body, `id="preview-browser-reproduction"`) || !strings.Contains(body, "--browser-check "+failed.ID) ||
			!strings.Contains(body, evidence.RequestID) || !strings.Contains(body, broken) ||
			!strings.Contains(body, "catalog failed in FastAPI") {
			t.Fatalf("signed-in dashboard lost the request and runtime logs (HTTP %d, location %q)",
				diagnostics.Code, diagnostics.Header().Get("Location"))
		}
		t.Logf("Original browser request %s returned HTTP 500 from %s and retained the correlated FastAPI log", evidence.RequestID, evidence.DeploymentID)
	}
	t.Logf("Catalog failure %s tested frontend %s and backend %s. Replacement %s passed as check %s.", failed.ID, web, broken, fixed, passed.ID)
}

func browserRepairGitHead(ctx context.Context, t *testing.T, repo, ref string) string {
	t.Helper()
	cmd := exec.CommandContext(ctx, "git", "-C", repo, "rev-parse", ref)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("could not read fixture commit %s: %v", ref, err)
	}
	return strings.TrimSpace(string(out))
}

func verifyLocalBrowserRepair(t *testing.T, cli, customerURL, token, preview string, failed api.PreviewBrowserCheck, repo, frontendHead string) browserRepairSubmissionFixture {
	t.Helper()
	work := filepath.Join(t.TempDir(), "catalog-repair")
	args := []string{"--non-interactive", "--json", "preview", "checkout", preview, "--browser-check", failed.ID, "--path", work}
	run := func(apiURL string, flags ...string) (string, string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), cli, append(slices.Clone(args), flags...)...)
		cmd.Env = append(os.Environ(), "GREGALE_API_URL="+apiURL, "GREGALE_TOKEN="+token, "npm_config_offline=true")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		var receipt struct {
			Status          string `json:"status"`
			FirstFailure    string `json:"first_failure"`
			RepairDirectory string `json:"repair_directory"`
		}
		if err != nil || json.Unmarshal(out, &receipt) != nil {
			t.Fatalf("local browser repair failed (%v): %s\n%s", err, out, stderr.String())
		}
		if flags[len(flags)-1] == "--reproduce" && (receipt.Status != "matched" || receipt.FirstFailure != failed.FirstFailure) {
			t.Fatalf("local Playwright run did not reproduce the original assertion: %s", out)
		}
		return receipt.Status, receipt.RepairDirectory
	}
	_, backend := run(customerURL, "--source", repo, "--reproduce")
	if backend != filepath.Join(work, "workloads", "browser-api", "api") {
		t.Fatalf("repair selected the wrong workload: %s", backend)
	}
	file := filepath.Join(backend, "main.py")
	raw, err := os.ReadFile(file)
	if err != nil || !bytes.Contains(raw, []byte("status_code=500")) {
		t.Fatalf("read the failing FastAPI source: %v", err)
	}
	if err := os.WriteFile(file, bytes.ReplaceAll(raw, []byte("status_code=500"), []byte("status_code=200")), 0600); err != nil {
		t.Fatal(err)
	}
	status, _ := run("http://127.0.0.1:1", "--check-fix")
	if status != "passed" || browserRepairGitHead(t.Context(), t, filepath.Join(work, "workloads", "browser-web"), "HEAD") != frontendHead ||
		browserRepairGitHead(t.Context(), t, backend, "HEAD") != failed.CommitSHA ||
		browserRepairGitHead(t.Context(), t, filepath.Join(work, "spec"), "HEAD") != failed.CommitSHA {
		t.Fatalf("local fix did not pass while the frontend and spec stayed pinned: %s", status)
	}
	t.Logf("Reproduced Chromium catalog failure %s and passed it with uncommitted FastAPI changes at %s.", failed.ID, failed.CommitSHA)
	return submitBrowserFixtureRepair(t, cli, customerURL, token, preview, work, backend, failed, repo)
}

func runPrivateEnvironmentBrowserFixture(ctx context.Context, t *testing.T, store *state.PgStore, grant api.PreviewBrowserCheckGrant,
	frontend, backend state.App, broken, runner string) ([]string, string) {
	t.Helper()
	clientCode, err := os.ReadFile(os.Getenv("GREGALE_TEST_BROWSER_ENVIRONMENT_FRONTEND"))
	if err != nil {
		t.Fatal(err)
	}
	origins := make(map[string]api.PreviewBrowserAccess)
	for _, workload := range grant.WorkloadAccess {
		origins[workload.ParentApp+".preview.localhost"] = workload
	}
	apiOrigin := os.Getenv("GREGALE_TEST_BROWSER_ENVIRONMENT_FASTAPI")
	gateway := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := strings.Cut(r.Host, ":")
		workload := origins[host]
		if workload.DeploymentID == "" {
			http.NotFound(w, r)
			return
		}
		app := backend
		if workload.Preview == frontend.Slug {
			app = frontend
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
		}
		if r.URL.Path == previewaccess.AccessPath && r.Method == http.MethodPost {
			var body struct{ Token string }
			_ = json.NewDecoder(r.Body).Decode(&body)
			if _, err := store.AuthorizePreviewBrowserGrant(r.Context(), app.ID, workload.DeploymentID, previewaccess.TokenDigest(body.Token), time.Now()); err != nil {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "fixture_browser", Value: body.Token, Path: "/", Secure: true, HttpOnly: true})
			w.WriteHeader(http.StatusNoContent)
			return
		}
		cookie, err := r.Cookie("fixture_browser")
		if err != nil || r.Method != http.MethodGet {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if _, err := store.AuthorizePreviewBrowserGrant(r.Context(), app.ID, workload.DeploymentID, previewaccess.TokenDigest(cookie.Value), time.Now()); err != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if app.OnlyAllowDeclaredRoutes && !slices.ContainsFunc(app.DeclaredRoutes, func(route state.DeclaredRoute) bool {
			return route.Path == r.URL.Path && slices.Contains(route.Methods, r.Method)
		}) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("X-Faas-Deployment-Id", workload.DeploymentID)
		switch {
		case r.URL.Path == "/ready":
			if app.ID == backend.ID {
				reply, err := http.Get(apiOrigin + "/ready")
				if err != nil {
					w.WriteHeader(http.StatusBadGateway)
					return
				}
				defer reply.Body.Close()
				w.WriteHeader(reply.StatusCode)
				_, _ = io.Copy(w, reply.Body)
				return
			}
			w.WriteHeader(http.StatusOK)
		case app.ID == frontend.ID && r.URL.Path == "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "<!doctype html><main>Loading</main><script>"+string(clientCode)+"</script>")
		case app.ID == backend.ID && r.URL.Path == "/catalog":
			release := "fixed"
			if workload.DeploymentID == broken {
				release = "broken"
			}
			requestID := wire.NewRequestID()
			traceID := strings.ReplaceAll(uuid.NewString(), "-", "")
			request, err := http.NewRequestWithContext(r.Context(), http.MethodGet, apiOrigin+"/"+release+"/catalog", nil)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			request.Header.Set(api.RequestIDHeader, requestID)
			request.Header.Set("Traceparent", "00-"+traceID+"-1234567890abcdef-01")
			request.Header.Set(api.DeploymentIDHeader, workload.DeploymentID)
			reply, err := http.DefaultClient.Do(request)
			if err != nil {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			defer reply.Body.Close()
			if fixtureLog := os.Getenv("GREGALE_TEST_BROWSER_ENVIRONMENT_LOG"); fixtureLog != "" && reply.StatusCode >= 500 {
				if err := recordBrowserFixtureFailure(r, store, app, workload, cookie.Value, fixtureLog, requestID, traceID, reply.StatusCode); err != nil {
					t.Error(err)
				}
			}
			w.Header().Set(api.RequestIDHeader, requestID)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(reply.StatusCode)
			_, _ = io.Copy(w, reply.Body)
		default:
			http.NotFound(w, r)
		}
	}))
	defer gateway.Close()
	origin, _ := url.Parse(gateway.URL)
	for i, workload := range grant.WorkloadAccess {
		link, _ := url.Parse(workload.AccessURL)
		link.Host = workload.ParentApp + ".preview.localhost:" + origin.Port()
		grant.WorkloadAccess[i].AccessURL = link.String()
	}
	input, err := json.Marshal(grant)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, runner)
	cmd.Stdin = bytes.NewReader(input)
	raw, err := cmd.Output()
	var result struct {
		Observed []string `json:"observed"`
		Failure  string   `json:"failure"`
	}
	if err != nil || json.Unmarshal(raw, &result) != nil || len(result.Observed) != len(grant.WorkloadAccess) {
		t.Fatalf("local Chromium fixture did not observe every deployment: %s (%v)", raw, err)
	}
	return result.Observed, result.Failure
}

func recordBrowserFixtureFailure(r *http.Request, store *state.PgStore, app state.App, workload api.PreviewBrowserAccess,
	token, fixtureLog, requestID, traceID string, status int) error {
	raw, err := os.ReadFile(fixtureLog)
	if err != nil {
		return err
	}
	expected := requestID + " " + traceID + " " + workload.DeploymentID + " catalog failed in FastAPI"
	if !strings.Contains(string(raw), expected) {
		return fmt.Errorf("the browser response did not match the FastAPI runtime log for %s", workload.DeploymentID)
	}
	origin, err := url.Parse(workload.AccessURL)
	if err != nil {
		return err
	}
	lookup := api.PreviewRequestURLLookup{URL: "https://" + origin.Host, RequestID: requestID}
	ctx := r.Context()
	if err := store.RecordPreviewBrowserRequestFailure(ctx, app.ID, workload.DeploymentID, previewaccess.TokenDigest(token), lookup, status); err != nil {
		return err
	}
	latency := 2
	event := state.LogEvent{AccountID: app.AccountID, AppID: app.ID, DeploymentID: workload.DeploymentID,
		RequestID: requestID, TraceID: traceID, OccurredAt: time.Now().UTC(), Source: state.LogEventSourceHTTP,
		SourceEventID: uuid.NewString(), Method: http.MethodGet, Status: status, LatencyMS: &latency,
		Occurrences: 1, Fields: json.RawMessage(`{"exact_public_request":true}`), Stream: "access", Message: "GET returned HTTP 500"}
	if _, err := store.InsertLogEvent(ctx, event); err != nil {
		return err
	}
	event.Source, event.SourceEventID, event.Stream = state.LogEventSourceRuntime, uuid.NewString(), "stderr"
	event.Message, event.Fields = "catalog failed in FastAPI", nil
	_, err = store.InsertLogEvent(ctx, event)
	return err
}
