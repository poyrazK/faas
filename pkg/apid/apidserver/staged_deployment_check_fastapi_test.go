//go:build !no_pg

package apidserver

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
	"github.com/onebox-faas/faas/pkg/oidc"
	"github.com/onebox-faas/faas/pkg/previewaccess"
	"github.com/onebox-faas/faas/pkg/session"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestStagedDeploymentCheckFastAPI(t *testing.T) {
	fastAPI := os.Getenv("GREGALE_TEST_PREVIEW_PRODUCTION_FASTAPI")
	cli := os.Getenv("GREGALE_TEST_PREVIEW_PRODUCTION_CLI")
	if fastAPI == "" || cli == "" {
		t.Skip("set the private FastAPI fixture URL and built CLI path")
	}
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	pool := pgtest.OpenMigrated(t)
	store := state.NewPgStore(pool)
	account, err := store.CreateAccount(ctx, "staged-check@example.test", api.PlanPro)
	must(err)
	key, hash, err := api.GenerateAPIKey()
	must(err)
	_, err = store.CreateAPIKey(ctx, account.ID, hash, "staged-check-admin", api.ScopesAdminOnly)
	must(err)
	agent, hash, err := api.GenerateAPIKey()
	must(err)
	_, err = store.CreateAPIKey(ctx, account.ID, hash, "staged-check-agent", []string{api.ScopeAgent, api.ScopeAppsRead, api.ScopeDeployWrite})
	must(err)
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "fastapi-staged-ci", Type: state.AppTypeApp,
		Status: state.AppActive, Visibility: api.AppVisibilityPublic, RequireAuthn: true, RAMMB: 128})
	must(err)
	const repo = "octo/fastapi"
	const workflow = ".github/workflows/staged-ci.yml"
	sha := strings.Repeat("a", 40)
	must(store.UpsertGithubInstallBinding(ctx, state.GitHubBinding{AppID: app.ID, AccountID: account.ID, BindingID: "fixture",
		InstallID: 7, RepoID: 8, OwnerID: 6, RepoFullName: repo, ProductionBranch: "main"}))
	required := state.StagedGitHubCheck{DeploymentSelector: workflow + ":Production tests", Repository: repo,
		RepositoryID: 8, InstallationID: 7, Branch: "main", DeploymentScoped: true}
	base, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage,
		RootfsKey: "fixture/rootfs.ext4", TrafficPercent: 100, TrafficPercentExplicit: true})
	must(err)
	must(store.MarkDeploymentLive(ctx, base.ID))
	stage := func(githubID int64) state.Deployment {
		t.Helper()
		stages, err := json.Marshal(state.StageState{StagedResponsePath: "/catalog", StagedPredecessorID: base.ID, StagedGitHubCheck: &required})
		must(err)
		d, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindGitHub, Scope: api.DefaultEnvScope,
			CommitSHA: sha, SourceURL: "github://" + repo + "@" + sha, RootfsKey: "fixture/rootfs.ext4",
			StageState: stages, TrafficPercentExplicit: true})
		must(err)
		receipt, err := apihostingreceipt.Encode(apihostingreceipt.Receipt{
			SchemaVersion: apihostingreceipt.SchemaVersion, AppID: app.ID, DeploymentID: d.ID,
			Profile: frameworkprofile.Profile{Version: frameworkprofile.Version},
			Smoke: apihostingreceipt.SmokeResult{Status: apihostingreceipt.SmokeVerified, Path: "/catalog", DeploymentID: d.ID,
				StatusCode: 200, Verification: apihostingreceipt.VerificationHTTPHealth, Authentication: apihostingreceipt.AuthenticationPlatformChallenge},
		})
		must(err)
		_, err = store.UpsertDeploymentHostingReceipt(ctx, d.ID, receipt)
		must(err)
		must(store.MarkDeploymentLive(ctx, d.ID))
		_, err = pool.Exec(ctx, "INSERT INTO github_deployments (deployment_id, github_deployment_id) VALUES ($1, $2)", d.ID, githubID)
		must(err)
		return d
	}
	first := stage(201)
	jobs := map[int64]githubdgrpc.ReleaseJob{
		201: {Status: api.GitHubReleaseCheckPending, RunID: 101, Attempt: 1, JobID: 1001, CheckRunID: 5001},
		202: {Status: api.GitHubReleaseCheckFailed, RunID: 102, Attempt: 1, JobID: 1002, CheckRunID: 5002},
	}
	provider := releaseJobFixture{get: func(target githubdgrpc.ReleaseJobTarget) (githubdgrpc.ReleaseJob, error) {
		job, ok := jobs[target.GitHubDeploymentID]
		if !ok || target.AccountID != account.ID || target.Repository != repo || target.RepositoryID != 8 ||
			target.InstallationID != 7 || target.Branch != "main" || target.CommitSHA != sha || target.Selector != required.JobSelector() {
			t.Fatalf("wrong strict job lookup: %+v", target)
		}
		return job, nil
	}}
	sessions, err := session.NewEphemeralManager(sessionCookieLifetime)
	must(err)
	s := newServerWithDeps(store, slog.New(slog.NewTextHandler(t.Output(), nil)), "gregale.dev",
		noopNotifier{}, "", noopMailer{}, provider, sessions, nil, time.Minute, "")
	handler := s.handler()
	customer := httptest.NewServer(handler)
	defer customer.Close()
	admin := api.NewClient(customer.URL, key)
	claimsFor := func(job githubdgrpc.ReleaseJob) oidc.Claims {
		return oidc.Claims{Repository: repo, RepositoryID: "8", SHA: sha, WorkflowRef: repo + "/" + workflow + "@refs/heads/main",
			EventName: "deployment_status", RunID: strconv.FormatInt(job.RunID, 10), RunAttempt: strconv.FormatInt(job.Attempt, 10),
			CheckRunID: strconv.FormatInt(job.CheckRunID, 10)}
	}
	exchange := func(d state.Deployment, githubID int64, claims oidc.Claims) (api.StagedDeploymentCheckAccess, *api.Problem) {
		return s.exchangeStagedDeploymentCheck(ctx, account, app.ID, claims,
			api.StagedDeploymentCheckRequest{DeploymentID: d.ID, GitHubDeploymentID: githubID})
	}
	fetch := func(d state.Deployment, credential string, code int) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fastAPI+"/"+d.ID+"/catalog", nil)
		must(err)
		if credential != "" {
			_, err := store.AuthorizePreviewBrowserGrant(ctx, app.ID, d.ID, previewaccess.TokenDigest(credential), time.Now().UTC())
			must(err)
			req.Header.Set("X-Fixture-Authorization", "private-preview")
		}
		res, err := http.DefaultClient.Do(req)
		must(err)
		defer res.Body.Close()
		_, err = io.Copy(io.Discard, res.Body)
		must(err)
		if res.StatusCode != code || code == http.StatusOK && res.Header.Get(api.DeploymentIDHeader) != d.ID {
			t.Fatalf("FastAPI returned HTTP %d from %q for %s", res.StatusCode, res.Header.Get(api.DeploymentIDHeader), d.ID)
		}
	}
	open := func(d state.Deployment, githubID int64) string {
		t.Helper()
		access, problem := exchange(d, githubID, claimsFor(jobs[githubID]))
		if problem != nil || access.DeploymentID != d.ID || access.Path != "/catalog" {
			t.Fatalf("the exact job did not receive access: %+v", problem)
		}
		link, err := url.Parse(access.AccessURL)
		must(err)
		if link.Scheme != "https" || link.Path != previewaccess.AccessPath || link.Fragment == "" {
			t.Fatal("the credential did not use the protected preview URL")
		}
		return link.Fragment
	}
	fetch(first, "", http.StatusUnauthorized)
	oldToken := open(first, 201)
	fetch(first, oldToken, http.StatusOK)
	second := stage(202)
	fetch(second, "", http.StatusUnauthorized)
	for _, d := range []state.Deployment{first, second} {
		if _, err := store.AuthorizePreviewBrowserGrant(ctx, app.ID, d.ID, previewaccess.TokenDigest(oldToken), time.Now().UTC()); !errors.Is(err, state.ErrNotFound) {
			t.Fatalf("old credential still opened %s: %v", d.ID, err)
		}
	}
	if _, problem := exchange(second, 202, claimsFor(jobs[201])); problem == nil || problem.Status != http.StatusConflict {
		t.Fatalf("old run could open the replacement: %+v", problem)
	}
	late := jobs[201]
	late.Status = api.GitHubReleaseCheckPassed
	jobs[201] = late
	if _, err := admin.PatchDeploymentTrafficIfServing(ctx, second.ID, 100, base.ID); err == nil {
		t.Fatal("the late result moved traffic to the replacement")
	}
	view := newStagedCheckSurfaceFixture(t, s, handler, customer.URL, cli, agent, account.ID)
	view.require(t, admin, second, api.GitHubReleaseCheckFailed, 1, false)
	unverified := jobs[202]
	unverified.Status = api.GitHubReleaseCheckPassed
	jobs[202] = unverified
	view.require(t, admin, second, api.GitHubReleaseCheckUnavailable, 1, true)
	if _, err := admin.PatchDeploymentTrafficIfServing(ctx, second.ID, 100, base.ID); err == nil {
		t.Fatal("a passing job without exact deployment access moved traffic")
	}
	jobs[202] = githubdgrpc.ReleaseJob{Status: api.GitHubReleaseCheckPending, RunID: 102, Attempt: 2, JobID: 2002, CheckRunID: 6002}
	newToken := open(second, 202)
	fetch(second, newToken, http.StatusOK)
	retry := jobs[202]
	retry.Status = api.GitHubReleaseCheckPassed
	jobs[202] = retry
	view.require(t, admin, second, api.GitHubReleaseCheckPassed, 2, false)
	promoted, err := admin.PatchDeploymentTrafficIfServing(ctx, second.ID, 100, base.ID)
	must(err)
	if promoted.ID != second.ID || promoted.TrafficPercent != 100 {
		t.Fatalf("the retry promoted a different deployment: %+v", promoted)
	}
	t.Logf("A late pass for %s left same-commit candidate %s at 0%%. Its own attempt 2 tested the exact private FastAPI deployment, appeared in the dashboard, CLI, and hosted MCP, and unlocked promotion.", first.ID, second.ID)
}

