//go:build !no_pg

package apidserver

import (
	"bytes"
	"context"
	_ "embed"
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
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/builderd"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/deploymentrebuild"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/oidc"
	"github.com/onebox-faas/faas/pkg/previewaccess"
	"github.com/onebox-faas/faas/pkg/session"
	"github.com/onebox-faas/faas/pkg/state"
)

//go:embed testdata/preview_production_fastapi.py
var rebuildFastAPISource string

func TestDeploymentRebuildFastAPI(t *testing.T) {
	for _, checkScope := range []string{"policy", "commit", "deployment"} {
		t.Run(checkScope, func(t *testing.T) {
			testDeploymentRebuildFastAPI(t, checkScope)
		})
	}
}

func testDeploymentRebuildFastAPI(t *testing.T, checkScope string) {
	fastAPI, cli := os.Getenv("GREGALE_TEST_PREVIEW_PRODUCTION_FASTAPI"), os.Getenv("GREGALE_TEST_PREVIEW_PRODUCTION_CLI")
	if fastAPI == "" || cli == "" {
		t.Skip("set the private FastAPI fixture URL and built CLI path")
	}
	t.Setenv("FAAS_SPOOL_ROOT", t.TempDir())
	t.Setenv("FAAS_SCAN_SPOOL_ROOT", t.TempDir())
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	pool := pgtest.OpenMigrated(t)
	store := state.NewPgStore(pool)
	acct, err := store.CreateAccount(ctx, "rebuild@example.test", api.PlanPro)
	must(err)
	must(store.MarkAccountEmailVerified(ctx, acct.ID))
	adminKey, hash, err := api.GenerateAPIKey()
	must(err)
	_, err = store.CreateAPIKey(ctx, acct.ID, hash, "rebuild-admin", api.ScopesAdminOnly)
	must(err)
	agent, hash, err := api.GenerateAPIKey()
	must(err)
	_, err = store.CreateAPIKey(ctx, acct.ID, hash, "rebuild-agent", []string{api.ScopeAgent, api.ScopeAppsRead, api.ScopeDeployWrite})
	must(err)

	const repo = "octo/fastapi"
	const workflow = ".github/workflows/staged.yml"
	const selector = workflow + ":API contract"
	commit, nextHead := strings.Repeat("a", 40), strings.Repeat("b", 40)
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "fastapi-rebuild", Type: state.AppTypeApp,
		Status: state.AppActive, Visibility: api.AppVisibilityPublic, RequireAuthn: true, RAMMB: 128})
	must(err)
	must(store.UpsertGitHubInstall(ctx, state.GitHubInstall{AccountID: acct.ID, InstallationID: 7, DefaultBranch: "main",
		SealedToken: []byte("fixture-sealed"), TokenExpiresAt: time.Now().Add(time.Hour), AuditGithubLogin: "rebuild-fixture"}))
	must(store.UpsertGithubInstallBinding(ctx, state.GitHubBinding{AppID: app.ID, AccountID: acct.ID, BindingID: "rebuild-fixture",
		InstallID: 7, RepoID: 8, OwnerID: 6, RepoFullName: repo, ProductionBranch: "main"}))
	baseline, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage,
		RootfsKey: "fixture/rootfs.ext4", TrafficPercent: 100, TrafficPercentExplicit: true})
	must(err)
	must(store.MarkDeploymentLive(ctx, baseline.ID))
	archive := buildSourceRefTarGzWithEntries(t, map[string]string{
		"repo/main.py": rebuildFastAPISource, "repo/requirements.txt": "fastapi\nuvicorn\n",
	})
	github := &rebuildGitHubFixture{sourceRefFake: sourceRefFake{
		streamBody: io.NopCloser(bytes.NewReader(archive)), streamBytes: int64(len(archive)), streamSHA: commit,
		mintToken: "fixture-install", mintExpiresAt: time.Now().Add(time.Minute),
		branchSHA: commit, branchFound: true, reposByInstall: map[int64][]Repo{7: {{ID: 8, FullName: repo, Private: true}}},
	}, jobs: map[int64]githubdgrpc.ReleaseJob{}}
	sessions, err := session.NewEphemeralManager(sessionCookieLifetime)
	must(err)
	log := slog.New(slog.NewTextHandler(t.Output(), nil))
	s := newServerWithDeps(store, log, "gregale.dev", noopNotifier{}, "", noopMailer{}, github, sessions, nil, time.Minute, "")
	handler := s.handler()
	customer := httptest.NewServer(handler)
	defer customer.Close()
	admin := api.NewClient(customer.URL, adminKey)
	view := newStagedCheckSurfaceFixture(t, s, handler, customer.URL, cli, agent, acct.ID)
	zero := 0
	request := api.SourceRefDeployRequest{
		Repo: repo, Ref: commit, SourceBranch: "main", NoTriggers: true, TrafficPercent: &zero,
		StageVerificationPath: "/catalog",
	}
	var policyRevision int64
	switch checkScope {
	case "policy":
		policy, err := admin.SetDeploymentCheckPolicy(ctx, app.Slug, api.SetDeploymentCheckPolicyRequest{ExpectedRevision: new(int64), RequiredChecks: []string{selector}})
		must(err)
		policyRevision = policy.Revision
		request.StageBrowserCheckSpec = "tests/production.spec.ts"
	case "commit":
		request.StageGitHubCheck = selector
	case "deployment":
		request.StageDeploymentCheck = selector
	}
	source, err := admin.ReviewSourceRef(ctx, app.Slug, api.SourceReviewRequest{Repo: repo, Ref: commit})
	must(err)
	request.ExpectedSource = &source
	original, err := admin.DeployFromSourceRef(ctx, app.Slug, request)
	must(err)
	if original.BuildID == "" {
		t.Fatalf("missing original build: %+v", original)
	}
	artifact := filepath.Join(t.TempDir(), "fastapi.oci")
	must(os.WriteFile(artifact, []byte("fixture builder output"), 0600))
	vm := &rebuildFixtureVM{artifact: artifact}
	worker := builderd.New(store, noopNotifier{}, vm, builderd.NewCache(t.TempDir()), builderd.NewDetector(), nil, builderd.Config{}, log)
	first, err := worker.ProcessOne(ctx, original.BuildID)
	must(err)
	if first.CacheHit || len(vm.requests) != 1 {
		t.Fatalf("original build did not seed the cache: %+v", first)
	}
	recordReady := func(id string) state.Deployment {
		t.Helper()
		d, err := store.DeploymentByID(ctx, id)
		must(err)
		raw, err := apihostingreceipt.Encode(apihostingreceipt.Receipt{SchemaVersion: apihostingreceipt.SchemaVersion,
			AppID: app.ID, DeploymentID: d.ID, Profile: frameworkprofile.Profile{Version: frameworkprofile.Version},
			Smoke: apihostingreceipt.SmokeResult{Status: apihostingreceipt.SmokeVerified, Path: "/catalog", DeploymentID: d.ID,
				StatusCode: 200, Verification: apihostingreceipt.VerificationHTTPHealth, Authentication: apihostingreceipt.AuthenticationPlatformChallenge}})
		must(err)
		_, err = pool.Exec(ctx, "UPDATE deployments SET rootfs_key = $2 WHERE id = $1", d.ID, "fixture/rootfs.ext4")
		must(err)
		_, err = store.UpsertDeploymentHostingReceipt(ctx, d.ID, raw)
		must(err)
		must(store.MarkDeploymentLive(ctx, d.ID))
		d, err = store.DeploymentByID(ctx, id)
		must(err)
		return d
	}
	recordReady(original.ID)

	runCLIRebuild := func(wantExit int, args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(ctx, cli, append([]string{"--non-interactive", "--json", "release", "rebuild", original.ID}, args...)...)
		cmd.Dir = t.TempDir()
		cmd.Env = append(os.Environ(), "GREGALE_API_URL="+customer.URL, "GREGALE_TOKEN="+agent, "XDG_STATE_HOME="+view.stateHome)
		raw, err := cmd.Output()
		if err == nil && wantExit == 0 {
			return raw
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == wantExit {
			return raw
		}
		t.Fatalf("CLI rebuild expected exit %d: %v, %s", wantExit, err, raw)
		return nil
	}
	runCLI := func(args ...string) api.DeploymentRebuild {
		t.Helper()
		var r api.DeploymentRebuild
		must(json.Unmarshal(runCLIRebuild(0, args...), &r))
		return r
	}
	readMCPWatch := func(id string) deploymentrebuild.Watch {
		t.Helper()
		call, err := view.connection.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_get_deployment_rebuild",
			Arguments: map[string]any{"app": app.Slug, "deployment_id": strings.ReplaceAll(original.ID, "-", ""), "rebuild_id": strings.ReplaceAll(id, "-", "")}})
		must(err)
		raw, err := json.Marshal(call.StructuredContent)
		must(err)
		if call.IsError {
			t.Fatalf("MCP rebuild watch: %s", raw)
		}
		var snapshot deploymentrebuild.Watch
		must(json.Unmarshal(raw, &snapshot))
		return snapshot
	}
	plan := runCLI("--cache", "bypass")
	if plan.OriginalDeploymentID != original.ID || plan.Status != "planned" || plan.CommitSHA != commit ||
		plan.TrafficPercent != 0 || plan.PolicyRevision != policyRevision || len(plan.RequiredChecks) != 1 || plan.RequiredChecks[0] != selector {
		t.Fatalf("unexpected rebuild review: %+v", plan)
	}
	if checkScope == "commit" {
		saved, err := store.GetDeploymentRebuild(ctx, original.ID, plan.ID)
		must(err)
		if saved.CommitCheck != selector || saved.DeploymentCheck != "" {
			t.Fatalf("review lost the original commit-scoped check: %+v", saved)
		}
		// Exercise applying a review saved before the check scope was recorded.
		_, err = pool.Exec(ctx, `UPDATE deployment_rebuilds
			SET review = (review - 'CommitCheck') || jsonb_build_object('DeploymentCheck', $2::text) WHERE id = $1`, plan.ID, selector)
		must(err)
	}
	page := view.browser.getPage("/dashboard/apps/" + app.Slug + "/deployments/" + original.ID + "?rebuild=" + plan.ID)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "Review rebuild") {
		t.Fatalf("dashboard rebuild entry missing: %d", page.Code)
	}

	// The branch moves after review. A new archive request must still ask for
	// the original commit. Capture and discard the dashboard write response.
	github.mux.Lock()
	github.branchSHA = nextHead
	github.streamBody = io.NopCloser(bytes.NewReader(archive))
	branchCalls := github.branchCalls
	github.mux.Unlock()
	path := "/v1/deployments/" + original.ID + "/rebuilds/" + plan.ID + "/apply"
	req := httptest.NewRequest(http.MethodPost, "https://gregale.dev"+path, strings.NewReader("{}")).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://gregale.dev")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: view.browser.session})
	dropped := httptest.NewRecorder()
	handler.ServeHTTP(dropped, req)
	if dropped.Code != http.StatusAccepted {
		t.Fatalf("dashboard apply: %d %s", dropped.Code, dropped.Body)
	}
	recovered := readMCPWatch(plan.ID)
	if recovered.Status != "accepted" || recovered.ID != plan.ID || recovered.DeploymentID == original.ID || recovered.BuildID == "" ||
		recovered.CommitSHA != commit || recovered.TrafficPercent != 0 || recovered.Observation.Phase != "building" || recovered.Observation.Terminal {
		t.Fatalf("MCP recovered the wrong rebuild or progress: %+v", recovered)
	}
	var detached struct {
		deploymentrebuild.Watch
		WatchStatus string `json:"watch_status"`
	}
	must(json.Unmarshal(runCLIRebuild(1, "--rebuild", plan.ID, "--watch", "--timeout", "1s"), &detached))
	if detached.WatchStatus != "timed_out" || detached.BuildID != recovered.BuildID || detached.DeploymentID != recovered.DeploymentID ||
		detached.Observation.Phase != "building" || detached.Observation.Terminal {
		t.Fatalf("the first CLI watch did not retain its exact build after disconnect: %+v", detached)
	}
	replayed := runCLI("--rebuild", plan.ID, "--apply")
	if replayed.BuildID != recovered.BuildID || replayed.DeploymentID != recovered.DeploymentID {
		t.Fatalf("replay created different work: %+v", replayed)
	}
	github.mux.Lock()
	calls, ref, gotBranchCalls := github.streamCalls, github.streamRef, github.branchCalls
	github.mux.Unlock()
	var builds int
	must(pool.QueryRow(ctx, "SELECT count(*) FROM builds b JOIN deployments d ON d.id = b.deployment_id WHERE d.app_id = $1", app.ID).Scan(&builds))
	if calls != 2 || ref != commit || gotBranchCalls != branchCalls || builds != 2 {
		t.Fatalf("rebuild did not use one immutable fetch and build: fetches=%d ref=%s branch reads=%d builds=%d", calls, ref, gotBranchCalls, builds)
	}

	built, err := worker.ProcessOne(ctx, recovered.BuildID)
	must(err)
	if built.CacheHit || len(vm.requests) != 2 {
		t.Fatalf("the warm artifact cache supplied the clean build: %+v", built)
	}
	cold := vm.requests[1]
	if !cold.BypassBuildCache || cold.DependencyCacheKey != "" || cold.DependencyCacheSeedKey != "" ||
		cold.WarmScopeKey != "" || cold.KeepWarm || cold.DeferCacheExport {
		t.Fatalf("clean build received cache or warm state: %+v", cold)
	}
	out := runCLI("--rebuild", plan.ID)
	if out.BuildCacheStatus != api.BuildCacheBypassed || out.BuildStatus != string(state.BuildSucceeded) {
		t.Fatalf("wrong persisted builder decision: %+v", out)
	}

	rebuilt := recordReady(out.DeploymentID)
	_, err = pool.Exec(ctx, "INSERT INTO github_deployments (deployment_id, github_deployment_id) VALUES ($1, 502)", rebuilt.ID)
	must(err)
	if _, err = admin.PatchDeploymentTrafficIfServing(ctx, rebuilt.ID, 100, baseline.ID); err == nil {
		t.Fatal("rebuilt deployment was eligible for traffic before its own checks passed")
	}
	job := githubdgrpc.ReleaseJob{Status: api.GitHubReleaseCheckPending, RunID: 13, Attempt: 1, JobID: 23, CheckRunID: 33}
	claims := oidc.Claims{Repository: repo, RepositoryID: "8", SHA: commit, WorkflowRef: repo + "/" + workflow + "@refs/heads/main",
		EventName: "deployment_status", RunID: strconv.FormatInt(job.RunID, 10), RunAttempt: "1", CheckRunID: strconv.FormatInt(job.CheckRunID, 10)}
	requirement := rebuilt.StagedGitHubRequirement()
	if requirement == nil || requirement.DeploymentScoped != (checkScope != "commit") {
		t.Fatalf("rebuild changed GitHub check scope: %+v", requirement)
	}
	jobDeployment := int64(502)
	if checkScope == "commit" {
		jobDeployment = 0
	}
	github.jobs[jobDeployment] = job
	if requirement.DeploymentScoped {
		access, problem := s.exchangeStagedDeploymentCheck(ctx, acct, app.ID, claims,
			api.StagedDeploymentCheckRequest{DeploymentID: rebuilt.ID, GitHubDeploymentID: 502})
		if problem != nil {
			t.Fatal(problem)
		}
		grant, err := url.Parse(access.AccessURL)
		must(err)
		_, err = store.AuthorizePreviewBrowserGrant(ctx, app.ID, rebuilt.ID, previewaccess.TokenDigest(grant.Fragment), time.Now())
		must(err)
	}
	probe, err := http.NewRequestWithContext(ctx, http.MethodGet, fastAPI+"/"+rebuilt.ID+"/catalog", nil)
	must(err)
	probe.Header.Set("X-Fixture-Authorization", "private-preview")
	res, err := http.DefaultClient.Do(probe)
	must(err)
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || res.Header.Get(api.DeploymentIDHeader) != rebuilt.ID {
		t.Fatalf("FastAPI response: status %d, deployment %q", res.StatusCode, res.Header.Get(api.DeploymentIDHeader))
	}
	job.Status = api.GitHubReleaseCheckFailed
	github.jobs[jobDeployment] = job
	blocked := readMCPWatch(plan.ID)
	if blocked.Observation.Phase != "blocked" || blocked.Observation.Blocker == nil ||
		blocked.Observation.Blocker.Name != selector || blocked.Observation.Blocker.Status != api.GitHubReleaseCheckFailed {
		t.Fatalf("watch reported the wrong blocker: %+v", blocked)
	}
	job.Status = api.GitHubReleaseCheckPassed
	github.jobs[jobDeployment] = job

	if request.StageBrowserCheckSpec != "" {
		browserRequest := api.PreviewBrowserCheckRequest{
			DeploymentID: rebuilt.ID, GitHubDeploymentID: 502, Spec: request.StageBrowserCheckSpec,
		}
		browserClaims := claims
		browserClaims.RunID = "14"
		exchange := func(claims oidc.Claims, request api.PreviewBrowserCheckRequest) (api.PreviewBrowserCheckGrant, *api.Problem) {
			return s.exchangePreviewBrowserCheck(ctx, acct, app.ID, claims, request)
		}
		opened, problem := exchange(browserClaims, browserRequest)
		if problem != nil || opened.AccessURL == "" || opened.Check.Outcome != api.PreviewBrowserCheckRunning {
			t.Fatalf("first browser grant = %+v, %v", opened, problem)
		}
		finish := browserRequest
		finish.Outcome, finish.ObservedDeployment = api.PreviewBrowserCheckPassed, res.Header.Get(api.DeploymentIDHeader)
		passed, problem := exchange(browserClaims, finish)
		if problem != nil || !passed.Check.PassedFor(commit, rebuilt.ID) {
			t.Fatalf("browser pass = %+v, %v", passed, problem)
		}
		browserClaims.RunAttempt = "2"
		reused, problem := exchange(browserClaims, browserRequest)
		if problem != nil || reused.AccessURL != "" || !reused.Check.PassedFor(commit, rebuilt.ID) ||
			reused.Check.WorkflowRunID != browserClaims.RunID || !reused.Check.UpdatedAt.Equal(passed.Check.UpdatedAt) {
			t.Fatalf("rerun did not return only the original passing receipt: %+v, %v", reused, problem)
		}
		wrongDeployment := browserRequest
		wrongDeployment.GitHubDeploymentID++
		if _, problem := exchange(browserClaims, wrongDeployment); problem == nil || problem.Status != http.StatusConflict {
			t.Fatalf("wrong GitHub deployment reused a passing receipt: %v", problem)
		}
		browserClaims.RunID = "15"
		if _, problem := exchange(browserClaims, browserRequest); problem == nil || problem.Status != http.StatusConflict {
			t.Fatalf("another workflow reused a passing receipt: %v", problem)
		}
		var attempt int64
		must(pool.QueryRow(ctx, "SELECT run_attempt FROM deployment_browser_checks WHERE deployment_id = $1", rebuilt.ID).Scan(&attempt))
		if attempt != 1 {
			t.Fatalf("successful workflow attempt changed to %d", attempt)
		}
	}

	// A newer candidate of the same commit is now queued. Both readers
	// must continue to use the first rebuild's IDs and recorded response.
	nextPlan := runCLI("--cache", "reuse")
	github.mux.Lock()
	github.streamBody = io.NopCloser(bytes.NewReader(archive))
	github.mux.Unlock()
	next := runCLI("--rebuild", strings.ReplaceAll(nextPlan.ID, "-", ""), "--apply")
	if next.CommitSHA != commit || next.DeploymentID == rebuilt.ID || next.BuildID == recovered.BuildID ||
		next.BuildStatus != string(state.BuildQueued) {
		t.Fatalf("expected a newer queued same-commit build: %+v", next)
	}
	var terminal deploymentrebuild.Watch
	must(json.Unmarshal(runCLIRebuild(0, "--rebuild", plan.ID, "--watch", "--timeout", "8s"), &terminal))
	mcpWatch := readMCPWatch(plan.ID)
	for _, snapshot := range []deploymentrebuild.Watch{terminal, mcpWatch} {
		proof := snapshot.Observation.HTTPCheck
		if snapshot.BuildID != recovered.BuildID || snapshot.DeploymentID != rebuilt.ID || snapshot.BuildCacheStatus != api.BuildCacheBypassed ||
			snapshot.Observation.Phase != "verified" || !snapshot.Observation.Terminal || proof == nil ||
			proof.DeploymentID != rebuilt.ID || proof.Path != "/catalog" || proof.HTTPStatus != res.StatusCode ||
			!strings.HasSuffix(snapshot.Observation.ReleaseURL, "/dashboard/releases/"+rebuilt.ID) {
			t.Fatalf("watch switched to the newer build or lost exact response evidence: %+v", snapshot)
		}
	}
	t.Logf("The CLI watch timed out with build %s still pinned. After newer same-commit build %s queued, CLI and hosted MCP both reported HTTP 200 from original rebuilt deployment %s.", recovered.BuildID, next.BuildID, rebuilt.ID)
	if got, err := store.DeploymentByID(ctx, baseline.ID); err != nil || got.TrafficPercent != 100 || rebuilt.TrafficPercent != 0 {
		t.Fatalf("rebuild changed traffic: old %d, new %d (%v)", got.TrafficPercent, rebuilt.TrafficPercent, err)
	}
	t.Logf("CLI reviewed %s. Hosted MCP recovered deployment %s and build %s after the dashboard reply was discarded. Builder reported bypassed and FastAPI returned HTTP 200 from %s. The branch had advanced from %s to %s.", plan.ID, rebuilt.ID, out.BuildID, res.Header.Get(api.DeploymentIDHeader), commit, nextHead)
}

