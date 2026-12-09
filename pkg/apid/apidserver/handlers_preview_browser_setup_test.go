//go:build !no_pg

package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
	"github.com/onebox-faas/faas/pkg/oidc"
	"github.com/onebox-faas/faas/pkg/previewbrowserworkflow"
	"github.com/onebox-faas/faas/pkg/session"
	"github.com/onebox-faas/faas/pkg/state"
)

type advisoryGitHubFixture struct {
	stubGithubdClient
	allowDeployments atomic.Bool
	allowActions     atomic.Bool
	allowReruns      atomic.Bool
	liveHead         atomic.Value
}

func (f *advisoryGitHubFixture) GetInstallationAccess(context.Context, string, int64) (githubdgrpc.InstallationAccess, error) {
	permissions := map[string]string{"contents": "read"}
	if f.allowDeployments.Load() {
		permissions["deployments"] = "write"
	}
	if f.allowActions.Load() {
		permissions["actions"] = "read"
	}
	if f.allowReruns.Load() {
		permissions["actions"] = "write"
	}
	return githubdgrpc.InstallationAccess{Permissions: permissions}, nil
}

func (f *advisoryGitHubFixture) GetCIPullRequest(_ context.Context, _ string, _ int64, repo string, number int64) (githubdgrpc.CIPullRequest, error) {
	head, _ := f.liveHead.Load().(string)
	return githubdgrpc.CIPullRequest{Number: number, State: "open", HeadSHA: head, BaseBranch: "main",
		HeadRepository: repo, BaseRepository: repo, HeadRepositoryID: 1, BaseRepositoryID: 1}, nil
}

func (*advisoryGitHubFixture) MintInstallationToken(context.Context, string, int64) (string, time.Time, error) {
	return "local-fixture", time.Now().Add(time.Minute), nil
}

type advisoryGitHubAttempt struct {
	commit     string
	status     string
	conclusion string
	number     int64
	runID      int64
	providerID int64
}

type advisoryGitHubTransport struct {
	repo    string
	base    http.RoundTripper
	attempt *atomic.Pointer[advisoryGitHubAttempt]
	reruns  *atomic.Int64
}

func (f advisoryGitHubTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != "api.github.com" {
		return f.base.RoundTrip(r)
	}
	if endpoint, ok := strings.CutPrefix(r.URL.Path, "/repos/octo/advisory/actions/"); ok {
		return f.actions(r, endpoint)
	}
	workflow := strings.TrimPrefix(r.URL.Path, "/repos/octo/advisory/contents/")
	cmd := exec.CommandContext(r.Context(), "git", "-C", f.repo, "show", r.URL.Query().Get("ref")+":"+workflow)
	data, err := cmd.Output()
	status := http.StatusOK
	if err != nil {
		status = http.StatusNotFound
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(string(data))), Header: make(http.Header)}, nil
}