type stagedCheckSurfaceFixture struct {
	browser                 *comparisonApprovalBrowser
	connection              *mcp.ClientSession
	cli, customerURL, token string
	stateHome               string
}

func newStagedCheckSurfaceFixture(t *testing.T, s *server, handler http.Handler, customerURL, cli, token, accountID string, catalog ...string) stagedCheckSurfaceFixture {
	t.Helper()
	mcpServer := httptest.NewUnstartedServer(nil)
	t.Cleanup(mcpServer.Close)
	mcpURL := "https://" + mcpServer.Listener.Addr().String() + "/mcp"
	var err error
	mcpServer.Config.Handler, err = mcpmanagement.NewHTTPHandler(mcpmanagement.HTTPOptions{
		APIBase: customerURL, ResourceURL: mcpURL, RedirectURIs: []string{"http://127.0.0.1/callback"}, Hosted: true, AgentKeys: true,
		AllowWrites: len(catalog) > 0, AgentKeyToolsetSelection: len(catalog) > 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	mcpServer.StartTLS()
	client := *mcpServer.Client()
	client.Transport = previewInspectionBearer{base: client.Transport, token: token, toolsets: strings.Join(catalog, ",")}
	connection, err := mcp.NewClient(&mcp.Implementation{Name: "staged-check-test", Version: "1"}, nil).Connect(t.Context(),
		&mcp.StreamableClientTransport{Endpoint: mcpURL, HTTPClient: &client, DisableStandaloneSSE: true},
		&mcp.ClientSessionOptions{ProtocolVersion: api.MCPProtocolVersion})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	return stagedCheckSurfaceFixture{browser: newComparisonApprovalBrowser(t.Context(), t, s, handler, accountID), connection: connection,
		cli: cli, customerURL: customerURL, token: token, stateHome: t.TempDir()}
}

func (f stagedCheckSurfaceFixture) require(t *testing.T, admin *api.Client, d state.Deployment, status string, attempt int64, attestationMissing bool) {
	t.Helper()
	timeline := f.read(t, admin, d)
	expected := timeline.Evidence.Staging.GitHubCheck
	if expected == nil || expected.Status != status || expected.Attempt != attempt || expected.DeploymentID != d.ID ||
		expected.DeploymentAttestationMissing != attestationMissing || !strings.HasSuffix(expected.RunURL, "/102/attempts/"+strconv.FormatInt(attempt, 10)) {
		t.Fatalf("wrong exact deployment check: %+v", expected)
	}
}

func (f stagedCheckSurfaceFixture) read(t *testing.T, admin *api.Client, d state.Deployment) api.ReleaseTimeline {
	t.Helper()
	timeline, err := admin.GetReleaseTimeline(t.Context(), d.ID)
	if err != nil || timeline.Evidence == nil || timeline.Evidence.Staging == nil {
		t.Fatalf("no staged release timeline: %+v (%v)", timeline, err)
	}
	sameChecks := func(other *api.ReleaseEvidence) bool {
		return other != nil && reflect.DeepEqual(other.Staging, timeline.Evidence.Staging) &&
			reflect.DeepEqual(other.NextAction, timeline.Evidence.NextAction)
	}
	// The dashboard uses the signed-in timeline endpoint used by its release page.
	page := f.browser.getPage("/v1/deployments/" + d.ID + "/timeline")
	var rendered api.ReleaseTimeline
	if page.Code != http.StatusOK || json.Unmarshal(page.Body.Bytes(), &rendered) != nil || !sameChecks(rendered.Evidence) {
		t.Fatalf("dashboard timeline did not show the exact check: %d %s", page.Code, page.Body)
	}
	cmd := exec.CommandContext(t.Context(), f.cli, "--non-interactive", "--json", "release", "timeline", d.ID)
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), "GREGALE_API_URL="+f.customerURL, "GREGALE_TOKEN="+f.token, "XDG_STATE_HOME="+f.stateHome)
	raw, err := cmd.Output()
	var cli api.ReleaseTimeline
	if err != nil || json.Unmarshal(raw, &cli) != nil || !sameChecks(cli.Evidence) {
		t.Fatalf("CLI returned a different check: %s (%v)", raw, err)
	}
	res, err := f.connection.CallTool(t.Context(), &mcp.CallToolParams{Name: "gregale_get_deployment", Arguments: map[string]any{"deployment_id": d.ID}})
	if err != nil || res.IsError {
		t.Fatalf("hosted MCP did not read the deployment: %+v (%v)", res, err)
	}
	raw, err = json.Marshal(res.StructuredContent)
	var output struct {
		Evidence *api.ReleaseEvidence `json:"release_evidence"`
	}
	if err != nil || json.Unmarshal(raw, &output) != nil || !sameChecks(output.Evidence) {
		t.Fatalf("hosted MCP returned a different check: %s (%v)", raw, err)
	}
	return timeline
}
