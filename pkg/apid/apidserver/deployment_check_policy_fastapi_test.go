//go:build !no_pg

package apidserver

import (
	"context"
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
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/oidc"
	"github.com/onebox-faas/faas/pkg/previewaccess"
	"github.com/onebox-faas/faas/pkg/session"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestDeploymentCheckPolicyFastAPI(t *testing.T) {
	testDeploymentCheckPolicyFastAPI(t, false)
}

func TestDeploymentCheckRetryFastAPI(t *testing.T) {
	testDeploymentCheckPolicyFastAPI(t, true)
}

func testDeploymentCheckPolicyFastAPI(t *testing.T, exerciseRetry bool) {
	t.Helper()
	fastAPI, cli := os.Getenv("GREGALE_TEST_PREVIEW_PRODUCTION_FASTAPI"), os.Getenv("GREGALE_TEST_PREVIEW_PRODUCTION_CLI")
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
	account, err := store.CreateAccount(ctx, "check-policy@example.test", api.PlanPro)
	must(err)
	key, hash, err := api.GenerateAPIKey()
	must(err)
	_, err = store.CreateAPIKey(ctx, account.ID, hash, "policy-admin", api.ScopesAdminOnly)
	must(err)
	agent, hash, err := api.GenerateAPIKey()
	must(err)
	_, err = store.CreateAPIKey(ctx, account.ID, hash, "policy-agent", []string{api.ScopeAgent, api.ScopeAppsRead, api.ScopeDeployWrite})
	must(err)
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "fastapi-policy", Type: state.AppTypeApp,
		Status: state.AppActive, Visibility: api.AppVisibilityPublic, RequireAuthn: true, RAMMB: 128})
	must(err)
	const repo = "octo/fastapi"
	const workflow = ".github/workflows/staged.yml"
	const contract = workflow + ":API contract"
	const integration = workflow + ":Integration tests"
	sha := strings.Repeat("a", 40)
	must(store.UpsertGithubInstallBinding(ctx, state.GitHubBinding{AppID: app.ID, AccountID: account.ID, BindingID: "fixture", InstallID: 7,
		RepoID: 8, OwnerID: 6, RepoFullName: repo, ProductionBranch: "main"}))
	base, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage,
		RootfsKey: "fixture/rootfs.ext4", TrafficPercent: 100, TrafficPercentExplicit: true})
	must(err)
	must(store.MarkDeploymentLive(ctx, base.ID))
	jobs := make(map[int64]map[string]githubdgrpc.ReleaseJob)
	provider := releaseJobFixture{get: func(target githubdgrpc.ReleaseJobTarget) (githubdgrpc.ReleaseJob, error) {
		job, ok := jobs[target.GitHubDeploymentID][target.Selector]
		if !ok || target.AccountID != account.ID || target.Repository != repo || target.RepositoryID != 8 || target.CommitSHA != sha ||
			target.InstallationID != 7 || target.Branch != "main" {
			t.Errorf("wrong exact CI lookup: %+v", target)
			return job, state.ErrConflict
		}
		return job, nil
	}}
	retryProvider := &deploymentCheckRetryProvider{releaseJobFixture: provider}
	retryProvider.actionsWrite.Store(true)
	sessions, err := session.NewEphemeralManager(sessionCookieLifetime)
	must(err)
	s := newServerWithDeps(store, slog.New(slog.NewTextHandler(t.Output(), nil)), "gregale.dev",
		noopNotifier{}, "", noopMailer{}, retryProvider, sessions, nil, time.Minute, "")
	handler := s.handler()
	customer := httptest.NewServer(handler)
	defer customer.Close()
	admin := api.NewClient(customer.URL, key)
	view := newStagedCheckSurfaceFixture(t, s, handler, customer.URL, cli, agent, account.ID)
	settings, err := admin.SetDeploymentCheckPolicy(ctx, app.Slug, api.SetDeploymentCheckPolicyRequest{
		ExpectedRevision: new(int64), RequiredChecks: []string{integration, contract},
	})
	must(err)
	if settings.Revision != 1 || !reflect.DeepEqual(settings.RequiredChecks, []string{contract, integration}) {
		t.Fatalf("unexpected policy %+v", settings)
	}
	cmd := exec.CommandContext(ctx, cli, "--non-interactive", "--json", "release", "checks", "get", "--app", app.Slug)
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), "GREGALE_API_URL="+customer.URL, "GREGALE_TOKEN="+agent, "XDG_STATE_HOME="+view.stateHome)
	raw, err := cmd.Output()
	must(err)
	var cliPolicy api.DeploymentCheckPolicy
	must(json.Unmarshal(raw, &cliPolicy))
	res, err := view.connection.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_get_deployment_check_policy", Arguments: map[string]any{"app": app.Slug}})
	must(err)
	raw, err = json.Marshal(res.StructuredContent)
	must(err)
	var mcpPolicy api.DeploymentCheckPolicy
	must(json.Unmarshal(raw, &mcpPolicy))
	if res.IsError || !reflect.DeepEqual(cliPolicy, settings) || !reflect.DeepEqual(mcpPolicy, settings) {
		t.Fatalf("policy differed across surfaces: CLI %+v, MCP %+v", cliPolicy, mcpPolicy)
	}

	stage := func(githubID int64, predecessor string) state.Deployment {
		t.Helper()
		policy, problem := s.sourceDeploymentCheckPolicy(ctx, app, api.SourceRefDeployRequest{StageVerificationPath: "/catalog"})
		if problem != nil {
			t.Fatal(problem)
		}
		required := state.StagedGitHubCheck{Policy: &policy, DeploymentScoped: true, Repository: repo,
			RepositoryID: 8, InstallationID: 7, Branch: "main"}
		stages, err := json.Marshal(state.StageState{StagedResponsePath: "/catalog", StagedPredecessorID: predecessor, StagedGitHubCheck: &required})
		must(err)
		d, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindGitHub, Scope: api.DefaultEnvScope,
			CommitSHA: sha, SourceURL: "github://" + repo + "@" + sha, RootfsKey: "fixture/rootfs.ext4",
			StageState: stages, TrafficPercentExplicit: true})
		must(err)
		receipt, err := apihostingreceipt.Encode(apihostingreceipt.Receipt{SchemaVersion: apihostingreceipt.SchemaVersion,
			AppID: app.ID, DeploymentID: d.ID, Profile: frameworkprofile.Profile{Version: frameworkprofile.Version},
			Smoke: apihostingreceipt.SmokeResult{Status: apihostingreceipt.SmokeVerified, Path: "/catalog", DeploymentID: d.ID,
				StatusCode: 200, Verification: apihostingreceipt.VerificationHTTPHealth, Authentication: apihostingreceipt.AuthenticationPlatformChallenge}})
		must(err)
		_, err = store.UpsertDeploymentHostingReceipt(ctx, d.ID, receipt)
		must(err)
		must(store.MarkDeploymentLive(ctx, d.ID))
		_, err = pool.Exec(ctx, "INSERT INTO github_deployments (deployment_id, github_deployment_id) VALUES ($1, $2)", d.ID, githubID)
		must(err)
		for selector, offset := range map[string]int64{contract: 1, integration: 2} {
			if jobs[githubID] == nil {
				jobs[githubID] = make(map[string]githubdgrpc.ReleaseJob)
			}
			jobs[githubID][selector] = githubdgrpc.ReleaseJob{Status: api.GitHubReleaseCheckPending,
				RunID: githubID + 100, Attempt: 1, JobID: githubID*10 + offset, CheckRunID: githubID*100 + offset}
		}
		return d
	}
	grant := func(d state.Deployment, githubID int64, job githubdgrpc.ReleaseJob) (string, *api.Problem) {
		t.Helper()
		claims := oidc.Claims{Repository: repo, RepositoryID: "8", SHA: sha, WorkflowRef: repo + "/" + workflow + "@refs/heads/main",
			EventName: "deployment_status", RunID: strconv.FormatInt(job.RunID, 10), RunAttempt: strconv.FormatInt(job.Attempt, 10),
			CheckRunID: strconv.FormatInt(job.CheckRunID, 10)}
		out, problem := s.exchangeStagedDeploymentCheck(ctx, account, app.ID, claims, api.StagedDeploymentCheckRequest{
			DeploymentID: d.ID, GitHubDeploymentID: githubID,
		})
		if problem != nil {
			return "", problem
		}
		link, err := url.Parse(out.AccessURL)
		must(err)
		if out.DeploymentID != d.ID || link.Fragment == "" || out.Path != "/catalog" {
			t.Fatal("wrong private deployment grant")
		}
		return link.Fragment, nil
	}
	checkResponse := func(d state.Deployment, token string, want int) {
		t.Helper()
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, fastAPI+"/"+d.ID+"/catalog", nil)
		must(err)
		if token != "" {
			_, err = store.AuthorizePreviewBrowserGrant(ctx, app.ID, d.ID, previewaccess.TokenDigest(token), time.Now())
			must(err)
			request.Header.Set("X-Fixture-Authorization", "private-preview")
		}
		res, err := http.DefaultClient.Do(request)
		must(err)
		defer res.Body.Close()
		if res.StatusCode != want || want == http.StatusOK && res.Header.Get(api.DeploymentIDHeader) != d.ID {
			t.Fatalf("wrong FastAPI response for %s: %d, %q", d.ID, res.StatusCode, res.Header.Get(api.DeploymentIDHeader))
		}
	}
	runChecks := func(d state.Deployment, providerID int64, contractStatus, integrationStatus string) {
		t.Helper()
		tokens := make(map[string]string, 2)
		for _, selector := range []string{contract, integration} {
			token, problem := grant(d, providerID, jobs[providerID][selector])
			if problem != nil {
				t.Fatal(problem)
			}
			tokens[selector] = token
		}
		for selector, status := range map[string]string{contract: contractStatus, integration: integrationStatus} {
			checkResponse(d, tokens[selector], http.StatusOK)
			job := jobs[providerID][selector]
			job.Status = status
			jobs[providerID][selector] = job
		}
	}
	first := stage(201, base.ID)
	checkResponse(first, "", http.StatusUnauthorized)
	runChecks(first, 201, api.GitHubReleaseCheckPassed, api.GitHubReleaseCheckPassed)
	if policy := view.read(t, admin, first).Evidence.Staging.CheckPolicy; policy.Status != api.GitHubReleaseCheckPassed {
		t.Fatalf("first release policy = %+v", policy)
	}
	var replacedRetry api.DeploymentCheckRetry
	if exerciseRetry {
		failed := jobs[201][integration]
		failed.Status = api.GitHubReleaseCheckFailed
		jobs[201][integration] = failed
		replacedRetry, err = admin.PlanDeploymentCheckRetry(ctx, first.ID, integration)
		must(err)
	}
	second := stage(202, base.ID)
	if _, problem := grant(second, 202, jobs[201][integration]); problem == nil || problem.Status != http.StatusConflict {
		t.Fatalf("the previous deployment could open the same-commit replacement: %+v", problem)
	}
	runChecks(second, 202, api.GitHubReleaseCheckPassed, api.GitHubReleaseCheckFailed)
	blocked := view.read(t, admin, second).Evidence
	if blocker := blocked.Staging.CheckPolicy.Blocker(); blocker == nil || blocker.Job != "Integration tests" ||
		blocker.DeploymentID != second.ID || blocker.Attempt != 1 || blocked.NextAction == nil || blocked.NextAction.URL != blocker.RunURL {
		t.Fatalf("wrong promotion blocker: %+v", blocked)
	}
	if _, err := admin.PatchDeploymentTrafficIfServing(ctx, second.ID, 100, base.ID); err == nil {
		t.Fatal("an incomplete policy moved production traffic")
	}
	retained, err := store.DeploymentByID(ctx, second.ID)
	must(err)
	if retained.TrafficPercent != 0 {
		t.Fatalf("blocked candidate held %d%% traffic", retained.TrafficPercent)
	}
	retry := jobs[202][integration]
	retry.Status, retry.Attempt, retry.JobID, retry.CheckRunID = api.GitHubReleaseCheckPending, 2, 9001, 9002
	var dispatches atomic.Int32
	if exerciseRetry {
		seenRerun := atomic.Bool{}
		initialLookup := retryProvider.get
		retryProvider.get = func(target githubdgrpc.ReleaseJobTarget) (githubdgrpc.ReleaseJob, error) {
			if target.GitHubDeploymentID == 202 && target.Selector == integration && seenRerun.Load() {
				job := jobs[202][integration]
				if job.Attempt == 1 {
					return retry, nil
				}
			}
			return initialLookup(target)
		}
		transport := http.DefaultTransport
		http.DefaultTransport = deploymentCheckRetryTransport{base: transport, post: func(r *http.Request) (*http.Response, error) {
			count := dispatches.Add(1)
			if r.Method != http.MethodPost || r.URL.Path != "/repos/octo/fastapi/actions/jobs/2022/rerun" ||
				r.Header.Get("Authorization") != "Bearer fixture-actions-write" || count != 1 {
				t.Errorf("unexpected GitHub retry (%d) %s %s", count, r.Method, r.URL.Path)
			}
			seenRerun.Store(true)
			return nil, io.ErrUnexpectedEOF
		}}
		t.Cleanup(func() { http.DefaultTransport = transport })
		if _, err := admin.ApplyDeploymentCheckRetry(ctx, first.ID, replacedRetry.ID); !deploymentCheckRetryHasCode(err, "deployment_check_retry_stale") {
			t.Fatalf("retry of replaced deployment did not fail closed: %v", err)
		}
		cliRetry := func(args ...string) api.DeploymentCheckRetry {
			t.Helper()
			command := exec.CommandContext(ctx, cli, append([]string{"--non-interactive", "--json", "release", "checks", "retry", second.ID}, args...)...)
			command.Dir = t.TempDir()
			command.Env = append(os.Environ(), "GREGALE_API_URL="+customer.URL, "GREGALE_TOKEN="+agent, "XDG_STATE_HOME="+view.stateHome)
			raw, err := command.Output()
			if err != nil {
				t.Fatalf("CLI retry failed: %v (%s)", err, raw)
			}
			var receipt api.DeploymentCheckRetry
			must(json.Unmarshal(raw, &receipt))
			return receipt
		}
		plan := cliRetry("--check", integration)
		if plan.Status != api.DeploymentCheckRetryPlanned || plan.DeploymentID != second.ID || plan.PolicyRevision != 1 || plan.JobID != "2022" || plan.Attempt != 1 {
			t.Fatalf("CLI reviewed the wrong retry: %+v", plan)
		}
		retryProvider.actionsWrite.Store(false)
		if _, err := admin.ApplyDeploymentCheckRetry(ctx, second.ID, plan.ID); !deploymentCheckRetryHasCode(err, "github_actions_write_required") || dispatches.Load() != 0 {
			t.Fatalf("missing Actions write dispatched a retry: %v", err)
		}
		retryProvider.actionsWrite.Store(true)
		path := "/v1/deployments/" + second.ID + "/check-retries/" + plan.ID
		request := httptest.NewRequest(http.MethodPost, "https://gregale.dev"+path+"/apply", strings.NewReader("{}")).WithContext(ctx)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Origin", "https://gregale.dev")
		request.Header.Set("Sec-Fetch-Site", "same-origin")
		request.AddCookie(&http.Cookie{Name: sessionCookie, Value: view.browser.session})
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		var applied api.DeploymentCheckRetry
		if recorder.Code != http.StatusOK || json.Unmarshal(recorder.Body.Bytes(), &applied) != nil ||
			applied.Status != api.DeploymentCheckRetryUnknown || applied.ID != plan.ID || dispatches.Load() != 1 {
			t.Fatalf("dashboard lost the retry receipt: %d %s", recorder.Code, recorder.Body)
		}
		call, err := view.connection.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_get_deployment_check_retry",
			Arguments: map[string]any{"app": app.Slug, "deployment_id": second.ID, "retry_id": plan.ID}})
		must(err)
		data, err := json.Marshal(call.StructuredContent)
		must(err)
		var observed api.DeploymentCheckRetry
		must(json.Unmarshal(data, &observed))
		if call.IsError || observed.Status != api.DeploymentCheckRetryObserved || observed.ObservedAttempt != 2 ||
			observed.DeploymentID != second.ID || observed.RunID != plan.RunID || observed.ID != plan.ID {
			t.Fatalf("hosted MCP could not resume the exact GitHub attempt: %+v (%s)", observed, data)
		}
		replayed := cliRetry("--retry", plan.ID, "--apply")
		if !reflect.DeepEqual(replayed, observed) || dispatches.Load() != 1 {
			t.Fatalf("retry replay differed from the durable receipt or redispatched: %+v", replayed)
		}
	}
	jobs[202][integration] = retry
	token, problem := grant(second, 202, retry)
	if problem != nil {
		t.Fatal(problem)
	}
	checkResponse(second, token, http.StatusOK)
	retry.Status = api.GitHubReleaseCheckPassed
	jobs[202][integration] = retry
	passed := view.read(t, admin, second).Evidence.Staging.CheckPolicy
	if passed.Status != api.GitHubReleaseCheckPassed || passed.Checks[0].Attempt != 1 || passed.Checks[1].Attempt != 2 {
		t.Fatalf("wrong attempt combination after retry: %+v", passed)
	}
	promoted, err := admin.PatchDeploymentTrafficIfServing(ctx, second.ID, 100, base.ID)
	must(err)
	if promoted.ID != second.ID || promoted.TrafficPercent != 100 {
		t.Fatalf("wrong promoted deployment: %+v", promoted)
	}
	stale := stage(203, second.ID)
	var policyRetry api.DeploymentCheckRetry
	if exerciseRetry {
		failed := jobs[203][integration]
		failed.Status = api.GitHubReleaseCheckFailed
		jobs[203][integration] = failed
		policyRetry, err = admin.PlanDeploymentCheckRetry(ctx, stale.ID, integration)
		must(err)
	}
	next, err := admin.SetDeploymentCheckPolicy(ctx, app.Slug, api.SetDeploymentCheckPolicyRequest{
		ExpectedRevision: &settings.Revision, RequiredChecks: []string{contract},
	})
	must(err)
	changed := view.read(t, admin, stale).Evidence.Staging.CheckPolicy
	if changed.CurrentRevision != next.Revision || changed.Revision != settings.Revision || changed.Status != api.DeploymentCheckPolicyChanged {
		t.Fatalf("wrong policy revision evidence: %+v", changed)
	}
	proof := state.WithPassingStagedGitHubCheck(ctx, stale, *stale.StagedGitHubRequirement())
	if _, err := store.UpdateDeploymentTraffic(proof, stale.ID, 100, second.ID); !errors.Is(err, state.ErrDeploymentCheckPolicyChanged) {
		t.Fatalf("the database admitted a stale policy after verification: %v", err)
	}
	if exerciseRetry {
		if _, err := admin.ApplyDeploymentCheckRetry(ctx, stale.ID, policyRetry.ID); !deploymentCheckRetryHasCode(err, "deployment_check_retry_stale") ||
			dispatches.Load() != 1 {
			t.Fatalf("a retry from the previous policy reached GitHub: %v", err)
		}
		t.Logf("CLI reviewed the retry for %s, the dashboard applied it, and hosted MCP recovered attempt 2 after GitHub lost its acknowledgement. GitHub received one POST. FastAPI returned HTTP 200 from that exact deployment. Candidate and policy changes rejected stale reviews.", second.ID)
	}
	t.Logf("Private FastAPI candidates %s and %s shared a commit. Integration tests alone blocked the second, then its attempt 2 returned HTTP 200 for %s and unlocked promotion. Revision %d subsequently blocked candidate %s staged under revision %d.",
		first.ID, second.ID, second.ID, next.Revision, stale.ID, settings.Revision)
}

type deploymentCheckRetryProvider struct {
	releaseJobFixture
	actionsWrite atomic.Bool
}

func (p *deploymentCheckRetryProvider) GetInstallationAccess(context.Context, string, int64) (githubdgrpc.InstallationAccess, error) {
	permission := "read"
	if p.actionsWrite.Load() {
		permission = "write"
	}
	return githubdgrpc.InstallationAccess{Permissions: map[string]string{"actions": permission}}, nil
}

func (p *deploymentCheckRetryProvider) MintInstallationToken(context.Context, string, int64) (string, time.Time, error) {
	return "fixture-actions-write", time.Now().Add(time.Minute), nil
}

type deploymentCheckRetryTransport struct {
	base http.RoundTripper
	post func(*http.Request) (*http.Response, error)
}

func (t deploymentCheckRetryTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Hostname() == "api.github.com" {
		return t.post(r)
	}
	return t.base.RoundTrip(r)
}

func deploymentCheckRetryHasCode(err error, code string) bool {
	var response *api.APIError
	return errors.As(err, &response) && response.Problem.Code == code
}