func (f advisoryGitHubTransport) actions(r *http.Request, endpoint string) (*http.Response, error) {
	attempt := f.attempt.Load()
	runID, providerID := int64(910), int64(903)
	if attempt != nil && attempt.runID != 0 {
		runID, providerID = attempt.runID, attempt.providerID
	}
	run := func(id, deployment, number int64) string {
		return fmt.Sprintf(`{"id":%d,"run_number":%d,"run_attempt":%d,"display_title":%q,
			"path":".github/workflows/advisory.yml","event":"deployment_status","status":%q,"conclusion":%q,
			"head_sha":%q,"repository":{"id":1,"full_name":"octo/advisory"},"head_repository":{"id":1}}`,
			id, number, attempt.number, api.PreviewBrowserRunNamePrefix+strconv.FormatInt(deployment, 10),
			attempt.status, attempt.conclusion, attempt.commit)
	}
	var body string
	switch endpoint {
	case "workflows/advisory.yml/runs":
		if r.URL.Query().Get("event") != "deployment_status" || r.URL.Query().Get("head_sha") == "" {
			return nil, fmt.Errorf("fixture: workflow query omitted the event or head")
		}
		body = `{"total_count":0,"workflow_runs":[]}`
		if attempt != nil && attempt.commit == r.URL.Query().Get("head_sha") {
			// A newer run from a different PR at the same commit must be ignored.
			body = fmt.Sprintf(`{"total_count":2,"workflow_runs":[%s,%s]}`, run(999, 999, 2), run(runID, providerID, 1))
		}
	case fmt.Sprintf("runs/%d", runID):
		if attempt == nil {
			return nil, fmt.Errorf("fixture: no current GitHub run")
		}
		body = run(runID, providerID, 1)
	case "jobs/9001/rerun":
		if r.Method != http.MethodPost || attempt == nil || attempt.number != 1 {
			return nil, fmt.Errorf("fixture: invalid job rerun")
		}
		f.reruns.Add(1)
		// GitHub accepted the POST, but its acknowledgement never reached
		// Gregale. The read endpoint temporarily still sees attempt one.
		return nil, io.ErrUnexpectedEOF
	default:
		if attempt == nil || endpoint != fmt.Sprintf("runs/%d/attempts/%d/jobs", runID, attempt.number) {
			return nil, fmt.Errorf("fixture: incorrect Actions path %q", endpoint)
		}
		steps := `[{"name":"Set up job","conclusion":"success"},{"name":"Run actions/checkout@v7","conclusion":"failure"}]`
		if attempt.status != "completed" {
			steps = `[{"name":"Checkout","conclusion":null}]`
		}
		jobID := 9000 + attempt.number
		if runID == 911 {
			jobID += 100
		}
		body = fmt.Sprintf(`{"total_count":1,"jobs":[{"id":%d,"run_id":%d,"head_sha":%q,"name":%q,
			"status":%q,"conclusion":%q,"steps":%s}]}`, jobID, runID, attempt.commit, api.PreviewBrowserJobName,
			attempt.status, attempt.conclusion, steps)
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
}

func TestPrivatePreviewBrowserCheckAdvisorySetup(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.OpenMigrated(t)
	store := state.NewPgStore(pool)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.test"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("Git fixture: %s (%v)", out, err)
		}
	}
	git("init", "-q")
	git("commit", "--allow-empty", "-qm", "Initial preview")
	initial := browserRepairGitHead(ctx, t, repo, "HEAD")

	account, err := store.CreateAccount(ctx, "browser-advisory@example.test", api.PlanPro)
	must(err)
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "browser-advisory", ProductionBranch: "main"})
	must(err)
	create := func(slug string) state.App {
		t.Helper()
		_, err := store.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: project.ID, Slug: slug, WorkloadName: slug,
			Type: state.AppTypeApp, Status: state.AppActive, RAMMB: 128})
		must(err)
		child, err := store.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: project.ID, Slug: "pr-42-" + slug, WorkloadName: slug,
			Type: state.AppTypeApp, Status: state.AppActive, RAMMB: 128, PreviewOfSlug: slug, PreviewPrNumber: 42,
			PreviewPrState: state.PreviewPrStateOpen, RequireAuthn: true})
		must(err)
		return child
	}
	frontend, backend := create("browser-web"), create("browser-api")
	parent, err := store.AppBySlug(ctx, frontend.PreviewOfSlug)
	must(err)
	sessions, err := session.NewEphemeralManager(sessionCookieLifetime)
	must(err)
	github := &advisoryGitHubFixture{}
	server := newServerWithDeps(store, slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelError})), "gregale.dev",
		noopNotifier{}, "", noopMailer{}, github, sessions, nil, time.Minute, "")
	handler := server.handler()
	transport := http.DefaultTransport
	var actionAttempt atomic.Pointer[advisoryGitHubAttempt]
	var rerunRequests atomic.Int64
	http.DefaultTransport = advisoryGitHubTransport{repo: repo, base: transport, attempt: &actionAttempt, reruns: &rerunRequests}
	t.Cleanup(func() { http.DefaultTransport = transport })
	customer := httptest.NewServer(handler)
	t.Cleanup(customer.Close)
	token, hash, err := api.GenerateAPIKey()
	must(err)
	_, err = store.CreateAPIKey(ctx, account.ID, hash, "advisory-fixture", []string{api.ScopeAgent, api.ScopeAppsRead, api.ScopeGithubManage, api.ScopeDeployWrite})
	must(err)
	client := api.NewClient(customer.URL, token)

	set := state.PRPreviewSet{InstallationID: 77, RepoFullName: "octo/advisory", PRNumber: 42,
		CommitSHA: initial, RootAppID: frontend.ID, MemberAppIDs: []string{frontend.ID, backend.ID}}
	must(store.PutPRPreviewSet(ctx, set))
	deploy := func(app state.App, commit string, providerID int64) string {
		t.Helper()
		_, err := pool.Exec(ctx, "update deployments set status = 'superseded', traffic_percent = 0 where app_id = $1 and status = 'live'", app.ID)
		must(err)
		id := uuid.NewString()
		_, err = pool.Exec(ctx, `insert into deployments (id, app_id, image_digest, kind, status, commit_sha, pr_number, revision)
			select $1, $2, 'browser-advisory', 'preview', 'live', $3, 42, coalesce(max(revision), 0) + 1
			from deployments where app_id = $2`, id, app.ID, commit)
		must(err)
		_, err = pool.Exec(ctx, "insert into github_deployments (deployment_id, github_deployment_id) values ($1, $2)", id, providerID)
		must(err)
		return id
	}
	web := deploy(frontend, initial, 901)
	_ = deploy(backend, initial, 902)
	mode, spec, workflow := string(state.PreviewModeApp), "tests/preview.spec.ts", ".github/workflows/advisory.yml"
	policy, err := client.PatchGitHubDeploymentPolicy(ctx, parent.Slug, api.GitHubDeploymentPolicyPatch{
		PreviewMode: &mode, PreviewBrowserSpec: &spec, PreviewBrowserWorkflow: &workflow,
	})
	must(err)
	if !policy.PreviewBrowserAdvisory || policy.PreviewBrowserWorkflow != workflow {
		t.Fatalf("prepared policy must be advisory: %+v", policy)
	}
	get := func(status, phase string, required bool) api.PreviewEnvironmentStatusResponse {
		t.Helper()
		result, err := client.GetPreviewEnvironmentStatus(ctx, frontend.Slug)
		must(err)
		if result.Phase != phase || result.Ready != (phase == "live") || result.BrowserCheckRequired != required ||
			status == "" && result.BrowserCheckSetup != nil ||
			status != "" && (result.BrowserCheckSetup == nil || result.BrowserCheckSetup.Status != status) {
			t.Fatalf("expected setup %s and phase %s: %+v, setup %+v", status, phase, result, result.BrowserCheckSetup)
		}
		return result
	}
	get(api.PreviewBrowserSetupPermission, "live", false)
	github.allowDeployments.Store(true)
	get(api.PreviewBrowserSetupWorkflow, "live", false)
	workflowFile := filepath.Join(repo, workflow)
	must(os.MkdirAll(filepath.Dir(workflowFile), 0755))
	must(os.MkdirAll(filepath.Join(repo, "tests"), 0755))
	must(os.WriteFile(filepath.Join(repo, spec), []byte("test('Catalog renders', () => {});\n"), 0644))
	workflowYAML := fmt.Sprintf("run-name: %q\non: {deployment_status: {}}\njobs:\n%s",
		api.PreviewBrowserRunNamePrefix+"${{ github.event.deployment.id }}",
		previewbrowserworkflow.Job(parent.Slug, spec, strings.Repeat("a", 40)))
	cli := os.Getenv("GREGALE_TEST_BROWSER_ENVIRONMENT_CLI")
	if cli != "" {
		cmd := exec.CommandContext(ctx, cli, "--non-interactive", "--json", "github", "setup", parent.Slug,
			"--repo", "octo/advisory", "--production-branch", "main", "--workflow", workflow, "--dry-run",
			"--require-preview-browser-check", spec, "--preview-action-sha", strings.Repeat("a", 40))
		cmd.Dir = repo
		data, err := cmd.Output()
		must(err)
		var receipt struct {
			Workflow string `json:"workflow_content"`
		}
		must(json.Unmarshal(data, &receipt))
		workflowYAML = receipt.Workflow
	}
	must(os.WriteFile(workflowFile, []byte(workflowYAML), 0644))
	get(api.PreviewBrowserSetupWorkflow, "live", false)
	git("add", "--", workflow, spec)
	git("commit", "-qm", "Add the advisory browser workflow")

	nextHead := func() {
		t.Helper()
		set.CommitSHA = browserRepairGitHead(ctx, t, repo, "HEAD")
		github.liveHead.Store(set.CommitSHA)
		must(store.PutPRPreviewSet(ctx, set))
		must(store.PinPRPreviewMembers(ctx, state.PRPreviewHead{InstallationID: set.InstallationID, RepoFullName: set.RepoFullName,
			PRNumber: set.PRNumber, CommitSHA: set.CommitSHA}, map[string]string{frontend.ID: initial}))
	}
	nextHead()
	fixed := deploy(backend, set.CommitSHA, 903)
	get(api.PreviewBrowserSetupActionsPermission, "live", false)
	github.allowActions.Store(true)
	get(api.PreviewBrowserSetupWaiting, "live", false)
	actionAttempt.Store(&advisoryGitHubAttempt{commit: set.CommitSHA, status: "queued", number: 1})
	queued := get(api.PreviewBrowserJobQueued, "live", false)
	if job := queued.BrowserCheckSetup.GitHubJob; job == nil || job.URL != "https://github.com/octo/advisory/actions/runs/910/attempts/1" || job.DeploymentID != fixed {
		t.Fatalf("wrong queued GitHub attempt: %+v", job)
	}
	actionAttempt.Store(&advisoryGitHubAttempt{commit: set.CommitSHA, status: "completed", conclusion: "failure", number: 1})
	checkout := get(api.PreviewBrowserJobFailed, "live", false)
	if job := checkout.BrowserCheckSetup.GitHubJob; job == nil || job.URL != "https://github.com/octo/advisory/actions/runs/910/job/9001" ||
		job.FailedStep != "Run actions/checkout@v7" || job.DeploymentID != fixed || job.Preview != backend.Slug || checkout.BrowserCheck != nil {
		t.Fatalf("wrong GitHub checkout failure: %+v", job)
	}

	mcpServer := httptest.NewUnstartedServer(nil)
	t.Cleanup(mcpServer.Close)
	mcpURL := "https://" + mcpServer.Listener.Addr().String() + "/mcp"
	mcpServer.Config.Handler, err = mcpmanagement.NewHTTPHandler(mcpmanagement.HTTPOptions{
		APIBase: customer.URL, ResourceURL: mcpURL, RedirectURIs: []string{"http://127.0.0.1/callback"},
		Hosted: true, AgentKeys: true, AllowWrites: true, AgentKeyToolsetSelection: true, Toolsets: []string{mcpmanagement.ToolsetCore, mcpmanagement.ToolsetDiagnose, mcpmanagement.ToolsetRelease},
	})
	must(err)
	mcpServer.StartTLS()
	httpClient := *mcpServer.Client()
	httpClient.Transport = previewInspectionBearer{base: httpClient.Transport, token: token, toolsets: "core,diagnose,release"}
	conn, err := mcp.NewClient(&mcp.Implementation{Name: "advisory-test", Version: "1"}, nil).
		Connect(ctx, &mcp.StreamableClientTransport{Endpoint: mcpURL, HTTPClient: &httpClient, DisableStandaloneSSE: true},
			&mcp.ClientSessionOptions{ProtocolVersion: api.MCPProtocolVersion})
	must(err)
	defer conn.Close()
	assertMCPSetup := func(expected *api.PreviewBrowserSetup) {
		t.Helper()
		result, err := conn.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_get_preview",
			Arguments: map[string]any{"app": parent.Slug, "preview": frontend.Slug}})
		must(err)
		data, err := json.Marshal(result.StructuredContent)
		must(err)
		var view struct {
			Setup *api.PreviewBrowserSetup `json:"browser_check_setup"`
		}
		must(json.Unmarshal(data, &view))
		if result.IsError || !reflect.DeepEqual(view.Setup, expected) {
			t.Fatalf("hosted MCP lost the browser setup result: %s", data)
		}
	}
	assertMCPSetup(checkout.BrowserCheckSetup)
	runCLI := func(asJSON bool, args ...string) []byte {
		t.Helper()
		flags := []string{"--non-interactive"}
		if asJSON {
			flags = append(flags, "--json")
		}
		cmd := exec.CommandContext(ctx, cli, append(append(flags, "preview"), args...)...)
		cmd.Env = append(os.Environ(), "GREGALE_API_URL="+customer.URL, "GREGALE_TOKEN="+token)
		data, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("CLI %v: %s (%v)", args, data, err)
		}
		return data
	}
	if cli != "" {
		for _, command := range []string{"show", "wait"} {
			output := string(runCLI(false, command, frontend.Slug))
			if !strings.Contains(output, "Run actions/checkout@v7") || !strings.Contains(output, checkout.BrowserCheckSetup.GitHubJob.URL) {
				t.Fatalf("CLI %s omitted the checkout failure: %s", command, output)
			}
		}
	}
	var forbidden *api.APIError
	_, err = client.PlanPreviewBrowserRetry(ctx, frontend.Slug, parent.Slug)
	if !errors.As(err, &forbidden) || forbidden.Problem.Code != "github_actions_write_required" {
		t.Fatalf("read-only GitHub installation could review a write: %v", err)
	}
	github.allowReruns.Store(true)
	var review api.PreviewBrowserRetry
	if cli != "" {
		must(json.Unmarshal(runCLI(true, "retry-browser-check", frontend.Slug), &review))
	} else {
		review, err = client.PlanPreviewBrowserRetry(ctx, frontend.Slug, parent.Slug)
		must(err)
	}
	if review.ID == "" || review.Status != api.PreviewBrowserRetryPlanned || review.Job.DeploymentID != fixed ||
		review.Job.JobID != "9001" || review.Job.RunID != "910" || review.NextAttempt != 2 {
		t.Fatalf("review did not pin the checkout failure: %+v", review)
	}
	retryTool := func(name string) api.PreviewBrowserRetry {
		t.Helper()
		result, err := conn.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: map[string]any{
			"app": parent.Slug, "preview": frontend.Slug, "plan_id": review.ID,
		}})
		must(err)
		if result.IsError {
			t.Fatalf("hosted MCP retry %s: %+v", name, result)
		}
		data, err := json.Marshal(result.StructuredContent)
		must(err)
		var receipt api.PreviewBrowserRetry
		must(json.Unmarshal(data, &receipt))
		if receipt.ID != review.ID {
			t.Fatalf("hosted MCP changed the retry identity: %s", data)
		}
		return receipt
	}
	uncertain := retryTool("gregale_apply_preview_browser_retry")
	if uncertain.Status != api.PreviewBrowserRetryUnknown || rerunRequests.Load() != 1 {
		t.Fatalf("lost GitHub response did not retain one attempt: %+v (POST count %d)", uncertain, rerunRequests.Load())
	}
	repeated, err := client.ApplyPreviewBrowserRetry(ctx, frontend.Slug, review.ID, parent.Slug)
	must(err)
	if repeated.Status != api.PreviewBrowserRetryUnknown || rerunRequests.Load() != 1 {
		t.Fatalf("replaying the receipt resent the rerun: %+v (POST count %d)", repeated, rerunRequests.Load())
	}
	// GitHub's run API now observes the second attempt. No release was replaced.
	actionAttempt.Store(&advisoryGitHubAttempt{commit: set.CommitSHA, status: "in_progress", number: 2})
	receipt := retryTool("gregale_get_preview_browser_retry")
	if receipt.Status != api.PreviewBrowserRetryObserved || receipt.Job.DeploymentID != fixed ||
		!strings.HasSuffix(receipt.AttemptURL, "/runs/910/attempts/2") || rerunRequests.Load() != 1 {
		t.Fatalf("wrong recovered rerun: %+v", receipt)
	}
	if cli != "" {
		var tracked api.PreviewBrowserRetry
		must(json.Unmarshal(runCLI(true, "retry-browser-check", frontend.Slug, "--retry", review.ID), &tracked))
		if tracked.ID != receipt.ID || tracked.AttemptURL != receipt.AttemptURL || tracked.Status != receipt.Status {
			t.Fatalf("CLI did not recover the hosted receipt: %+v", tracked)
		}
	}
	rerun := get(api.PreviewBrowserJobRunning, "live", false)
	if job := rerun.BrowserCheckSetup.GitHubJob; job == nil || job.Attempt != 2 || job.DeploymentID != fixed ||
		job.FailedStep != "" || !strings.HasSuffix(job.URL, "/job/9002") {
		t.Fatalf("wrong GitHub rerun: %+v", job)
	}

	start := func(deployment, runID, attempt string, providerID int64) (api.PreviewBrowserCheckGrant, oidc.Claims, api.PreviewBrowserCheckRequest) {
		t.Helper()
		claims := oidc.Claims{Repository: set.RepoFullName, SHA: set.CommitSHA, RunID: runID, RunAttempt: attempt,
			WorkflowRef: set.RepoFullName + "/" + workflow + "@refs/heads/preview"}
		request := api.PreviewBrowserCheckRequest{Environment: true, DeploymentID: deployment, GitHubDeploymentID: providerID,
			PRNumber: set.PRNumber, Spec: spec, SpecSHA256: strings.Repeat("1", 64)}
		otherWorkflow := claims
		otherWorkflow.WorkflowRef = set.RepoFullName + "/.github/workflows/other.yml@refs/heads/preview"
		if _, problem := server.exchangePreviewBrowserCheck(ctx, account, parent.ID, otherWorkflow, request); problem == nil {
			t.Fatal("a different workflow could claim the advisory check")
		}
		grant, problem := server.exchangePreviewBrowserCheck(ctx, account, parent.ID, claims, request)
		if problem != nil || len(grant.WorkloadAccess) != 2 || grant.Check.ID == "" {
			t.Fatalf("private browser grant: %+v (%v)", grant.Check, problem)
		}
		return grant, claims, request
	}
	finish := func(grant api.PreviewBrowserCheckGrant, claims oidc.Claims, request api.PreviewBrowserCheckRequest, fail bool) api.PreviewBrowserCheck {
		t.Helper()
		broken := ""
		request.ObservedWorkloads = []string{web, request.DeploymentID}
		request.Outcome = api.PreviewBrowserCheckPassed
		if fail {
			broken, request.FirstFailure, request.Outcome = request.DeploymentID, "Catalog renders", api.PreviewBrowserCheckFailed
		}
		if runner := os.Getenv("GREGALE_TEST_BROWSER_ENVIRONMENT_RUNNER"); runner != "" {
			request.ObservedWorkloads, request.FirstFailure = runPrivateEnvironmentBrowserFixture(ctx, t, store, grant, frontend, backend, broken, runner)
		}
		if (request.FirstFailure != "") != fail || !slices.Contains(request.ObservedWorkloads, request.DeploymentID) ||
			!slices.Contains(request.ObservedWorkloads, web) {
			t.Fatalf("wrong observations for %s: %+v", request.DeploymentID, request)
		}
		request.CheckID = grant.Check.ID
		out, problem := server.exchangePreviewBrowserCheck(ctx, account, parent.ID, claims, request)
		if problem != nil {
			t.Fatal(problem)
		}
		return out.Check
	}
	proof := func(id string) api.GitHubDeploymentPolicyPatch {
		return api.GitHubDeploymentPolicyPatch{RequirePreviewBrowser: &api.PreviewBrowserRequirement{Preview: frontend.Slug, CheckID: id}}
	}
	reject := func(id string) {
		t.Helper()
		_, err := client.PatchGitHubDeploymentPolicy(ctx, parent.Slug, proof(id))
		var remote *api.APIError
		if !errors.As(err, &remote) || remote.Problem.Status != http.StatusConflict || remote.Problem.Code != "preview_browser_proof_changed" {
			t.Fatalf("unexpected response for an invalid browser proof: %v", err)
		}
	}
	grant, claims, request := start(fixed, "910", "2", 903)
	get(api.PreviewBrowserSetupRunning, "live", false)
	reject(grant.Check.ID)
	passed := finish(grant, claims, request, false)
	ready := get(api.PreviewBrowserSetupPassed, "live", false)
	if ready.BrowserCheck == nil || ready.BrowserCheck.ID != passed.ID || ready.BrowserCheck.DeploymentID != fixed ||
		ready.BrowserCheck.RunAttempt != 2 || !strings.Contains(ready.BrowserCheckSetup.RequireCommand, passed.ID) {
		t.Fatalf("missing exact passing setup proof: %+v", ready)
	}

	assertMCPSetup(ready.BrowserCheckSetup)
	var requiredPolicy api.GitHubDeploymentPolicy
	if cli != "" {
		var shown struct {
			Environment api.PreviewEnvironmentStatusResponse
		}
		must(json.Unmarshal(runCLI(true, "show", frontend.Slug), &shown))
		if shown.Environment.BrowserCheckSetup == nil || *shown.Environment.BrowserCheckSetup != *ready.BrowserCheckSetup {
			t.Fatalf("CLI lost setup proof: %+v", shown)
		}
		must(json.Unmarshal(runCLI(true, "require-browser-check", frontend.Slug, "--browser-check", passed.ID), &requiredPolicy))
	} else {
		requiredPolicy, err = client.PatchGitHubDeploymentPolicy(ctx, parent.Slug, proof(passed.ID))
		must(err)
	}
	if requiredPolicy.PreviewBrowserAdvisory || requiredPolicy.PreviewBrowserSpec != spec {
		t.Fatalf("policy was not made required: %+v", requiredPolicy)
	}
	get("", "live", true)
	_, err = client.PatchGitHubDeploymentPolicy(ctx, parent.Slug, proof(passed.ID))
	must(err)

	git("commit", "--allow-empty", "-qm", "Next preview")
	nextHead()
	broken := deploy(backend, set.CommitSHA, 904)
	reject(passed.ID)
	get(api.PreviewBrowserSetupWaiting, "building", true)
	grant, claims, request = start(broken, "911", "1", 904)
	failed := finish(grant, claims, request, true)
	get("", "failed", true)
	actionAttempt.Store(&advisoryGitHubAttempt{commit: set.CommitSHA, status: "completed", conclusion: "failure",
		number: 1, runID: 911, providerID: 904})
	stale, err := client.PlanPreviewBrowserRetry(ctx, frontend.Slug, parent.Slug)
	must(err)
	git("commit", "--allow-empty", "-qm", "Advance PR before retry")
	github.liveHead.Store(browserRepairGitHead(ctx, t, repo, "HEAD"))
	// The GitHub head advanced before its webhook updated the local preview.
	_, err = client.ApplyPreviewBrowserRetry(ctx, frontend.Slug, stale.ID, parent.Slug)
	var conflict *api.APIError
	if !errors.As(err, &conflict) || conflict.Problem.Code != "preview_browser_retry_stale" || rerunRequests.Load() != 1 {
		t.Fatalf("retry for the old PR head was not refused: %v (POST count %d)", err, rerunRequests.Load())
	}
	t.Logf("Retry %s recovered GitHub run 910 attempt 2 after losing its acknowledgement. One rerun POST was sent. FastAPI release %s was verified; a retry reviewed before the PR advanced was refused.", receipt.ID, fixed)
	t.Logf("Passing browser check %s observed frontend %s and FastAPI release %s. After activation, failure %s blocked FastAPI release %s.",
		passed.ID, web, fixed, failed.ID, broken)
}