type rebuildGitHubFixture struct {
	sourceRefFake
	jobs map[int64]githubdgrpc.ReleaseJob
}

func (g *rebuildGitHubFixture) GetReleaseJob(_ context.Context, target githubdgrpc.ReleaseJobTarget) (githubdgrpc.ReleaseJob, error) {
	return g.jobs[target.GitHubDeploymentID], nil
}

type rebuildFixtureVM struct {
	requests []builderd.VMRequest
	artifact string
}

func (v *rebuildFixtureVM) Spawn(_ context.Context, req builderd.VMRequest) (builderd.BuildHandle, error) {
	v.requests = append(v.requests, req)
	return builderd.BuildHandle{BuildID: req.BuildID}, nil
}

func (v *rebuildFixtureVM) WaitForCompletion(context.Context, builderd.BuildHandle) (builderd.BuildOutcome, error) {
	data, err := os.ReadFile(v.artifact)
	if err != nil {
		return builderd.BuildOutcome{}, err
	}
	path := fmt.Sprintf("%s-%d", v.artifact, len(v.requests))
	err = os.WriteFile(path, data, 0600)
	return builderd.BuildOutcome{OCIImage: path, BuildkitVer: "fixture", RailpackVer: "fixture"}, err
}

func (*rebuildFixtureVM) Cancel(context.Context, string) error { return nil }

func (*rebuildFixtureVM) BuildEnvironment() (builderd.BuildEnvironment, error) {
	return builderd.BuildEnvironment{BuilderBaseIdentity: "sha256:rebuild-fixture", BaseDigest: "sha256:rebuild-fixture", TargetPlatform: "linux/amd64"}, nil
}
