//go:build !no_pg

package apidserver

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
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
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/builderd"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/deploymentrebuild"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/oidc"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/session"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestGitHubActionsPushFastAPI(t *testing.T) {
	testGitHubActionsFastAPI(t, false, false)
}

func TestGitHubCIGatedPushFastAPI(t *testing.T) {
	testGitHubActionsFastAPI(t, true, false)
}

func TestGitHubRebuildRollbackFastAPI(t *testing.T) {
	testGitHubActionsFastAPI(t, true, true)
}

func testGitHubActionsFastAPI(t *testing.T, gated, rollback bool) {
	fastAPI, cli := os.Getenv("GREGALE_TEST_PREVIEW_PRODUCTION_FASTAPI"), os.Getenv("GREGALE_TEST_PREVIEW_PRODUCTION_CLI")
	if fastAPI == "" || cli == "" {
		t.Skip("set the private FastAPI fixture URL and built CLI path")
	}
	t.Setenv("FAAS_SPOOL_ROOT", t.TempDir())
	t.Setenv("FAAS_SCAN_SPOOL_ROOT", t.TempDir())
	pool := pgtest.OpenMigrated(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	store := state.NewPgStore(pool)
	account, err := store.CreateAccount(ctx, "actions-push@example.test", api.PlanPro)
	must(err)
	must(store.MarkAccountEmailVerified(ctx, account.ID))
	newKey := func(label string, scopes []string) string {
		key, hash, err := api.GenerateAPIKey()
		must(err)
		_, err = store.CreateAPIKey(ctx, account.ID, hash, label, scopes)
		must(err)
		return key
	}
	adminKey := newKey("actions test admin", api.ScopesAdminOnly)
	readKey := newKey("actions test agent", []string{api.ScopeAgent, api.ScopeAppsRead})
	const repo = "octo/private-actions-fastapi"
	const delivery = "fixture-actions-push"
	const issuer = "https://token.actions.githubusercontent.com"
	commit := strings.Repeat("a", 40)
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "actions-fastapi", Type: state.AppTypeApp,
		Status: state.AppActive, Visibility: api.AppVisibilityPublic, RequireAuthn: true, RAMMB: 128})
	must(err)
	must(store.UpsertGitHubInstall(ctx, state.GitHubInstall{AccountID: account.ID, InstallationID: 7, DefaultBranch: "main",
		SealedToken: []byte("fixture-sealed"), TokenExpiresAt: time.Now().Add(time.Hour), AuditGithubLogin: "actions-fixture"}))
	must(store.UpsertGithubInstallBinding(ctx, state.GitHubBinding{AppID: app.ID, AccountID: account.ID, BindingID: "actions-fixture",
		InstallID: 7, RepoID: 8, OwnerID: 6, RepoFullName: repo, ProductionBranch: "main"}))
	trigger := state.ProductionTriggerActions
	must(store.UpdateGitHubAppPolicy(ctx, app.ID, account.ID, state.GitHubAppPolicyPatch{ProductionTrigger: &trigger}))
	baseline, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindGitHub,
		SourceURL: "github://" + repo + "@" + commit, CommitSHA: commit, RootfsKey: "fixture/rootfs.ext4", TrafficPercent: 100, TrafficPercentExplicit: true})
	must(err)
	if rollback {
		must(store.SetDeploymentRootfs(ctx, baseline.ID, "fixture/rootfs.ext4", "fixture/rootfs.ext4", 4096))
	}
	must(store.MarkDeploymentLive(ctx, baseline.ID))
	inbox := githubd.NewPGWebhookDeliveryStore(pool)
	_, err = inbox.Enqueue(ctx, githubd.WebhookDelivery{DeliveryID: delivery, EventType: "push", Payload: []byte("{}"),
		InstallationID: 7, RepoFullName: repo, CommitSHA: commit, PushRef: "refs/heads/main"})
	must(err)
	must(inbox.RecordDeliveryTarget(ctx, delivery, account.ID, true, githubd.SkipReasonActionsTrigger))
	must(inbox.Complete(ctx, delivery))

	archive := buildSourceRefTarGzWithEntries(t, map[string]string{
		"repo/main.py": rebuildFastAPISource, "repo/requirements.txt": "fastapi\nuvicorn\n",
	})
	github := &actionsPushGithubFixture{sourceRefFake: sourceRefFake{
		streamBody: io.NopCloser(bytes.NewReader(archive)), streamBytes: int64(len(archive)), streamSHA: commit,
		mintToken: "fixture-install", mintExpiresAt: time.Now().Add(time.Minute),
		branchSHA: commit, branchFound: true, reposByInstall: map[int64][]Repo{7: {{ID: 8, FullName: repo, Private: true}}},
	}, runs: make(map[int64]githubdgrpc.PushWorkflowRun), deploys: make(map[int64]githubdgrpc.PushWorkflowRun)}
	sessions, err := session.NewEphemeralManager(sessionCookieLifetime)
	must(err)
	log := slog.New(slog.NewTextHandler(t.Output(), nil))
	s := newServerWithDeps(store, log, "gregale.dev", noopNotifier{}, "", noopMailer{}, github, sessions, nil, time.Minute, "")
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	must(err)
	s.oidcHandler = &oidcHandler{inner: oidc.NewHandler(oidc.HandlerDeps{
		Verifier: githubPushSignatureVerifier{public: &key.PublicKey}, Lookups: s.oidcAccountLookup(), GitHubCI: s.verifyGitHubCIExchange,
		Policies: storeAsOIDCTrustPolicyStore(store), Tokens: storeAsTokenExchangeStore(store), Log: log,
	})}
	handler := s.handler()
	var interruptPromotion, promotionDisconnected, interruptRollback, rollbackDisconnected atomic.Bool
	var interruptRepairDraft, repairDraftDisconnected atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (promotionDisconnected.Load() && strings.Contains(r.URL.Path, "/deployment-promotions/")) ||
			(rollbackDisconnected.Load() && strings.Contains(r.URL.Path, "/rollbacks/")) {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		dropPromotion := r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/traffic") && interruptPromotion.Swap(false)
		dropRollback := r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/rollback") && interruptRollback.Swap(false)
		dropRepair := r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/repair") && interruptRepairDraft.Swap(false)
		if !dropPromotion && !dropRollback && !dropRepair {
			handler.ServeHTTP(w, r)
			return
		}
		reply := httptest.NewRecorder()
		handler.ServeHTTP(reply, r)
		if dropPromotion && reply.Code == http.StatusOK || dropRollback && reply.Code == http.StatusAccepted || dropRepair && reply.Code == http.StatusOK {
			if dropPromotion {
				promotionDisconnected.Store(true)
			} else if dropRollback {
				rollbackDisconnected.Store(true)
			} else {
				repairDraftDisconnected.Store(true)
			}
			conn, _, err := http.NewResponseController(w).Hijack()
			if err == nil {
				_ = conn.Close()
			} else {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
			return
		}
		for name, values := range reply.Header() {
			w.Header()[name] = values
		}
		w.WriteHeader(reply.Code)
		_, _ = w.Write(reply.Body.Bytes())
	}))
	defer server.Close()
	admin := api.NewClient(server.URL, adminKey)
	view := newStagedCheckSurfaceFixture(t, s, handler, server.URL, cli, readKey, account.ID)
	workflow, waitingStatus, queuedStatus, runningStatus, failedStatus := "", "awaiting_actions", "actions_queued", "actions_running", "actions_failed"
	if gated {
		workflow, waitingStatus, queuedStatus, runningStatus, failedStatus = ".github/workflows/ci.yml", "awaiting_ci", "ci_queued", "ci_running", "ci_failed"
		gate := &api.GitHubCIGate{Workflow: workflow, DeployWorkflow: api.DefaultPreviewBrowserWorkflow}
		configured, err := admin.PatchGitHubDeploymentPolicy(ctx, app.Slug, api.GitHubDeploymentPolicyPatch{CIGate: gate})
		must(err)
		if configured.CIGate == nil || *configured.CIGate != *gate {
			t.Fatalf("CI setup did not persist its two workflow files: %+v", configured)
		}
	}
	github.workflow = workflow

	runCLIOutput := func(want int, asJSON bool, flags ...string) []byte {
		t.Helper()
		args := []string{"--non-interactive"}
		if asJSON {
			args = append(args, "--json")
		}
		args = append(args, "release", "follow", "--app", app.Slug, "--commit", commit, "--timeout", "12s")
		args = append(args, flags...)
		cmd := exec.CommandContext(ctx, cli, args...)
		cmd.Dir = t.TempDir()
		cmd.Env = append(os.Environ(), "GREGALE_API_URL="+server.URL, "GREGALE_TOKEN="+readKey, "XDG_STATE_HOME="+view.stateHome)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		raw, err := cmd.Output()
		exit := 0
		var e *exec.ExitError
		if errors.As(err, &e) {
			exit = e.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		if exit != want {
			t.Fatalf("CLI exit %d, want %d: %s %s", exit, want, raw, &stderr)
		}
		if !asJSON {
			return append(raw, stderr.Bytes()...)
		}
		return raw
	}
	runCLI := func(want int, flags ...string) api.GitHubPushRelease {
		t.Helper()
		var result api.GitHubPushRelease
		must(json.Unmarshal(runCLIOutput(want, true, flags...), &result))
		return result
	}
	readMCP := func(run, attempt, id string, deploy ...string) api.GitHubPushRelease {
		t.Helper()
		args := map[string]any{"app": app.Slug, "commit_sha": commit}
		if run != "" {
			args["run_id"], args["run_attempt"] = run, attempt
		}
		if id != "" {
			args["deployment_id"] = id
		}
		if len(deploy) != 0 {
			args["deploy_run_id"], args["deploy_run_attempt"] = deploy[0], deploy[1]
		}
		call, err := view.connection.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_get_github_push_release", Arguments: args})
		must(err)
		raw, err := json.Marshal(call.StructuredContent)
		must(err)
		if call.IsError {
			t.Fatalf("MCP push workflow: %s", raw)
		}
		var result api.GitHubPushRelease
		must(json.Unmarshal(raw, &result))
		if len(call.Content) != 1 {
			t.Fatalf("expected a text fallback for release status: %+v", call.Content)
		}
		text, ok := call.Content[0].(*mcp.TextContent)
		var fallback api.GitHubPushRelease
		if !ok || json.Unmarshal([]byte(text.Text), &fallback) != nil || !reflect.DeepEqual(fallback, result) {
			t.Fatalf("release status text fallback diverged from the structured result: %s", raw)
		}
		return result
	}

	if pending := readMCP("", "", ""); pending.Status != waitingStatus || pending.Terminal {
		t.Fatalf("workflow not started: %+v", pending)
	}
	github.runs[1] = githubdgrpc.PushWorkflowRun{RunID: 42, Attempt: 1, Status: "queued"}
	if queued := runCLI(0, "--no-wait"); queued.Status != queuedStatus || queued.WatchedRun() == nil || queued.WatchedRun().Attempt != "1" {
		t.Fatalf("queued attempt: %+v", queued)
	}
	failedRun := githubdgrpc.PushWorkflowRun{RunID: 42, Attempt: 1, Status: "completed", Conclusion: "failure"}
	const jobName, failedStep = "FastAPI contract tests", "Run pytest"
	const jobURL = "https://github.com/" + repo + "/actions/runs/42/job/716"
	if gated {
		failedRun.Failure = &githubdgrpc.PushWorkflowFailure{Jobs: []githubdgrpc.PushWorkflowFailedJob{
			{ID: 716, Name: jobName, Conclusion: "failure", FailedStep: failedStep},
		}}
	}
	github.runs[1] = failedRun
	failed := runCLI(1)
	if !reflect.DeepEqual(failed, readMCP("42", "1", "")) || failed.Status != failedStatus ||
		failed.WatchedRun() == nil || failed.WatchedRun().Attempt != "1" || failed.DeploymentID != "" {
		t.Fatalf("attempt one: %+v", failed)
	}
	if gated {
		want := &api.GitHubPushRunFailure{Jobs: []api.GitHubPushFailedJob{
			{ID: "716", Name: jobName, Conclusion: "failure", FailedStep: failedStep, URL: jobURL},
		}}
		if !reflect.DeepEqual(failed.CIRun.Failure, want) {
			t.Fatalf("failed CI job evidence: %+v", failed.CIRun.Failure)
		}
	}
	github.runs[2] = githubdgrpc.PushWorkflowRun{RunID: 42, Attempt: 2, Status: "running"}
	if running := readMCP("", "", ""); running.Status != runningStatus || running.WatchedRun() == nil || running.WatchedRun().Attempt != "2" {
		t.Fatalf("running attempt: %+v", running)
	}

	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, (&jose.SignerOptions{}).WithType("JWT"))
	must(err)
	event, oidcSHA, childRun := "push", commit, "42"
	if gated {
		event, oidcSHA, childRun = "workflow_run", strings.Repeat("b", 40), "84"
		github.runs[2] = githubdgrpc.PushWorkflowRun{RunID: 42, Attempt: 2, Status: "completed", Conclusion: "success"}
		if passed := readMCP("42", "2", ""); passed.Status != "awaiting_ci_deploy" || passed.DeploymentID != "" || passed.Terminal {
			t.Fatalf("passing CI should wait for its deploy: %+v", passed)
		}
		github.deploys[1] = githubdgrpc.PushWorkflowRun{RunID: 84, Attempt: 1, Status: "queued"}
		if queued := readMCP("42", "2", ""); queued.Status != "actions_queued" || queued.ActionsRun == nil || queued.ActionsRun.Attempt != "1" || queued.Terminal {
			t.Fatalf("downstream deploy was not visible before submission: %+v", queued)
		}
	}
	signAttempt := func(attempt string) string {
		raw, err := jwt.Signed(signer).Claims(jwt.Claims{Issuer: issuer, Subject: "repo:" + repo + ":ref:refs/heads/main",
			Audience: jwt.Audience{oidc.DefaultAudience}, Expiry: jwt.NewNumericDate(time.Now().Add(2 * time.Minute))}).Claims(githubPushTestClaims{
			Ref: "refs/heads/main", Event: event, SHA: oidcSHA, Repo: repo, RepoID: "8", RunID: childRun, RunAttempt: attempt,
			WorkflowRef: repo + "/" + api.DefaultPreviewBrowserWorkflow + "@refs/heads/main",
		}).Serialize()
		must(err)
		return raw
	}
	exchange := api.OIDCExchangeRequest{Provider: "github", Audience: oidc.DefaultAudience, App: app.Slug}
	var failedDeploy api.GitHubPushRelease
	const deployStep = "Authenticate with Gregale"
	const deployJobURL = "https://github.com/" + repo + "/actions/runs/84/job/817"
	deployPin := []string{"--run-id", "42", "--run-attempt", "2", "--deploy-run-id", "84", "--deploy-run-attempt", "1"}
	if gated {
		exchange.Token = signAttempt("1")
		exchange.GitHubCI = &api.GitHubCIRunInput{RunID: "42", Attempt: "1", CommitSHA: commit}
		if _, err := admin.PostAuthOidcExchange(ctx, exchange); err == nil {
			t.Fatal("failed CI attempt was accepted as deploy evidence")
		}
		exchange.GitHubCI.Attempt = "2"
		exchange.GitHubCI.CommitSHA = oidcSHA
		if _, err := admin.PostAuthOidcExchange(ctx, exchange); err == nil {
			t.Fatal("downstream attempt authenticated with the wrong upstream commit")
		}
		exchange.GitHubCI.CommitSHA = commit
		github.deploys[1] = githubdgrpc.PushWorkflowRun{RunID: 84, Attempt: 1, Status: "completed", Conclusion: "failure",
			Failure: &githubdgrpc.PushWorkflowFailure{Jobs: []githubdgrpc.PushWorkflowFailedJob{
				{ID: 817, Name: "deploy", Conclusion: "failure", FailedStep: deployStep},
			}}}
		failedDeploy = runCLI(1)
		if failedDeploy.Status != "actions_failed" || !failedDeploy.Terminal || failedDeploy.DeploymentID != "" ||
			failedDeploy.ActionsRun == nil || failedDeploy.ActionsRun.Attempt != "1" ||
			!reflect.DeepEqual(failedDeploy, readMCP("42", "2", "", "84", "1")) {
			t.Fatalf("downstream failure was not surfaced before submission: %+v", failedDeploy)
		}
		github.deploys[2] = githubdgrpc.PushWorkflowRun{RunID: 84, Attempt: 2, Status: "running"}
	}
	exchange.Token = signAttempt("2")
	bearer, err := admin.PostAuthOidcExchange(ctx, exchange)
	must(err)
	zero := 0
	action := api.NewClient(server.URL, bearer.Bearer)
	if gated {
		if _, err := action.DeployFromSourceRef(ctx, app.Slug, api.SourceRefDeployRequest{Repo: repo, Ref: oidcSHA, SourceBranch: "main"}); err == nil {
			t.Fatal("workflow_run SHA was accepted as the reviewed upstream commit")
		}
	}
	deployed, err := action.DeployFromSourceRef(ctx, app.Slug, api.SourceRefDeployRequest{Repo: repo, Ref: commit, SourceBranch: "main", TrafficPercent: &zero, NoTriggers: true})
	must(err)
	if queued := readMCP("42", "2", ""); queued.Status != "queued" || queued.DeploymentID != deployed.ID || queued.BuildID != deployed.BuildID {
		t.Fatalf("unlinked Actions deployment: %+v, submitted %+v", queued, deployed)
	}

	artifact := filepath.Join(t.TempDir(), "actions-fastapi.oci")
	must(os.WriteFile(artifact, []byte("fixture builder output"), 0600))
	worker := builderd.New(store, noopNotifier{}, &rebuildFixtureVM{artifact: artifact}, builderd.NewCache(t.TempDir()), builderd.NewDetector(), nil, builderd.Config{}, log)
	_, err = worker.ProcessOne(ctx, deployed.BuildID)
	must(err)
	smoke := verifyPrivatePushFastAPI(t, fastAPI, app.Slug, deployed.ID)
	receipt, err := apihostingreceipt.Encode(apihostingreceipt.Receipt{SchemaVersion: apihostingreceipt.SchemaVersion, AppID: app.ID,
		DeploymentID: deployed.ID, Profile: frameworkprofile.Profile{Version: frameworkprofile.Version}, Smoke: smoke})
	must(err)
	_, err = pool.Exec(ctx, "UPDATE deployments SET rootfs_key = $2 WHERE id = $1", deployed.ID, "fixture/rootfs.ext4")
	must(err)
	_, err = store.UpsertDeploymentHostingReceipt(ctx, deployed.ID, receipt)
	must(err)
	must(store.MarkDeploymentLive(ctx, deployed.ID))
	beginPushFixtureReadiness(t, ctx, store, deployed.ID)
	_, err = store.CloseDeploymentStage(ctx, deployed.ID, state.StageReadiness, time.Now())
	must(err)
	github.runs[2] = githubdgrpc.PushWorkflowRun{RunID: 42, Attempt: 2, Status: "completed", Conclusion: "success"}

	github.streamBody = io.NopCloser(bytes.NewReader(archive))
	plan, err := admin.PlanDeploymentRebuild(ctx, baseline.ID, api.DeploymentRebuildCacheBypass)
	must(err)
	rebuild, err := admin.ApplyDeploymentRebuild(ctx, baseline.ID, plan.ID)
	must(err)
	if rebuild.DeploymentID == "" || rebuild.DeploymentID == deployed.ID || rebuild.BuildStatus != "queued" || rebuild.CommitSHA != commit {
		t.Fatalf("separate rebuild did not compete: %+v", rebuild)
	}
	got := runCLI(0, "--run-id", "42", "--run-attempt", "2", "--deployment", deployed.ID)
	if !reflect.DeepEqual(got, readMCP("42", "2", deployed.ID)) || !reflect.DeepEqual(got, readMCP("", "", "")) ||
		got.Status != "verified" || got.DeploymentID != deployed.ID || got.BuildID != deployed.BuildID || got.HTTPCheck == nil ||
		got.HTTPCheck.DeploymentID != deployed.ID || got.HTTPCheck.HTTPStatus != http.StatusOK {
		t.Fatalf("wrong deployment or HTTP evidence for attempt two: %+v", got)
	}
	if gated {
		if got.CIRun == nil || got.CIRun.Workflow != workflow || got.CIRun.ID != "42" || got.CIRun.Attempt != "2" || got.CIRun.Failure != nil ||
			got.ActionsRun == nil || got.ActionsRun.ID != "84" || got.ActionsRun.Attempt != "2" {
			t.Fatalf("lost the separate CI and deploy attempts: %+v", got)
		}
		const cardURI = "ui://gregale/github-push-watch.html"
		card, err := view.connection.ReadResource(ctx, &mcp.ReadResourceParams{URI: cardURI})
		if err != nil || len(card.Contents) != 1 || card.Contents[0].URI != cardURI ||
			!strings.Contains(card.Contents[0].Text, "gregale_get_github_push_release") {
			t.Fatalf("hosted production release card unavailable: %v", err)
		}
		github.branchSHA = strings.Repeat("b", 40)
		github.ambiguous = true
		if snapshot := readMCP("", "", ""); snapshot.Status != "ci_ambiguous" {
			t.Fatalf("another same-SHA CI run should require selection: %+v", snapshot)
		}
		if pinned := runCLI(0, "--run-id", "42", "--run-attempt", "2", "--deploy-run-id", "84", "--deploy-run-attempt", "2", "--deployment", deployed.ID); !reflect.DeepEqual(pinned, got) {
			t.Fatalf("pinned release changed after branch advance and an unrelated CI run: %+v", pinned)
		}
		if pinned := runCLI(1, deployPin...); !reflect.DeepEqual(pinned, failedDeploy) ||
			!reflect.DeepEqual(pinned, readMCP("42", "2", "", "84", "1")) || pinned.ActionsRun.Failure == nil ||
			len(pinned.ActionsRun.Failure.Jobs) != 1 || pinned.ActionsRun.Failure.Jobs[0].FailedStep != deployStep ||
			pinned.ActionsRun.Failure.Jobs[0].URL != deployJobURL {
			t.Fatalf("pinned downstream failure changed after retry and branch advance: %+v", pinned)
		}
		deployText := string(runCLIOutput(1, false, deployPin...))
		if !strings.Contains(deployText, deployStep) || !strings.Contains(deployText, deployJobURL) {
			t.Fatalf("CLI omitted the downstream failure evidence: %s", deployText)
		}
		selection := api.GitHubPushRunSelection{RunID: "42", RunAttempt: "2", DeployRunID: "84", DeployRunAttempt: "1"}
		if _, err := admin.GetGitHubPushReleaseSelection(ctx, app.Slug, commit, "main", deployed.ID, selection); err == nil {
			t.Fatal("failed downstream attempt accepted the successful retry's deployment")
		}
		if pinned := runCLI(1, "--run-id", "42", "--run-attempt", "1"); !reflect.DeepEqual(pinned, failed) {
			t.Fatalf("failed CLI attempt changed after branch advance: %+v", pinned)
		}
		text := string(runCLIOutput(1, false, "--run-id", "42", "--run-attempt", "1"))
		for _, want := range []string{jobName, failedStep, jobURL} {
			if !strings.Contains(text, want) {
				t.Fatalf("CLI failure text omitted %q: %s", want, text)
			}
		}
		t.Logf("Pinned CI attempt 42/1 reported job %s and failed step %s after retry and branch advance.", jobName, failedStep)
		t.Logf("CLI and hosted MCP reopened downstream attempt 84/1 with failed step %s after retry and branch advance.", deployStep)
		t.Logf("CI attempt 42/2 and downstream retry 84/2 verified private FastAPI HTTP %d from %s.",
			got.HTTPCheck.HTTPStatus, got.DeploymentID)
		for _, snapshot := range []api.GitHubPushRelease{failedDeploy, got} {
			payload, err := json.Marshal(snapshot)
			must(err)
			t.Logf("Release card snapshot: %s", payload)
		}
	}
	if stale := readMCP("42", "1", ""); !reflect.DeepEqual(stale, failed) {
		t.Fatalf("failed attempt changed after retry: %+v", stale)
	}
	if _, err := admin.GetGitHubPushReleaseAttempt(ctx, app.Slug, commit, "main", rebuild.DeploymentID, "42", "2"); err == nil {
		t.Fatal("same-commit rebuild accepted as the Actions release")
	}
	t.Logf("CLI and hosted MCP kept attempt 1 failed. Attempt 2 released deployment %s with build %s and FastAPI HTTP %d. Same-commit rebuild %s stayed queued.",
		got.DeploymentID, got.BuildID, got.HTTPCheck.HTTPStatus, rebuild.DeploymentID)
	if gated {
		resetSource := func() {
			github.streamBody = io.NopCloser(bytes.NewReader(archive))
		}
		github.branchSHA = commit
		source, err := admin.ReviewSourceRef(ctx, app.Slug, api.SourceReviewRequest{Repo: repo, Ref: commit})
		must(err)
		resetSource()
		exchange.Token = signAttempt("3")
		cred, err := admin.PostAuthOidcExchange(ctx, exchange)
		must(err)
		original, err := api.NewClient(server.URL, cred.Bearer).DeployFromSourceRef(ctx, app.Slug, api.SourceRefDeployRequest{
			Repo: repo, Ref: commit, SourceBranch: "main", ExpectedSource: &source, TrafficPercent: &zero, NoTriggers: true,
			StageVerificationPath: "/catalog",
		})
		must(err)
		logVM := &failedReleaseBuildLogVM{output: "pip: missing dependency gregale-original-fixture"}
		logWorker := builderd.New(store, noopNotifier{}, logVM, builderd.NewCache(t.TempDir()), builderd.NewDetector(), nil, builderd.Config{}, log)
		if _, err := logWorker.ProcessOne(ctx, original.BuildID); err == nil {
			t.Fatal("original fixture build should fail")
		}
		_, err = store.AppendDeploymentLog(ctx, original.ID, "deploy", "UNRELATED_DEPLOY_STAGE_FIXTURE")
		must(err)
		failed := readMCP("42", "2", original.ID, "84", "3")
		if failed.Status != "failed" || failed.BuildID != original.BuildID {
			t.Fatalf("release card did not pin the failed build: %+v", failed)
		}
		readLogs := func(deploymentID, buildID string, wantError bool) json.RawMessage {
			t.Helper()
			result, err := view.connection.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_get_release_build_logs",
				Arguments: map[string]any{"app": app.Slug, "deployment_id": deploymentID, "build_id": buildID}})
			must(err)
			if result.IsError != wantError {
				t.Fatalf("build log error=%t, want %t: %+v", result.IsError, wantError, result.Content)
			}
			if wantError {
				return nil
			}
			raw, err := json.Marshal(result.StructuredContent)
			must(err)
			if len(result.Content) != 1 {
				t.Fatalf("missing build log text result: %+v", result.Content)
			}
			fallback, ok := result.Content[0].(*mcp.TextContent)
			if !ok || !bytes.Equal(raw, []byte(fallback.Text)) {
				// SDK transports can re-order JSON object fields.
				var a, b any
				if !ok || json.Unmarshal(raw, &a) != nil || json.Unmarshal([]byte(fallback.Text), &b) != nil || !reflect.DeepEqual(a, b) {
					t.Fatal("build log text and structured results diverged")
				}
			}
			return raw
		}
		before := readLogs(original.ID, original.BuildID, false)
		must(store.SetAccountAgentApprovalDefault(ctx, account.ID, []string{api.AgentApprovalProduction}))
		writer := newKey("failed release actions", []string{api.ScopeAgent, api.ScopeAppsRead, api.ScopeDeployWrite})
		recovery := newStagedCheckSurfaceFixture(t, s, handler, server.URL, cli, writer, account.ID, "core", "release")
		type reviewAction struct {
			Tool       string                                `json:"tool"`
			Arguments  deploymentrebuild.FailedReleaseReview `json:"arguments"`
			CLICommand string                                `json:"cli_command"`
		}
		type releaseCard struct {
			api.GitHubPushRelease
			RebuildReview *reviewAction `json:"rebuild_review"`
		}
		call := func(surface stagedCheckSurfaceFixture, tool string, args any, wantError bool) []byte {
			t.Helper()
			result, err := surface.connection.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
			must(err)
			raw, err := json.Marshal(result.StructuredContent)
			must(err)
			if result.IsError != wantError {
				t.Fatalf("MCP %s error=%t, want %t: %s", tool, result.IsError, wantError, raw)
			}
			return raw
		}
		writerAPI := api.NewClient(server.URL, writer)
		ownerAPI := api.NewClient(server.URL, adminKey)
		requestApproval := func(surface stagedCheckSurfaceFixture, tool string, args any) ([]byte, string) {
			t.Helper()
			raw := call(surface, tool, args, true)
			var result struct {
				Code     string `json:"code"`
				Approval struct {
					ID string `json:"id"`
				} `json:"approval"`
			}
			must(json.Unmarshal(raw, &result))
			if result.Code != api.CodeApprovalRequired || !api.ValidDeploymentResponseCheckID(result.Approval.ID) {
				t.Fatalf("review did not request human approval: %s", raw)
			}
			return raw, result.Approval.ID
		}
		releaseArgs := map[string]any{"app": app.Slug, "commit_sha": commit, "deployment_id": original.ID,
			"run_id": "42", "run_attempt": "2", "deploy_run_id": "84", "deploy_run_attempt": "3"}
		readCard := func(surface stagedCheckSurfaceFixture) releaseCard {
			var card releaseCard
			must(json.Unmarshal(call(surface, "gregale_get_github_push_release", releaseArgs, false), &card))
			return card
		}
		readOnly := readCard(view)
		if readOnly.RebuildReview == nil || readOnly.RebuildReview.Tool != "" {
			t.Fatalf("read-only card advertised a rebuild tool: %+v", readOnly.RebuildReview)
		}
		card := readCard(recovery)
		if card.RebuildReview == nil || card.RebuildReview.Tool != "gregale_plan_deployment_rebuild" {
			t.Fatalf("write-enabled card has no rebuild review: %+v", card.RebuildReview)
		}
		var cliCard releaseCard
		cliArgs := []string{"--run-id", "42", "--run-attempt", "2", "--deploy-run-id", "84", "--deploy-run-attempt", "3", "--deployment", original.ID}
		must(json.Unmarshal(runCLIOutput(1, true, cliArgs...), &cliCard))
		if cliCard.RebuildReview == nil || cliCard.RebuildReview.Arguments != card.RebuildReview.Arguments ||
			cliCard.RebuildReview.CLICommand != card.RebuildReview.CLICommand ||
			!strings.Contains(string(runCLIOutput(1, false, cliArgs...)), card.RebuildReview.CLICommand) {
			t.Fatalf("CLI has a different failed-build review: %+v", cliCard.RebuildReview)
		}
		review := card.RebuildReview.Arguments
		if review.BuildID != original.BuildID || review.CommitSHA != commit || review.DeploymentID != original.ID {
			t.Fatalf("wrong rebuild selectors: %+v", review)
		}
		review.CacheMode = api.DeploymentRebuildCacheBypass
		github.branchSHA = oidcSHA
		badReview := review
		badReview.BuildID = deployed.BuildID
		call(recovery, card.RebuildReview.Tool, badReview, true)
		_, reviewApproval := requestApproval(recovery, card.RebuildReview.Tool, review)
		must(store.DecideAgentApproval(ctx, reviewApproval, true, account.ID, "Review the rebuild of the exact staged release"))
		var plan api.DeploymentRebuild
		must(json.Unmarshal(call(recovery, card.RebuildReview.Tool, review, false), &plan))
		if plan.CommitSHA != commit || plan.OriginalDeploymentID != original.ID || plan.TrafficPercent != 0 ||
			plan.Status != "planned" || plan.CacheMode != api.DeploymentRebuildCacheBypass {
			t.Fatalf("wrong rebuild plan: %+v", plan)
		}
		countBuilds := func() int {
			var count int
			must(pool.QueryRow(ctx, "SELECT count(*) FROM builds b JOIN deployments d ON d.id = b.deployment_id WHERE d.app_id = $1", app.ID).Scan(&count))
			return count
		}
		builds, fetches := countBuilds(), github.streamCalls
		receiptArgs := map[string]string{"app": app.Slug, "deployment_id": original.ID, "rebuild_id": plan.ID}
		resetSource()
		// Drop the successful apply response. The exact receipt is already in
		// the review, so the CLI can resume without submitting different work.
		_, rebuildApproval := requestApproval(recovery, "gregale_apply_deployment_rebuild", receiptArgs)
		must(store.DecideAgentApproval(ctx, rebuildApproval, true, account.ID, "Start the exact zero-traffic rebuild"))
		submitted := call(recovery, "gregale_apply_deployment_rebuild", receiptArgs, false)
		var reopenedBuild api.DeploymentRebuild
		must(json.Unmarshal(call(recovery, "gregale_apply_deployment_rebuild", receiptArgs, false), &reopenedBuild))
		if reopenedBuild.ID != plan.ID || reopenedBuild.Status != "accepted" || reopenedBuild.DeploymentID == "" {
			t.Fatalf("reapplying an accepted rebuild did not return its receipt: %+v", reopenedBuild)
		}
		runRebuildOutput := func(exit int, asJSON bool, flags ...string) []byte {
			t.Helper()
			args := []string{"--non-interactive"}
			if asJSON {
				args = append(args, "--json")
			}
			args = append(args, "release", "rebuild", original.ID, "--rebuild", plan.ID)
			cmd := exec.CommandContext(ctx, cli, append(args, flags...)...)
			cmd.Env = append(os.Environ(), "GREGALE_API_URL="+server.URL, "GREGALE_TOKEN="+writer, "XDG_STATE_HOME="+recovery.stateHome)
			cmd.Dir = t.TempDir()
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			raw, err := cmd.Output()
			var e *exec.ExitError
			if errors.As(err, &e) && e.ExitCode() == exit || err == nil && exit == 0 {
				if !asJSON {
					return append(raw, stderr.Bytes()...)
				}
				return raw
			}
			t.Fatalf("CLI rebuild expected exit %d: %v, %s %s", exit, err, raw, &stderr)
			return nil
		}
		runRebuild := func(exit int, flags ...string) []byte {
			t.Helper()
			return runRebuildOutput(exit, true, flags...)
		}
		var second api.DeploymentRebuild
		must(json.Unmarshal(runRebuild(0, "--apply"), &second))
		if second.CommitSHA != commit || second.BuildID == original.BuildID || second.DeploymentID == original.ID {
			t.Fatalf("rebuild should have distinct IDs for the same commit: %+v", second)
		}
		if countBuilds() != builds+1 || github.streamCalls != fetches+1 || github.streamRef != commit {
			t.Fatal("resuming the saved rebuild submitted more than one build or used the advanced branch")
		}
		var interrupted struct {
			deploymentrebuild.Watch
			WatchStatus string `json:"watch_status"`
		}
		must(json.Unmarshal(runRebuild(1, "--watch", "--timeout", "1s"), &interrupted))
		if interrupted.WatchStatus != "timed_out" || interrupted.BuildID != second.BuildID || interrupted.DeploymentID != second.DeploymentID {
			t.Fatalf("detached watch lost its exact receipt: %+v", interrupted)
		}
		queued := call(recovery, "gregale_get_deployment_rebuild", receiptArgs, false)
		logVM.output, logVM.artifact = "gregale-rebuild-fixture", artifact
		_, err = logWorker.ProcessOne(ctx, second.BuildID)
		must(err)
		rebuiltSmoke := verifyPrivatePushFastAPI(t, fastAPI, app.Slug, second.DeploymentID)
		rebuiltReceipt, err := apihostingreceipt.Encode(apihostingreceipt.Receipt{SchemaVersion: apihostingreceipt.SchemaVersion,
			AppID: app.ID, DeploymentID: second.DeploymentID, Profile: frameworkprofile.Profile{Version: frameworkprofile.Version}, Smoke: rebuiltSmoke})
		must(err)
		_, err = pool.Exec(ctx, "UPDATE deployments SET rootfs_key = $2 WHERE id = $1", second.DeploymentID, "fixture/rootfs.ext4")
		must(err)
		_, err = store.UpsertDeploymentHostingReceipt(ctx, second.DeploymentID, rebuiltReceipt)
		must(err)
		must(store.MarkDeploymentLive(ctx, second.DeploymentID))
		rebuilt, err := store.DeploymentByID(ctx, second.DeploymentID)
		must(err)
		serving, err := store.DeploymentByID(ctx, baseline.ID)
		must(err)
		if rebuilt.TrafficPercent != 0 || serving.TrafficPercent != 100 {
			t.Fatalf("rebuild changed production traffic: old %d, new %d", serving.TrafficPercent, rebuilt.TrafficPercent)
		}
		verified := call(recovery, "gregale_get_deployment_rebuild", receiptArgs, false)
		for _, raw := range [][]byte{verified, runRebuild(0, "--watch", "--timeout", "8s")} {
			var watched deploymentrebuild.Watch
			must(json.Unmarshal(raw, &watched))
			proof := watched.Observation.HTTPCheck
			if watched.ID != plan.ID || watched.BuildID != second.BuildID || watched.DeploymentID != second.DeploymentID ||
				watched.BuildCacheStatus != api.BuildCacheBypassed || watched.Observation.Phase != "verified" ||
				proof == nil || proof.DeploymentID != second.DeploymentID || proof.HTTPStatus != http.StatusOK {
				t.Fatalf("watch did not verify the exact cache-bypassed rebuild: %+v", watched)
			}
		}
		type rebuildPromotionView struct {
			deploymentrebuild.Watch
			Action             *rebuildToolReference `json:"release_action"`
			DiagnoseFailure    *rebuildToolReference `json:"diagnose_failure"`
			VerifyRepair       *rebuildToolReference `json:"verify_repair"`
			ReviewRepair       *rebuildToolReference `json:"review_repair"`
			PublishRepairDraft *rebuildToolReference `json:"publish_repair_draft"`
		}
		var staged, cliStaged rebuildPromotionView
		must(json.Unmarshal(verified, &staged))
		must(json.Unmarshal(runRebuild(0, "--watch", "--timeout", "8s"), &cliStaged))
		promotion := staged.Promotion
		if promotion == nil || promotion.Status != deploymentrebuild.PromotionReady || promotion.DeploymentID != second.DeploymentID ||
			promotion.PredecessorDeploymentID != baseline.ID || promotion.TrafficPercent != 0 || promotion.ProposedTrafficPercent != 100 ||
			cliStaged.Promotion == nil || cliStaged.Promotion.Command(app.Slug) != promotion.Command(app.Slug) ||
			staged.Action == nil || staged.Action.Tool != "gregale_plan_promotion" || staged.Action.Arguments["deployment_id"] != second.DeploymentID {
			t.Fatalf("wrong promotion handoff for the rebuilt deployment: %+v, action %+v", promotion, staged.Action)
		}
		if raw := runRebuildOutput(0, false, "--watch", "--timeout", "8s"); !strings.Contains(string(raw), promotion.Command(app.Slug)) {
			t.Fatalf("CLI did not print the exact guarded promotion command: %s", raw)
		}
		var readOnlyPromotion rebuildPromotionView
		must(json.Unmarshal(call(view, "gregale_get_deployment_rebuild", receiptArgs, false), &readOnlyPromotion))
		if readOnlyPromotion.Promotion == nil || readOnlyPromotion.Action != nil {
			t.Fatalf("read-only rebuild watch exposed a write tool or lost evidence: %+v", readOnlyPromotion)
		}
		s.servingPromotionProbe = func(ctx context.Context, slug, _, path string) (routeprobe.ServingResult, error) {
			servingID, err := s.soleProductionDeployment(ctx, app.ID)
			if err != nil {
				return routeprobe.ServingResult{}, fmt.Errorf("production route %s%s: %w", slug, path, err)
			}
			if slug != app.Slug || path != "/catalog" {
				return routeprobe.ServingResult{}, fmt.Errorf("unexpected production route %s%s", slug, path)
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, fastAPI+"/"+servingID+path, nil)
			if err != nil {
				return routeprobe.ServingResult{}, err
			}
			credential := "production"
			if rollback && servingID == second.DeploymentID {
				credential = "production-unavailable"
			}
			req.Header.Set("X-Fixture-Authorization", credential)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return routeprobe.ServingResult{}, err
			}
			defer resp.Body.Close()
			result := routeprobe.ServingResult{URL: "https://" + app.Slug + ".gregale.app" + path,
				DeploymentID: resp.Header.Get(api.DeploymentIDHeader), HTTPStatus: resp.StatusCode}
			if credential == "production-unavailable" {
				body, err := io.ReadAll(resp.Body)
				if err != nil {
					return result, err
				}
				result.RequestID, err = recordProductionFailureFixture(ctx, store, app, result, path, string(body))
				if err != nil {
					return result, err
				}
				now := time.Now()
				journal, err := store.FindRequestIDJournalByAppAndIdentifier(ctx, account.ID, app.ID, result.RequestID, now.Add(-time.Minute), now, now)
				if err != nil {
					return result, err
				}
				_, err = store.InsertLogEvent(ctx, state.LogEvent{AccountID: account.ID, AppID: app.ID,
					OccurredAt: journal.ReceivedAt, DeploymentID: result.DeploymentID, TraceID: journal.TraceID,
					Source: state.LogEventSourceRuntime, Level: "error", Message: resp.Header.Get("X-Fixture-Runtime-Log")})
				if err != nil {
					return result, err
				}
			}
			return result, nil
		}
		newPromotionReview := func() ([]byte, map[string]string) {
			t.Helper()
			raw := call(recovery, staged.Action.Tool, staged.Action.Arguments, false)
			var review struct {
				ID          string `json:"plan_id"`
				Target      string `json:"target_deployment_id"`
				Predecessor string `json:"expected_current_deployment_id"`
			}
			must(json.Unmarshal(raw, &review))
			if review.ID == "" || review.Target != second.DeploymentID || review.Predecessor != baseline.ID {
				t.Fatalf("review targeted another release: %+v", review)
			}
			return raw, map[string]string{"plan_id": review.ID}
		}
		setFixtureServing := func(id string) {
			t.Helper()
			// Simulate a separate traffic writer without changing the staged
			// candidate, creating builds, or going through this reviewed plan.
			_, err := pool.Exec(ctx, "UPDATE deployments SET traffic_percent = CASE WHEN id = $1 THEN 100 ELSE 0 END WHERE app_id = $2 AND status = 'live' AND scope = 'default'", id, app.ID)
			must(err)
		}
		_, staleArgs := newPromotionReview()
		_, staleApproval := requestApproval(recovery, "gregale_promote_deployment", staleArgs)
		setFixtureServing(deployed.ID)
		must(store.DecideAgentApproval(ctx, staleApproval, true, account.ID, "Reviewed the original rebuild"))
		stale := call(recovery, "gregale_promote_deployment", staleArgs, true)
		var staleError struct {
			Code string `json:"code"`
		}
		must(json.Unmarshal(stale, &staleError))
		if staleError.Code != api.CodeTrafficServingChanged && staleError.Code != api.CodeReleaseReviewChanged && staleError.Code != "plan_stale" {
			t.Fatalf("the stale review failed for an unrelated reason: %s", stale)
		}
		current, err := s.soleProductionDeployment(ctx, app.ID)
		must(err)
		if current != deployed.ID {
			t.Fatalf("the stale review moved production traffic to %s: %s", current, stale)
		}
		setFixtureServing(baseline.ID)
		planSnapshot, promotionArgs := newPromotionReview()
		approvalSnapshot, approval := requestApproval(recovery, "gregale_promote_deployment", promotionArgs)
		approved, err := writerAPI.GetAgentApproval(ctx, approval)
		must(err)
		if approved.Status != api.AgentApprovalPending {
			t.Fatalf("approval is not pending: %+v", approved)
		}
		must(store.DecideAgentApproval(ctx, approval, true, account.ID, "Promote the exact rebuilt FastAPI deployment"))
		beforePromotionBuilds := countBuilds()
		interruptPromotion.Store(true)
		call(recovery, "gregale_promote_deployment", promotionArgs, true)
		if !promotionDisconnected.Swap(false) {
			t.Fatal("promotion response was not interrupted after acceptance")
		}
		fresh := newStagedCheckSurfaceFixture(t, s, handler, server.URL, cli, writer, account.ID, "core", "release", "diagnose")
		pendingPromotion := call(fresh, "gregale_get_deployment_rebuild", receiptArgs, false)
		var pending rebuildPromotionView
		must(json.Unmarshal(pendingPromotion, &pending))
		if pending.Promotion == nil || pending.Promotion.Status != api.PromotionServingPending ||
			pending.Promotion.TrafficPercent != 100 || pending.Promotion.DeploymentID != second.DeploymentID ||
			!api.ValidDeploymentAttemptID(pending.Promotion.AttemptID) || pending.Action == nil ||
			pending.Action.Arguments["attempt_id"] != pending.Promotion.AttemptID {
			t.Fatalf("fresh MCP watch could not recover the accepted attempt: %s", pendingPromotion)
		}
		s.runPromotionCheckPass(ctx, store)
		_, verifyApprovalErr := writerAPI.VerifyDeploymentPromotion(ctx, app.Slug, pending.Promotion.AttemptID, api.PromotionServingVerificationRequest{})
		var verifyApproval *api.APIError
		if !errors.As(verifyApprovalErr, &verifyApproval) || verifyApproval.Problem.Code != api.CodeApprovalRequired ||
			verifyApproval.Problem.AgentApproval == nil || !api.ValidDeploymentResponseCheckID(verifyApproval.Problem.AgentApproval.ID) {
			t.Fatalf("expected approval for verification of the exact promotion: %v", verifyApprovalErr)
		}
		must(store.DecideAgentApproval(ctx, verifyApproval.Problem.AgentApproval.ID, true, account.ID, "Verify the accepted promotion on the exact FastAPI deployment"))
		verifyCLI := exec.CommandContext(ctx, cli, "--non-interactive", "--json", "release", "traffic", "verify",
			"--app", app.Slug, "--attempt", pending.Promotion.AttemptID)
		verifyCLI.Dir = t.TempDir()
		verifyCLI.Env = append(os.Environ(), "GREGALE_API_URL="+server.URL, "GREGALE_TOKEN="+writer, "XDG_STATE_HOME="+fresh.stateHome)
		var verifyStderr bytes.Buffer
		verifyCLI.Stderr = &verifyStderr
		raw, err := verifyCLI.Output()
		var exit *exec.ExitError
		if err != nil && (!rollback || !errors.As(err, &exit) || exit.ExitCode() != 1 || len(raw) == 0) {
			t.Fatalf("CLI could not resume the attempt: %s (%v)", verifyStderr.String(), err)
		}
		var cliProduction struct {
			Proof api.PromotionServingVerification `json:"serving_verification"`
		}
		must(json.Unmarshal(raw, &cliProduction))
		finalPromotion := call(fresh, "gregale_get_deployment_rebuild", receiptArgs, false)
		var final rebuildPromotionView
		must(json.Unmarshal(finalPromotion, &final))
		servingStatus, servingHTTP := api.PromotionServingVerified, http.StatusOK
		if rollback {
			servingStatus, servingHTTP = api.PromotionServingFailed, http.StatusServiceUnavailable
		}
		if final.Promotion == nil || final.Promotion.Status != servingStatus ||
			final.Promotion.AttemptID != pending.Promotion.AttemptID || final.Promotion.TrafficPercent != 100 ||
			final.Promotion.Verification == nil || final.BuildID != second.BuildID || final.DeploymentID != second.DeploymentID ||
			*final.Promotion.Verification != cliProduction.Proof || final.Promotion.Verification.ObservedDeploymentID != second.DeploymentID ||
			final.Promotion.Verification.HTTPStatus != servingHTTP || countBuilds() != beforePromotionBuilds {
			t.Fatalf("production did not verify the exact rebuild without another build: %s; CLI %+v", finalPromotion, cliProduction.Proof)
		}
		t.Logf("Promotion review snapshot: %s", planSnapshot)
		t.Logf("Stale promotion rejection: %s", stale)
		t.Logf("Promotion approval snapshot: %s", approvalSnapshot)
		t.Logf("Promotion pending snapshot: %s", pendingPromotion)
		if !rollback {
			t.Logf("Production verified snapshot: %s", finalPromotion)
		} else {
			s.WithRollbackArtifactVerifier(rebuiltRollbackArtifact{})
			from := final.Promotion.Rollback
			if from == nil || from.Status != deploymentrebuild.RollbackReview || from.HTTPStatus != http.StatusServiceUnavailable ||
				from.FailedID != second.DeploymentID || from.TargetID != baseline.ID ||
				final.Action == nil || final.Action.Tool != "gregale_plan_rollback" ||
				final.Action.Arguments["promotion_attempt_id"] != final.Promotion.AttemptID {
				t.Fatalf("failed rebuild did not expose its captured predecessor: %s", finalPromotion)
			}
			var readOnlyFailure rebuildPromotionView
			must(json.Unmarshal(call(view, "gregale_get_deployment_rebuild", receiptArgs, false), &readOnlyFailure))
			if readOnlyFailure.Promotion == nil || readOnlyFailure.Promotion.Rollback == nil ||
				readOnlyFailure.Action != nil || readOnlyFailure.DiagnoseFailure != nil {
				t.Fatalf("read-only rollback watch exposed a write action or lost evidence: %+v", readOnlyFailure)
			}
			reviewRollback := func(args map[string]any) ([]byte, map[string]string) {
				t.Helper()
				raw := call(fresh, final.Action.Tool, args, false)
				var review struct {
					ID      string `json:"plan_id"`
					Target  string `json:"target_deployment_id"`
					Current string `json:"expected_current_deployment_id"`
					Path    string `json:"rollback_verify_path"`
				}
				must(json.Unmarshal(raw, &review))
				if review.ID == "" || review.Target != baseline.ID || review.Current != second.DeploymentID || review.Path != "/catalog" {
					t.Fatalf("rollback review changed the selected pair or GET: %s", raw)
				}
				return raw, map[string]string{"plan_id": review.ID}
			}
			staleReview := map[string]any{"app": app.Slug, "promotion_attempt_id": final.Promotion.AttemptID,
				"reason": "Exercise a stale rollback approval"}
			_, staleArgs := reviewRollback(staleReview)
			_, staleID := requestApproval(fresh, "gregale_apply_rollback", staleArgs)
			newer, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage,
				RootfsKey: "fixture/newer.ext4", TrafficPercent: 0, TrafficPercentExplicit: true})
			must(err)
			must(store.MarkDeploymentLive(ctx, newer.ID))
			setFixtureServing(newer.ID)
			var superseded rebuildPromotionView
			must(json.Unmarshal(call(fresh, "gregale_get_deployment_rebuild", receiptArgs, false), &superseded))
			if superseded.Action != nil || superseded.Promotion == nil || superseded.Promotion.Rollback != nil {
				t.Fatalf("watch offered rollback after production changed: %+v", superseded)
			}
			must(store.DecideAgentApproval(ctx, staleID, true, account.ID, "Reviewed the original rollback"))
			stale := call(fresh, "gregale_apply_rollback", staleArgs, true)
			var staleResult struct {
				Code string `json:"code"`
			}
			must(json.Unmarshal(stale, &staleResult))
			current, err := s.soleProductionDeployment(ctx, app.ID)
			must(err)
			if current != newer.ID || (staleResult.Code != "plan_stale" && staleResult.Code != "rollback_deployment_changed") {
				t.Fatalf("stale rollback must leave the newer deployment serving: %s, %s", current, stale)
			}
			setFixtureServing(second.DeploymentID)
			review, apply := reviewRollback(final.Action.Arguments)
			approvalSnapshot, approvalID := requestApproval(fresh, "gregale_apply_rollback", apply)
			must(store.DecideAgentApproval(ctx, approvalID, true, account.ID, "Restore the captured predecessor"))
			interruptRollback.Store(true)
			call(fresh, "gregale_apply_rollback", apply, true)
			if !rollbackDisconnected.Swap(false) {
				t.Fatal("rollback response was not interrupted after its operation was accepted")
			}
			resumed := newStagedCheckSurfaceFixture(t, s, handler, server.URL, cli, writer, account.ID, "core", "release", "diagnose")
			operationSnapshot := call(resumed, "gregale_get_deployment_rebuild", receiptArgs, false)
			var operationView rebuildPromotionView
			must(json.Unmarshal(operationSnapshot, &operationView))
			if operationView.Promotion == nil || operationView.Promotion.Rollback == nil {
				t.Fatalf("fresh watch could not recover the rollback: %s", operationSnapshot)
			}
			op := operationView.Promotion.Rollback
			if !api.ValidDeploymentResponseCheckID(op.OperationID) || op.TargetID != baseline.ID || op.Status == "complete" ||
				operationView.Action == nil || operationView.Action.Tool != "gregale_get_rollback" ||
				operationView.Action.Arguments["operation_id"] != op.OperationID {
				t.Fatalf("watch recovered the wrong operation: %s", operationSnapshot)
			}
			if op.Status == "preparing" {
				must(store.MarkDeploymentLive(ctx, baseline.ID))
			}
			must(s.checkedRollbackSweep(ctx))
			cutover := call(resumed, "gregale_get_deployment_rebuild", receiptArgs, false)
			var cutoverView rebuildPromotionView
			must(json.Unmarshal(cutover, &cutoverView))
			if cutoverView.Promotion == nil {
				t.Fatalf("watch lost the promotion after rollback: %s", cutover)
			}
			if r := cutoverView.Promotion.Rollback; r == nil || r.OperationID != op.OperationID ||
				r.Status != "complete" || r.TrafficPercent != 100 || r.Verification == nil || r.Verification.Status != api.PromotionServingPending {
				t.Fatalf("routing completion was not separate from response verification: %s", cutover)
			}
			s.runRollbackCheckPass(ctx, store)
			rollbackCLI := exec.CommandContext(ctx, cli, "--non-interactive", "--json", "release", "rollback", "status",
				app.Slug, "--operation", op.OperationID, "--wait")
			rollbackCLI.Dir = t.TempDir()
			rollbackCLI.Env = append(os.Environ(), "GREGALE_API_URL="+server.URL, "GREGALE_TOKEN="+writer, "XDG_STATE_HOME="+resumed.stateHome)
			raw, err := rollbackCLI.Output()
			must(err)
			var cliRollback api.RollbackOperation
			must(json.Unmarshal(raw, &cliRollback))
			proofSnapshot := call(resumed, "gregale_get_deployment_rebuild", receiptArgs, false)
			var proofView rebuildPromotionView
			must(json.Unmarshal(proofSnapshot, &proofView))
			if proofView.Promotion == nil || proofView.Action == nil || proofView.Action.Tool != operationView.Action.Tool {
				t.Fatalf("watch lost the promotion after verification: %s", proofSnapshot)
			}
			var mcpRollback api.RollbackOperation
			must(json.Unmarshal(call(resumed, proofView.Action.Tool, proofView.Action.Arguments, false), &mcpRollback))
			restored := proofView.Promotion.Rollback
			var rollbackCount int
			must(pool.QueryRow(ctx, "SELECT count(*) FROM deployment_rollback_operations WHERE app_id = $1", app.ID).Scan(&rollbackCount))
			if restored == nil || restored.OperationID != op.OperationID || cliRollback.ID != op.OperationID || mcpRollback.ID != op.OperationID ||
				restored.Status != "complete" || restored.TargetID != baseline.ID || restored.TrafficPercent != 100 ||
				restored.Verification == nil || cliRollback.ServingVerification == nil || *restored.Verification != *cliRollback.ServingVerification ||
				mcpRollback.ServingVerification == nil || *restored.Verification != *mcpRollback.ServingVerification ||
				!restored.Verification.VerifiesExpectedDeployment() || restored.Verification.ObservedDeploymentID != baseline.ID ||
				restored.Verification.HTTPStatus != http.StatusOK || restored.Verification.ProductionVerificationPath() != "/catalog" ||
				rollbackCount != 1 || countBuilds() != beforePromotionBuilds {
				t.Fatalf("rollback did not restore and verify the exact predecessor once: %s; CLI %s", proofSnapshot, raw)
			}
			// Reconnect after restoration with a read-only token and the diagnose catalog.
			diagnostics := newStagedCheckSurfaceFixture(t, s, handler, server.URL, cli, readKey, account.ID, "core", "release", "diagnose")
			catalogCount := func() int {
				t.Helper()
				return fastAPICatalogRequestCount(t, ctx, fastAPI)
			}
			beforeDiagnosis := catalogCount()
			_, err = store.InsertLogEvent(ctx, state.LogEvent{AccountID: account.ID, AppID: app.ID,
				OccurredAt: time.Now(), DeploymentID: baseline.ID, TraceID: wire.NewRequestID(),
				Source: state.LogEventSourceRuntime, Level: "error", Message: "Unrelated restored release log"})
			must(err)
			diagnosticWatch := call(diagnostics, "gregale_get_deployment_rebuild", receiptArgs, false)
			var handoff rebuildPromotionView
			must(json.Unmarshal(diagnosticWatch, &handoff))
			attempt := final.Promotion.AttemptID
			requestID := final.Promotion.Verification.RequestID
			if handoff.Promotion == nil || handoff.Promotion.Status != api.PromotionServingSuperseded ||
				handoff.Promotion.Failure == nil || handoff.Promotion.Failure.HTTPStatus != http.StatusServiceUnavailable ||
				handoff.Promotion.Failure.Path != "/catalog" || handoff.DiagnoseFailure == nil ||
				handoff.DiagnoseFailure.Tool != "gregale_get_incident_bundle" ||
				handoff.DiagnoseFailure.Arguments["promotion_attempt_id"] != attempt ||
				handoff.DiagnoseFailure.Arguments["include_runtime_logs"] != true || !api.ValidPromotionServingRequestID(requestID) ||
				bytes.Contains(diagnosticWatch, []byte(requestID)) {
				t.Fatalf("watch lost or leaked the original failed request: %s", diagnosticWatch)
			}
			runDiagnosticCLI := func(args ...string) ([]byte, error) {
				t.Helper()
				command := exec.CommandContext(ctx, cli, append([]string{"--non-interactive"}, args...)...)
				command.Dir = t.TempDir()
				command.Env = append(os.Environ(), "GREGALE_API_URL="+server.URL, "GREGALE_TOKEN="+readKey, "XDG_STATE_HOME="+diagnostics.stateHome)
				return command.CombinedOutput()
			}
			watchOutput, err := runDiagnosticCLI("release", "rebuild", original.ID, "--rebuild", plan.ID, "--watch")
			var watchExit *exec.ExitError
			if !errors.As(err, &watchExit) || watchExit.ExitCode() != 1 ||
				!bytes.Contains(watchOutput, []byte(handoff.Promotion.DiagnosisCommand(app.Slug))) || handoff.Promotion.DiagnosisCommand(app.Slug) == "" {
				t.Fatalf("CLI watch lost the exact investigation command: %s (%v)", watchOutput, err)
			}
			cliArgs := []string{"--json", "release", "diagnose", "--app", app.Slug, "--from-promotion", attempt}
			diagnosisCLI, err := runDiagnosticCLI(cliArgs...)
			must(err)
			var diagnosis struct {
				Evidence api.DebugRequestEvidenceResponse `json:"evidence"`
			}
			must(json.Unmarshal(diagnosisCLI, &diagnosis))
			diagnosisMCP := call(diagnostics, handoff.DiagnoseFailure.Tool, handoff.DiagnoseFailure.Arguments, false)
			var bundle struct {
				PromotionAttemptID string `json:"promotion_attempt_id"`
				Evidence           struct {
					Result struct {
						Request api.DebugTelemetryRequestItem `json:"request"`
					} `json:"result"`
				} `json:"evidence"`
				RuntimeLogs struct {
					Lines []api.DebugEvidenceLogLine `json:"lines"`
				} `json:"runtime_logs"`
			}
			must(json.Unmarshal(diagnosisMCP, &bundle))
			terminalDiagnosis, err := runDiagnosticCLI(cliArgs[1:]...)
			must(err)
			const logText = "Catalog unavailable."
			if r := diagnosis.Evidence.Request; r.RequestID != requestID || r.DeploymentID != second.DeploymentID || r.Status != http.StatusServiceUnavailable ||
				bundle.PromotionAttemptID != attempt || bundle.Evidence.Result.Request.RequestID != requestID ||
				bundle.Evidence.Result.Request.DeploymentID != second.DeploymentID || bundle.Evidence.Result.Request.Status != http.StatusServiceUnavailable ||
				len(diagnosis.Evidence.Logs) != 1 || len(bundle.RuntimeLogs.Lines) != 1 ||
				diagnosis.Evidence.Logs[0].Message != bundle.RuntimeLogs.Lines[0].Message ||
				!strings.Contains(bundle.RuntimeLogs.Lines[0].Message, logText) || !bytes.Contains(terminalDiagnosis, []byte(logText)) ||
				bytes.Contains(diagnosisCLI, []byte("private@example.test")) || bytes.Contains(diagnosisMCP, []byte("private@example.test")) ||
				bytes.Contains(terminalDiagnosis, []byte("private@example.test")) {
				t.Fatalf("investigation did not find the original request and its redacted log: CLI %s; MCP %s", diagnosisCLI, diagnosisMCP)
			}
			bundleWithoutLogs := call(diagnostics, handoff.DiagnoseFailure.Tool, map[string]any{"app": app.Slug, "promotion_attempt_id": attempt}, false)
			if bytes.Contains(bundleWithoutLogs, []byte(logText)) {
				t.Fatalf("incident bundle included runtime logs without an explicit request: %s", bundleWithoutLogs)
			}
			_, err = pool.Exec(ctx, "DELETE FROM request_telemetry WHERE app_id = $1 AND deployment_id = $2", app.ID, second.DeploymentID)
			must(err)
			expired := call(diagnostics, handoff.DiagnoseFailure.Tool, handoff.DiagnoseFailure.Arguments, true)
			afterExpiry := call(diagnostics, "gregale_get_deployment_rebuild", receiptArgs, false)
			expiredCLI, err := runDiagnosticCLI(cliArgs...)
			if err == nil || !bytes.Contains(expiredCLI, []byte("promotion_request_evidence_unavailable")) ||
				!bytes.Contains(expired, []byte("promotion_request_evidence_unavailable")) {
				t.Fatalf("expected an unavailable request: CLI %s (%v); MCP %s", expiredCLI, err, expired)
			}
			if !bytes.Equal(afterExpiry, diagnosticWatch) {
				t.Fatalf("expired evidence changed the recorded failure: %s; %s", diagnosticWatch, afterExpiry)
			}
			current, err = s.soleProductionDeployment(ctx, app.ID)
			must(err)
			diagnosisRequests := catalogCount() - beforeDiagnosis
			if current != baseline.ID || diagnosisRequests != 0 || countBuilds() != beforePromotionBuilds {
				t.Fatal("investigation sent an app request, started a build, or changed production traffic")
			}
			draft := api.RegressionRepairRegistration{PRNumber: 43, FixCommit: strings.Repeat("c", 40),
				BaseCommit: strings.Repeat("b", 40), TestedSourceTree: strings.Repeat("d", 40)}
			hostedBranch := "repair/catalog"
			initialBase := strings.Repeat("1", 40)
			var githubBase atomic.Pointer[string]
			githubBase.Store(&initialBase)
			var remoteDraft atomic.Pointer[replayDraftGitHubPR]
			var remoteCreates atomic.Int32
			var interruptLookup atomic.Bool
			s.replayDraftGitHubTransport = hostedRepairFixtureTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host != "api.github.com" || r.Header.Get("Authorization") != "Bearer fixture-install" {
					t.Errorf("draft call did not use the bound GitHub connection")
					return nil, errors.New("wrong draft transport")
				}
				prefix := "/repos/" + repo
				ref := func(name, sha string) map[string]any {
					return map[string]any{"name": name, "commit": map[string]string{"sha": sha}}
				}
				reply := func(code int, value any) (*http.Response, error) {
					raw, err := json.Marshal(value)
					return &http.Response{StatusCode: code, Body: io.NopCloser(bytes.NewReader(raw)), Header: make(http.Header)}, err
				}
				base := *githubBase.Load()
				switch {
				case r.Method == http.MethodGet && r.URL.Path == prefix+"/branches/main":
					return reply(http.StatusOK, ref("main", base))
				case r.Method == http.MethodGet && r.URL.Path == prefix+"/branches/"+hostedBranch:
					return reply(http.StatusOK, ref(hostedBranch, draft.FixCommit))
				case r.Method == http.MethodGet && r.URL.Path == prefix+"/git/commits/"+draft.FixCommit:
					return reply(http.StatusOK, map[string]any{"sha": draft.FixCommit, "tree": map[string]string{"sha": draft.TestedSourceTree}})
				case r.Method == http.MethodGet && r.URL.Path == prefix+"/compare/"+base+"..."+draft.FixCommit:
					return reply(http.StatusOK, map[string]any{"status": "ahead", "merge_base_commit": map[string]string{"sha": base},
						"files": []map[string]any{{"filename": "main.py", "additions": 2, "deletions": 1}}})
				case r.Method == http.MethodGet && r.URL.Path == prefix+"/pulls":
					if r.URL.Query().Get("head") != "octo:"+hostedBranch || r.URL.Query().Get("state") != "all" {
						t.Errorf("draft lookup did not pin the exact source branch: %s", r.URL)
						return nil, errors.New("wrong draft lookup")
					}
					if interruptLookup.Swap(false) {
						return nil, errors.New("the first reconciliation response was also interrupted")
					}
					if row := remoteDraft.Load(); row != nil {
						return reply(http.StatusOK, []replayDraftGitHubPR{*row})
					}
					return reply(http.StatusOK, []replayDraftGitHubPR{})
				case r.Method == http.MethodPost && r.URL.Path == prefix+"/pulls":
					var input struct {
						Head, Base, Body string
						Draft            bool
					}
					if err := json.NewDecoder(r.Body).Decode(&input); err != nil || !input.Draft || input.Base != "main" ||
						input.Head != hostedBranch || !strings.Contains(input.Body, "gregale-repair-submission:") || base != draft.BaseCommit {
						t.Errorf("hosted publication targeted a different or stale draft: %+v (%v)", input, err)
						return nil, errors.New("unexpected draft publication")
					}
					if remoteCreates.Add(1) != 1 {
						t.Errorf("draft publication was submitted twice")
					}
					pr := replayDraftGitHubPR{Number: 43, State: "open", Draft: true, Body: input.Body}
					pr.Head.Ref, pr.Head.SHA, pr.Head.Repo.ID, pr.Head.Repo.FullName = hostedBranch, draft.FixCommit, 8, repo
					pr.Base.Ref, pr.Base.SHA, pr.Base.Repo.ID, pr.Base.Repo.FullName = "main", base, 8, repo
					remoteDraft.Store(&pr)
					github.repairDraft.Store(&githubdgrpc.CIPullRequest{Number: 43, State: "open", Draft: true,
						HeadSHA: draft.FixCommit, BaseSHA: draft.BaseCommit, BaseBranch: "main",
						HeadRepository: repo, BaseRepository: repo, HeadRepositoryID: 8, BaseRepositoryID: 8})
					interruptLookup.Store(true)
					return nil, errors.New("accepted draft response dropped")
				default:
					t.Errorf("unexpected GitHub repair request %s %s", r.Method, r.URL)
					return reply(http.StatusNotFound, nil)
				}
			})
			report := api.RepairSubmissionReport{Branch: hostedBranch, FixCommit: draft.FixCommit,
				TestedSourceTree: draft.TestedSourceTree, LocalHTTPStatus: http.StatusOK}
			draftSession := newStagedCheckSurfaceFixture(t, s, handler, server.URL, cli, writer, account.ID, "core", "release")
			readDraftReview := func(surface stagedCheckSurfaceFixture, wanted api.PromotionRepairSubmission) ([]byte, *rebuildToolReference) {
				t.Helper()
				raw := call(surface, "gregale_get_deployment_rebuild", receiptArgs, false)
				var view rebuildPromotionView
				must(json.Unmarshal(raw, &view))
				if view.RepairSubmission == nil || !reflect.DeepEqual(*view.RepairSubmission, wanted) || view.PublishRepairDraft == nil ||
					view.PublishRepairDraft.Tool != "gregale_publish_repair_draft" || view.PublishRepairDraft.Arguments["review_id"] != wanted.ReviewID {
					t.Fatalf("the watch did not expose the exact repair submission and its checked evidence: %s", raw)
				}
				return raw, view.PublishRepairDraft
			}
			planDraft := func() api.PromotionRepairSubmission {
				t.Helper()
				p, err := ownerAPI.SavePromotionRepairSubmission(ctx, app.Slug, attempt, report)
				must(err)
				if p.Status != api.RepairSubmissionReview || p.Path != "/catalog" || p.App != app.Slug ||
					p.CompareURL != "https://github.com/"+repo+"/compare/"+p.BaseCommit+"..."+draft.FixCommit ||
					p.BaseCommit != *githubBase.Load() || p.RepairSubmissionReport != report || len(p.Files) != 1 || p.Files[0].Path != "main.py" {
					t.Fatalf("hosted review lost its verified tree, original GET or exact diff: %+v", p)
				}
				return p
			}
			approvalArgs := func(p api.PromotionRepairSubmission) map[string]string {
				return map[string]string{"app": app.Slug, "promotion_attempt_id": attempt, "review_id": p.ReviewID}
			}
			staleDraftReview := planDraft()
			_, staleDraftApproval := requestApproval(draftSession, "gregale_publish_repair_draft", approvalArgs(staleDraftReview))
			githubBase.Store(&draft.BaseCommit)
			must(store.DecideAgentApproval(ctx, staleDraftApproval, true, account.ID, "Reviewed the original repair base"))
			staleDraftResponse := call(draftSession, "gregale_publish_repair_draft", approvalArgs(staleDraftReview), true)
			if !bytes.Contains(staleDraftResponse, []byte(api.CodeReleaseReviewChanged)) || remoteCreates.Load() != 0 {
				t.Fatalf("stale repair review reached the GitHub write: %s", staleDraftResponse)
			}

			freshDraftReview := planDraft()
			if freshDraftReview.ReviewID == staleDraftReview.ReviewID {
				t.Fatal("the changed base retained its old approval binding")
			}
			hostedReviewSnapshot, hostedDraftRef := readDraftReview(draftSession, freshDraftReview)
			draftApprovalSnapshot, draftApproval := requestApproval(draftSession, hostedDraftRef.Tool, approvalArgs(freshDraftReview))
			must(store.DecideAgentApproval(ctx, draftApproval, true, account.ID, "Open the reviewed repair as a draft"))
			incomplete := call(draftSession, hostedDraftRef.Tool, hostedDraftRef.Arguments, true)
			pendingDraftReview := freshDraftReview
			pendingDraftReview.Status = api.RepairSubmissionPending
			freshDraftSession := newStagedCheckSurfaceFixture(t, s, handler, server.URL, cli, writer, account.ID, "core", "release")
			pendingDraftSnapshot, resumeDraft := readDraftReview(freshDraftSession, pendingDraftReview)
			hostedStatusCLI := func(extra ...string) api.PromotionRepairSubmission {
				t.Helper()
				args := append([]string{"--non-interactive", "--json", "release", "submit-fix", "--hosted", "--app", app.Slug, "--from-promotion", attempt}, extra...)
				cmd := exec.CommandContext(ctx, cli, args...)
				cmd.Dir = t.TempDir()
				cmd.Env = append(os.Environ(), "GREGALE_API_URL="+server.URL, "GREGALE_TOKEN="+writer, "XDG_STATE_HOME="+t.TempDir())
				raw, err := cmd.Output()
				if err != nil {
					t.Fatalf("fresh CLI could not read the hosted review: %s (%v)", raw, err)
				}
				var result api.PromotionRepairSubmission
				must(json.Unmarshal(raw, &result))
				return result
			}
			if cliReview := hostedStatusCLI(); !reflect.DeepEqual(cliReview, pendingDraftReview) || remoteCreates.Load() != 1 {
				t.Fatalf("fresh CLI did not recover the same pending review after the dropped write: %+v; %s", cliReview, incomplete)
			}
			_, recoveryApproval := requestApproval(freshDraftSession, resumeDraft.Tool, resumeDraft.Arguments)
			must(store.DecideAgentApproval(ctx, recoveryApproval, true, account.ID, "Reconcile the exact approved repair draft"))
			draftResultSnapshot := call(freshDraftSession, resumeDraft.Tool, resumeDraft.Arguments, false)
			var published api.PromotionRepairSubmission
			must(json.Unmarshal(draftResultSnapshot, &published))
			if published.Status != api.RepairSubmissionDraft || published.PRNumber != draft.PRNumber ||
				published.ReviewID != freshDraftReview.ReviewID || published.PullRequestURL != "https://github.com/"+repo+"/pull/43" ||
				!reflect.DeepEqual(hostedStatusCLI("--recover", freshDraftReview.ReviewID), published) || remoteCreates.Load() != 1 {
				t.Fatalf("reconciliation did not recover exactly one approved draft: %s", draftResultSnapshot)
			}
			t.Logf("Hosted repair review snapshot: %s", hostedReviewSnapshot)
			t.Logf("Hosted repair stale snapshot: %s", staleDraftResponse)
			t.Logf("Hosted repair approval snapshot: %s", draftApprovalSnapshot)
			t.Logf("Hosted repair pending snapshot: %s", pendingDraftSnapshot)
			t.Logf("Hosted repair draft snapshot: %s", draftResultSnapshot)
			interruptRepairDraft.Store(true)
			if _, err := ownerAPI.RegisterPromotionRepairDraft(ctx, app.Slug, attempt, draft); err == nil || !repairDraftDisconnected.Load() {
				t.Fatalf("expected the accepted draft registration response to be lost: %v", err)
			}
			repairSurface := newStagedCheckSurfaceFixture(t, s, handler, server.URL, cli, writer, account.ID, "core", "release", "diagnose")
			repairWatch := func(want string) ([]byte, rebuildPromotionView) {
				t.Helper()
				raw := call(repairSurface, "gregale_get_deployment_rebuild", receiptArgs, false)
				var got rebuildPromotionView
				must(json.Unmarshal(raw, &got))
				if got.Repair == nil || got.Repair.Status != want || got.Repair.FixCommit != draft.FixCommit ||
					got.Repair.Path != "/catalog" || got.Repair.PromotionAttemptID != attempt ||
					got.Repair.PullRequestURL != "https://github.com/"+repo+"/pull/43" {
					t.Fatalf("expected %s for the original draft: %s", want, raw)
				}
				return raw, got
			}
			repairCLI := func(args ...string) []byte {
				t.Helper()
				cmd := exec.CommandContext(ctx, cli, append([]string{"--non-interactive", "--json"}, args...)...)
				cmd.Dir = t.TempDir()
				cmd.Env = append(os.Environ(), "GREGALE_API_URL="+server.URL, "GREGALE_TOKEN="+writer,
					"XDG_STATE_HOME="+t.TempDir())
				raw, err := cmd.Output()
				var exit *exec.ExitError
				if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1 || !bytes.Contains(raw, []byte("\"superseded\""))) {
					t.Fatalf("CLI could not reopen the draft: %s (%v)", raw, err)
				}
				return raw
			}
			pendingDraft, pendingView := repairWatch("pending_preview")
			statusArgs := []string{"release", "submit-fix", "--app", app.Slug, "--from-promotion", attempt, "--status"}
			var statusDraft previewrepro.ProductionFixPreview
			must(json.Unmarshal(repairCLI(statusArgs...), &statusDraft))
			if !reflect.DeepEqual(&statusDraft, pendingView.Repair) || pendingView.VerifyRepair != nil {
				t.Fatalf("fresh CLI and hosted MCP recovered different drafts: %+v; %s", statusDraft, pendingDraft)
			}
			registered, err := ownerAPI.RegisterPromotionRepairDraft(ctx, app.Slug, attempt, draft)
			must(err)
			if registered.RegressionRepairRegistration != draft {
				t.Fatalf("idempotent registration returned another draft: %+v", registered)
			}
			previewSlug, err := api.PRPreviewSlug(app.Slug, draft.PRNumber)
			must(err)
			private, err := store.CreateApp(ctx, state.App{Slug: previewSlug, AccountID: account.ID, Type: state.AppTypeApp,
				Status: state.AppActive, RAMMB: 128, PreviewOfSlug: app.Slug, PreviewPrNumber: draft.PRNumber,
				PreviewPrState: state.PreviewPrStateOpen, RequireAuthn: true})
			must(err)
			must(store.PutPRPreviewSet(ctx, state.PRPreviewSet{InstallationID: 7, RepoFullName: repo, PRNumber: draft.PRNumber,
				CommitSHA: draft.FixCommit, RootAppID: private.ID, MemberAppIDs: []string{private.ID}}))
			fix, err := store.CreateDeployment(ctx, state.Deployment{AppID: private.ID, Kind: state.DeploymentKindPreview,
				CommitSHA: draft.FixCommit, PRNumber: draft.PRNumber, TrafficPercent: 100, TrafficPercentExplicit: true})
			must(err)
			must(store.MarkDeploymentLive(ctx, fix.ID))
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var check api.DeploymentResponseCheckRequest
				if err := json.NewDecoder(r.Body).Decode(&check); err != nil || check.AppID != private.ID ||
					check.Path != "/catalog" || r.URL.Query().Get("deployment_id") != fix.ID {
					t.Errorf("verification requested the wrong private deployment: %v %+v", err, check)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, fastAPI+"/"+fix.ID+check.Path, nil)
				if err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				req.Header.Set("X-Fixture-Authorization", "private-preview")
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadGateway)
					return
				}
				defer resp.Body.Close()
				_ = json.NewEncoder(w).Encode(api.DeploymentResponseCheckResult{AppID: private.ID,
					DeploymentID: resp.Header.Get(api.DeploymentIDHeader), HTTPStatus: resp.StatusCode,
					Scope: api.DefaultEnvScope, InstanceID: fix.ID})
			}))
			t.Cleanup(gateway.Close)
			s.WithGatewaydControlURL(gateway.URL)
			readyDraft, readyView := repairWatch("awaiting_verification")
			if readyView.VerifyRepair == nil || readyView.VerifyRepair.Tool != "gregale_verify_preview" ||
				readyView.VerifyRepair.Arguments["deployment_id"] != fix.ID || readyView.VerifyRepair.Arguments["head"] != draft.FixCommit ||
				readyView.VerifyRepair.Arguments["path"] != "/catalog" {
				t.Fatalf("incorrect preview verification action: %s", readyDraft)
			}
			_, previewApproval := requestApproval(repairSurface, readyView.VerifyRepair.Tool, readyView.VerifyRepair.Arguments)
			must(store.DecideAgentApproval(ctx, previewApproval, true, account.ID, "Verify the exact private preview repair"))
			previewResult := call(repairSurface, readyView.VerifyRepair.Tool, readyView.VerifyRepair.Arguments, false)
			verifiedDraft, draftView := repairWatch("verified")
			watchArgs := []string{"release", "rebuild", original.ID, "--rebuild", plan.ID, "--watch"}
			var cliDraft rebuildPromotionView
			must(json.Unmarshal(repairCLI(watchArgs...), &cliDraft))
			if proof := draftView.Repair.Verification; proof == nil || !proof.Matches(previewSlug, draft.FixCommit, fix.ID) ||
				proof.HTTPStatus != http.StatusOK || !reflect.DeepEqual(cliDraft.Repair, draftView.Repair) {
				t.Fatalf("CLI and hosted MCP did not show the same exact fix proof: %s; %+v", verifiedDraft, cliDraft.Repair)
			}
			changedHead := *github.repairDraft.Load()
			changedHead.HeadSHA = strings.Repeat("e", 40)
			github.repairDraft.Store(&changedHead)
			staleDraft, staleView := repairWatch("commit_changed")
			cliDraft = rebuildPromotionView{}
			must(json.Unmarshal(repairCLI(watchArgs...), &cliDraft))
			current, err = s.soleProductionDeployment(ctx, app.ID)
			must(err)
			if staleView.VerifyRepair != nil || staleView.Repair.Verification != nil || staleView.Repair.DeploymentID != "" ||
				!reflect.DeepEqual(cliDraft.Repair, staleView.Repair) || current != baseline.ID || countBuilds() != beforePromotionBuilds {
				t.Fatalf("new PR head inherited the old check or changed production traffic: %s; %+v", staleDraft, cliDraft.Repair)
			}
			merge := strings.Repeat("f", 40)
			merged := changedHead
			merged.HeadSHA, merged.MergeCommitSHA, merged.State, merged.Draft = draft.FixCommit, merge, "closed", false
			github.repairDraft.Store(&merged)
			_, err = store.RecordPreviewProductionMerge(ctx, state.PreviewProductionMerge{AppID: app.ID,
				PreviewSlug: previewSlug, Repository: repo, Branch: "main", HeadSHA: draft.FixCommit,
				MergeSHA: merge, InstallationID: 7, RepositoryID: 8, PRNumber: draft.PRNumber})
			must(err)
			must(store.ClosePRPreviewSet(ctx, 7, repo, draft.PRNumber))
			_, err = store.ClosePRPreview(ctx, private.ID, time.Now().Add(state.PRPreviewClosedGrace))
			must(err)
			must(newPreviewJanitor(store, noopNotifier{}, nil, s.log, true).
				withClock(func() time.Time { return time.Now().Add(state.PRPreviewClosedGrace + time.Minute) }).sweepOnce(ctx))
			if _, err := store.PRPreviewEnvironmentByRoot(ctx, private.ID); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("expected the verified preview to be torn down: %v", err)
			}
			mergedWithoutRelease, mergedView := repairWatch("merged")
			if mergedView.Repair.Production == nil || mergedView.Repair.Production.Status != "waiting_for_candidate" ||
				mergedView.Repair.Production.MergeCommitSHA != merge || mergedView.ReviewRepair != nil {
				t.Fatalf("retired preview lost the merge or offered promotion too early: %s", mergedWithoutRelease)
			}

			decoy, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage,
				RootfsKey: "fixture/newer-serving.ext4", TrafficPercent: 0, TrafficPercentExplicit: true})
			must(err)
			must(store.MarkDeploymentLive(ctx, decoy.ID))
			stage, err := json.Marshal(state.StageState{StagedResponsePath: "/catalog", StagedPredecessorID: baseline.ID})
			must(err)
			candidate, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindGitHub,
				CommitSHA: merge, SourceURL: "github://" + repo + "@" + merge, GitHubInstallationID: 7, GitHubSourceRef: "main",
				RootfsKey: "fixture/merged-fix.ext4", StageState: stage, TrafficPercent: 0, TrafficPercentExplicit: true})
			must(err)
			must(store.MarkDeploymentLive(ctx, candidate.ID))
			_, unchecked := repairWatch("merged")
			if unchecked.ReviewRepair != nil || unchecked.Repair.Production == nil ||
				unchecked.Repair.Production.Status != "waiting_for_staged_candidate" {
				t.Fatalf("the merged repair was offered before staging passed: %+v", unchecked)
			}

			req, err := http.NewRequestWithContext(ctx, http.MethodGet, fastAPI+"/"+candidate.ID+"/catalog", nil)
			must(err)
			req.Header.Set("X-Fixture-Authorization", "production")
			answer, err := http.DefaultClient.Do(req)
			must(err)
			_ = answer.Body.Close()
			if answer.StatusCode != http.StatusOK || answer.Header.Get(api.DeploymentIDHeader) != candidate.ID {
				t.Fatalf("staged FastAPI check returned HTTP %d from %s", answer.StatusCode, answer.Header.Get(api.DeploymentIDHeader))
			}
			hostingReceipt, err := apihostingreceipt.Encode(apihostingreceipt.Receipt{
				SchemaVersion: apihostingreceipt.SchemaVersion, AppID: app.ID, DeploymentID: candidate.ID,
				Profile: frameworkprofile.Profile{Version: frameworkprofile.Version},
				Smoke: apihostingreceipt.SmokeResult{Status: apihostingreceipt.SmokeVerified, Path: "/catalog", DeploymentID: candidate.ID,
					StatusCode: answer.StatusCode, Verification: apihostingreceipt.VerificationHTTPHealth, Authentication: apihostingreceipt.AuthenticationPlatformChallenge},
			})
			must(err)
			_, err = store.UpsertDeploymentHostingReceipt(ctx, candidate.ID, hostingReceipt)
			must(err)
			promotionReady, readyRelease := repairWatch("merged")
			if p := readyRelease.Repair.Production; p == nil || p.Status != "awaiting_promotion" || p.DeploymentID != candidate.ID ||
				p.MergeCommitSHA != merge || p.PredecessorID != baseline.ID || !previewrepro.StagedFixPassed(p.Staging, "/catalog") ||
				readyRelease.ReviewRepair == nil || readyRelease.ReviewRepair.Tool != "gregale_plan_promotion" ||
				readyRelease.ReviewRepair.Arguments["repair_promotion_attempt_id"] != attempt {
				t.Fatalf("wrong promotion handoff after private preview teardown: %s", promotionReady)
			}
			var readOnlyRepair rebuildPromotionView
			must(json.Unmarshal(call(view, "gregale_get_deployment_rebuild", receiptArgs, false), &readOnlyRepair))
			if readOnlyRepair.ReviewRepair != nil || readOnlyRepair.Repair == nil ||
				readOnlyRepair.Repair.Production == nil || !readOnlyRepair.Repair.Production.CanReview() {
				t.Fatalf("reader lost the handoff or gained a write action: %+v", readOnlyRepair)
			}
			newRepairReview := func(surface stagedCheckSurfaceFixture) ([]byte, map[string]string) {
				t.Helper()
				raw := call(surface, readyRelease.ReviewRepair.Tool, readyRelease.ReviewRepair.Arguments, false)
				var review struct {
					ID          string                                  `json:"plan_id"`
					Target      string                                  `json:"target_deployment_id"`
					Predecessor string                                  `json:"expected_current_deployment_id"`
					Repair      *api.ProductionRepairVerificationTarget `json:"repair_verification"`
					Path        string                                  `json:"repair_path"`
				}
				must(json.Unmarshal(raw, &review))
				if review.ID == "" || review.Target != candidate.ID || review.Predecessor != baseline.ID ||
					review.Repair == nil || review.Repair.FromPromotion != attempt || review.Repair.PreviewDeploymentID != fix.ID ||
					review.Repair.FixCommitSHA != draft.FixCommit || review.Path != "/catalog" {
					t.Fatalf("review lost the exact registered repair: %s", raw)
				}
				return raw, map[string]string{"plan_id": review.ID}
			}

			_, staleRepairPlan := newRepairReview(repairSurface)
			_, staleRepairApproval := requestApproval(repairSurface, "gregale_promote_deployment", staleRepairPlan)
			setFixtureServing(decoy.ID)
			must(store.DecideAgentApproval(ctx, staleRepairApproval, true, account.ID, "Reviewed the previous production baseline"))
			staleRepair := call(repairSurface, "gregale_promote_deployment", staleRepairPlan, true)
			var staleRepairError struct {
				Code     string               `json:"code"`
				Recovery rebuildToolReference `json:"recovery"`
			}
			must(json.Unmarshal(staleRepair, &staleRepairError))
			current, err = s.soleProductionDeployment(ctx, app.ID)
			must(err)
			staleRepairWatch, staleRepairView := repairWatch("merged")
			if current != decoy.ID || staleRepairView.ReviewRepair != nil || staleRepairError.Code != "plan_stale" ||
				staleRepairError.Recovery.Tool != "gregale_plan_promotion" ||
				staleRepairError.Recovery.Arguments["app"] != app.Slug ||
				staleRepairError.Recovery.Arguments["repair_promotion_attempt_id"] != attempt {
				t.Fatalf("stale repair approval did not leave the newer release serving: %s, %s", staleRepair, staleRepairWatch)
			}

			setFixtureServing(baseline.ID)
			// The approval gate can reuse an approval for the same key and reviewed
			// write when its original preconditions are restored. Use another key
			// to exercise a fresh approval before the response is interrupted.
			validWriter := newKey("fresh repair promotion writer", []string{api.ScopeAgent, api.ScopeAppsRead, api.ScopeDeployWrite})
			validSurface := newStagedCheckSurfaceFixture(t, s, handler, server.URL, cli, validWriter, account.ID, "core", "release")
			reviewSnapshot, validRepairPlan := newRepairReview(validSurface)
			repairApprovalSnapshot, repairApproval := requestApproval(validSurface, "gregale_promote_deployment", validRepairPlan)
			must(store.DecideAgentApproval(ctx, repairApproval, true, account.ID, "Promote the verified exact FastAPI repair"))
			interruptPromotion.Store(true)
			call(validSurface, "gregale_promote_deployment", validRepairPlan, true)
			if !promotionDisconnected.Swap(false) {
				t.Fatal("repair promotion response was not dropped after acceptance")
			}
			freshRepair := newStagedCheckSurfaceFixture(t, s, handler, server.URL, cli, writer, account.ID, "core", "release")
			freshSnapshot := func() ([]byte, rebuildPromotionView) {
				raw := call(freshRepair, "gregale_get_deployment_rebuild", receiptArgs, false)
				var got rebuildPromotionView
				must(json.Unmarshal(raw, &got))
				if got.Repair == nil || got.Repair.Production == nil || got.ReviewRepair != nil {
					t.Fatalf("fresh watch lost the accepted repair or offered another promotion: %s", raw)
				}
				return raw, got
			}
			repairPendingSnapshot, pendingRepair := freshSnapshot()
			repairAttempt := pendingRepair.Repair.Production.PromotionAttemptID
			if p := pendingRepair.Repair.Production; p.Status != "verification_pending" || p.Verification != nil ||
				p.DeploymentID != candidate.ID || !api.ValidDeploymentAttemptID(repairAttempt) || repairAttempt == attempt {
				t.Fatalf("fresh MCP watch did not recover the same queued promotion: %s", repairPendingSnapshot)
			}
			var cliPending previewrepro.ProductionFixRelease
			verifyArgs := []string{"release", "verify-fix", "--app", app.Slug, "--from-promotion", attempt}
			must(json.Unmarshal(repairCLI(verifyArgs...), &cliPending))
			if cliPending.PromotionAttemptID != repairAttempt || cliPending.Status != "verification_pending" {
				t.Fatalf("fresh CLI could not recover the queued validation without a tracking URL: %+v", cliPending)
			}
			beforeProductionRequest := catalogCount()
			verifier := newServerWithDeps(store, log, "gregale.dev", noopNotifier{}, "", noopMailer{}, github, sessions, nil, time.Minute, "")
			verifier.servingPromotionProbe = s.servingPromotionProbe
			verifier.runPromotionCheckPass(ctx, store)
			verifiedRepairSnapshot, verifiedRepair := freshSnapshot()
			var cliRepair rebuildPromotionView
			must(json.Unmarshal(repairCLI(watchArgs...), &cliRepair))
			var cliVerify previewrepro.ProductionFixRelease
			must(json.Unmarshal(repairCLI(verifyArgs...), &cliVerify))
			current, err = s.soleProductionDeployment(ctx, app.ID)
			must(err)
			if cliRepair.Repair == nil || cliRepair.Repair.Production == nil {
				t.Fatalf("fresh CLI rebuild watch lost the accepted repair: %+v", cliRepair)
			}
			p := verifiedRepair.Repair.Production
			proof := p.Verification
			var receipts int
			must(pool.QueryRow(ctx, `SELECT count(*) FROM deployment_promotion_receipts WHERE app_id=$1 AND deployment_id=$2`,
				app.ID, candidate.ID).Scan(&receipts))
			if p.Status != "verified" || p.PromotionAttemptID != repairAttempt || cliRepair.Repair.Production.PromotionAttemptID != repairAttempt ||
				cliVerify.PromotionAttemptID != repairAttempt || proof == nil || !proof.VerifiesExpectedDeployment() ||
				proof.ObservedDeploymentID != candidate.ID || proof.ProductionVerificationPath() != "/catalog" || proof.HTTPStatus != http.StatusOK ||
				!reflect.DeepEqual(cliRepair.Repair.Production.Verification, proof) || !reflect.DeepEqual(cliVerify.Verification, proof) ||
				current != candidate.ID || receipts != 1 || catalogCount()-beforeProductionRequest != 1 || countBuilds() != beforePromotionBuilds {
				t.Fatalf("recovered repair did not prove the same exact release once: %s; CLI %+v; receipts %d", verifiedRepairSnapshot, cliVerify, receipts)
			}
			openCLI := func(exit int, link string, flags ...string) []byte {
				t.Helper()
				args := append([]string{"--non-interactive", "--json", "release", "open", link}, flags...)
				process := exec.CommandContext(ctx, cli, args...)
				process.Dir = t.TempDir()
				process.Env = append(os.Environ(), "GREGALE_API_URL="+server.URL, "GREGALE_TOKEN="+readKey, "XDG_STATE_HOME="+t.TempDir())
				var stderr bytes.Buffer
				process.Stderr = &stderr
				raw, err := process.Output()
				var status *exec.ExitError
				if err == nil && exit == 0 || errors.As(err, &status) && status.ExitCode() == exit {
					return raw
				}
				t.Fatalf("release open expected exit %d: %v (%s; %s)", exit, err, raw, stderr.String())
				return nil
			}
			checkOpen := func(raw []byte) {
				t.Helper()
				var opened rebuildPromotionView
				must(json.Unmarshal(raw, &opened))
				if opened.ID != plan.ID || opened.OriginalDeploymentID != original.ID || opened.BuildID != second.BuildID ||
					opened.Repair == nil || opened.Repair.Production == nil ||
					opened.Repair.Production.PromotionAttemptID != repairAttempt ||
					!reflect.DeepEqual(opened.Repair.Production.Verification, proof) {
					t.Fatalf("link opened a different rebuild or lost its exact repair proof: %s", raw)
				}
			}
			lookupSurface := newStagedCheckSurfaceFixture(t, s, handler, server.URL, cli, readKey, account.ID)
			repairURL := "https://github.com/" + repo + "/pull/43"
			beforeLookup, buildsBeforeLookup := catalogCount(), countBuilds()
			findReleaseTool := func(connection *mcp.ClientSession) string {
				t.Helper()
				catalog, err := connection.ListTools(ctx, nil)
				must(err)
				at := slices.IndexFunc(catalog.Tools, func(tool *mcp.Tool) bool { return tool.Title == "Open release" })
				if at < 0 {
					t.Fatal("fresh connection has no release URL entry point")
				}
				return catalog.Tools[at].Name
			}
			releaseTool := findReleaseTool(lookupSurface.connection)
			linkArgs := map[string]string{"url": repairURL}
			linkSnapshot := call(lookupSurface, releaseTool, linkArgs, false)
			checkOpen(linkSnapshot)
			localProcess := exec.CommandContext(ctx, cli, "--non-interactive", "mcp", "serve")
			localProcess.Dir = t.TempDir()
			localProcess.Env = append(os.Environ(), "GREGALE_API_URL="+server.URL, "GREGALE_TOKEN="+readKey, "XDG_STATE_HOME="+t.TempDir())
			local, err := mcp.NewClient(&mcp.Implementation{Name: "local-repair-fixture", Version: "1"}, nil).Connect(ctx,
				&mcp.CommandTransport{Command: localProcess}, nil)
			must(err)
			t.Cleanup(func() { _ = local.Close() })
			checkOpen(call(stagedCheckSurfaceFixture{connection: local}, findReleaseTool(local), linkArgs, false))
			checkOpen(openCLI(0, repairURL))
			for _, deploymentID := range []string{original.ID, second.DeploymentID, candidate.ID} {
				link := "https://gregale.dev/dashboard/releases/" + deploymentID
				checkOpen(call(lookupSurface, releaseTool, map[string]string{"url": link}, false))
				checkOpen(openCLI(0, link))
			}

			// Accept a second rebuild of the same original commit. Its own build
			// is queued and its existence must never change the selected proof.
			otherPlan, err := admin.PlanDeploymentRebuild(ctx, original.ID, api.DeploymentRebuildCacheReuse)
			must(err)
			resetSource()
			otherRebuild, err := admin.ApplyDeploymentRebuild(ctx, original.ID, otherPlan.ID)
			must(err)
			if otherRebuild.Status != "accepted" || otherRebuild.ID == plan.ID || otherRebuild.BuildID == second.BuildID ||
				otherRebuild.CommitSHA != second.CommitSHA {
				t.Fatalf("the second rebuild must be a separate build of the same commit: %+v", otherRebuild)
			}
			newLookup := newStagedCheckSurfaceFixture(t, s, handler, server.URL, cli, readKey, account.ID)
			ambiguous := call(newLookup, "gregale_open_release", map[string]string{"url": repairURL + "/files?view=split#diff"}, false)
			var chooser, cliChooser deploymentrebuild.OpenResult
			must(json.Unmarshal(ambiguous, &chooser))
			must(json.Unmarshal(openCLI(1, repairURL), &cliChooser))
			if chooser.Status != "choose_rebuild" || chooser.SourceURL != repairURL || len(chooser.Choices) != 2 ||
				!reflect.DeepEqual(chooser, cliChooser) {
				t.Fatalf("CLI and hosted MCP did not ask for the same exact rebuild choice: %s; CLI %+v", ambiguous, cliChooser)
			}
			choices := make(map[string]api.ReleaseRebuildChoice)
			for _, choice := range chooser.Choices {
				choices[choice.RebuildID] = choice
			}
			if first, other := choices[plan.ID], choices[otherRebuild.ID]; first.BuildID != second.BuildID ||
				other.BuildID != otherRebuild.BuildID || first.CommitSHA != other.CommitSHA ||
				first.OriginalDeploymentID != original.ID || other.OriginalDeploymentID != original.ID {
				t.Fatalf("the chooser lost the distinct builds: %s", ambiguous)
			}
			chosen := call(newLookup, "gregale_open_release", map[string]string{"url": repairURL, "rebuild_id": plan.ID}, false)
			checkOpen(chosen)
			checkOpen(openCLI(0, repairURL, "--rebuild", plan.ID))
			checkOpen(openCLI(0, "https://gregale.dev/dashboard/apps/"+app.Slug+"/deployments/"+original.ID+"?rebuild="+plan.ID))
			exactLink := "https://gregale.dev/dashboard/releases/" + second.DeploymentID
			checkOpen(openCLI(0, exactLink))
			must(json.Unmarshal(openCLI(1, exactLink, "--rebuild", otherRebuild.ID), &cliChooser))
			if cliChooser.Status != "not_found" || len(cliChooser.Choices) != 0 {
				t.Fatal("an exact rebuilt release accepted another receipt")
			}
			must(json.Unmarshal(call(newLookup, "gregale_open_release", map[string]string{"url": "https://github.com/another/unrelated/pull/43"}, false), &chooser))
			if chooser.Status != "not_found" || len(chooser.Choices) != 0 || catalogCount() != beforeLookup || countBuilds() != buildsBeforeLookup+1 {
				t.Fatalf("discovery broadened the PR match, invoked the app, or started another build: %+v", chooser)
			}
			team, err := store.CreateOrg(ctx, state.Org{Slug: "fastapi-release-team", Name: "FastAPI release team", Plan: api.PlanPro})
			must(err)
			must(store.AddOrgMember(ctx, team.ID, account.ID, state.OrgRoleOwner, nil))
			reader, err := store.CreateAccount(ctx, "fastapi-release-reader@example.test", api.PlanPro)
			must(err)
			must(store.MarkAccountEmailVerified(ctx, reader.ID))
			must(store.AddOrgMember(ctx, team.ID, reader.ID, state.OrgRoleViewer, nil))
			teamApp, err := store.CreateApp(ctx, state.App{AccountID: account.ID, OrgID: team.ID, Slug: "team-fastapi-release",
				Type: state.AppTypeApp, Status: state.AppActive, Visibility: api.AppVisibilityPublic, RAMMB: 128})
			must(err)
			teamRelease, err := store.CreateDeployment(ctx, state.Deployment{AppID: teamApp.ID, Kind: state.DeploymentKindGitHub,
				SourceURL: "github://" + repo + "@" + commit, CommitSHA: commit, TrafficPercentExplicit: true})
			must(err)
			teamPlan, err := store.SaveDeploymentRebuild(ctx, state.DeploymentRebuildPlan{Source: api.SourceReviewResponse{AppID: teamApp.ID},
				DeploymentRebuild: api.DeploymentRebuild{App: teamApp.Slug, Repository: repo, CommitSHA: commit, Status: "planned",
					DeploymentRebuildSource: api.DeploymentRebuildSource{OriginalDeploymentID: teamRelease.ID, CacheMode: api.DeploymentRebuildCacheReuse}}})
			must(err)
			teamLink := "https://gregale.dev/dashboard/apps/" + teamApp.Slug + "/deployments/" + teamRelease.ID + "?rebuild=" + teamPlan.ID
			teamKey, keyHash, err := api.GenerateAPIKey()
			must(err)
			_, err = store.CreateOrgAPIKey(ctx, team.ID, reader.ID, keyHash, "release reader", []string{api.ScopeAgent, api.ScopeAppsRead}, nil)
			must(err)
			teamSurface := newStagedCheckSurfaceFixture(t, s, handler, server.URL, cli, teamKey, reader.ID)
			var teamWatch rebuildPromotionView
			must(json.Unmarshal(call(teamSurface, "gregale_open_release", map[string]string{"url": teamLink}, false), &teamWatch))
			if teamWatch.ID != teamPlan.ID || teamWatch.App != teamApp.Slug || teamWatch.Status != "planned" {
				t.Fatalf("organization-scoped teammate could not open the existing watch: %+v", teamWatch)
			}
			personalKey, personalHash, err := api.GenerateAPIKey()
			must(err)
			_, err = store.CreateAPIKey(ctx, reader.ID, personalHash, "personal reader", []string{api.ScopeAgent, api.ScopeAppsRead})
			must(err)
			personalLookup, err := api.NewClient(server.URL, personalKey).ResolveReleaseRebuild(ctx, teamLink, "", nil)
			must(err)
			if len(personalLookup.Choices) != 0 {
				t.Fatalf("personal key inherited company deployment access: %+v", personalLookup)
			}
			t.Logf("Release open exact snapshot: %s", linkSnapshot)
			t.Logf("Release open chooser snapshot: %s", ambiguous)
			t.Logf("Release open selected snapshot: %s", chosen)
			t.Logf("Fresh CLI and hosted MCP opened repair PR #43 to rebuild %s and promotion %s, and offered two exact builds when the same commit was rebuilt again.", plan.ID, repairAttempt)
			t.Logf("Repair merge snapshot: %s", mergedWithoutRelease)
			t.Logf("Repair promotion ready snapshot: %s", promotionReady)
			t.Logf("Repair promotion review snapshot: %s", reviewSnapshot)
			t.Logf("Repair promotion approval snapshot: %s", repairApprovalSnapshot)
			t.Logf("Stale repair promotion rejection: %s", staleRepair)
			t.Logf("Stale repair production snapshot: %s", staleRepairWatch)
			t.Logf("Repair production pending snapshot: %s", repairPendingSnapshot)
			t.Logf("Repair production verified snapshot: %s", verifiedRepairSnapshot)
			t.Logf("Recovered repair promotion %s from fresh CLI and MCP sessions. Production GET /catalog returned HTTP 200 from exact merged deployment %s.", repairAttempt, candidate.ID)
			t.Logf("Repair draft pending snapshot: %s", pendingDraft)
			t.Logf("Repair draft ready snapshot: %s", readyDraft)
			t.Logf("Repair preview result snapshot: %s", previewResult)
			t.Logf("Repair draft verified snapshot: %s", verifiedDraft)
			t.Logf("Repair draft changed snapshot: %s", staleDraft)
			t.Logf("Recovered draft #43 after lost registration, verified exact fix deployment %s and rejected stale GitHub head %s with production at %s.", fix.ID, changedHead.HeadSHA, current)
			t.Logf("Investigation watch snapshot: %s", diagnosticWatch)
			t.Logf("Incident bundle snapshot: %s", diagnosisMCP)
			t.Logf("Expired evidence snapshot: %s", expired)
			t.Logf("Recovered the original HTTP 503 request and its log from CLI and hosted MCP after rollback. New FastAPI requests: %d.", diagnosisRequests)
			t.Logf("Failed production snapshot: %s", finalPromotion)
			t.Logf("Rollback review snapshot: %s", review)
			t.Logf("Rollback approval snapshot: %s", approvalSnapshot)
			t.Logf("Stale rollback rejection: %s", stale)
			t.Logf("Rollback operation snapshot: %s", operationSnapshot)
			t.Logf("Rollback routing snapshot: %s", cutover)
			t.Logf("Restored production snapshot: %s", proofSnapshot)
		}
		after := readLogs(original.ID, original.BuildID, false)
		other := readLogs(second.DeploymentID, second.BuildID, false)
		if !bytes.Equal(before, after) || !bytes.Contains(after, []byte("gregale-original-fixture")) ||
			bytes.Contains(after, []byte("gregale-rebuild-fixture")) || bytes.Contains(after, []byte("UNRELATED_DEPLOY_STAGE_FIXTURE")) ||
			!bytes.Contains(other, []byte("gregale-rebuild-fixture")) {
			t.Fatalf("build log snapshots mixed: original %s; rebuild %s", after, other)
		}
		readLogs(original.ID, second.BuildID, true)
		failedCard, err := json.Marshal(card)
		must(err)
		readonlyCard, err := json.Marshal(readOnly)
		must(err)
		planned, err := json.Marshal(plan)
		must(err)
		t.Logf("Failed build card snapshot: %s", failedCard)
		t.Logf("Read-only failed build card snapshot: %s", readonlyCard)
		t.Logf("Original build log snapshot: %s", after)
		t.Logf("Rebuild log snapshot: %s", other)
		t.Logf("Rebuild review snapshot: %s", planned)
		t.Logf("Rebuild apply snapshot: %s", submitted)
		t.Logf("Rebuild pending snapshot: %s", queued)
		t.Logf("Rebuild verified snapshot: %s", verified)
		// Legacy deployment-keyed rows cannot be separated if a deployment
		// has multiple build records. Decline attribution at the native API.
		originalBuild, err := store.BuildByID(ctx, original.BuildID)
		must(err)
		_, err = store.CreateBuild(ctx, original.ID, originalBuild.Kind, originalBuild.SourceBytes, "")
		must(err)
		readLogs(original.ID, original.BuildID, true)
	}
}

type rebuiltRollbackArtifact struct{}

func (rebuiltRollbackArtifact) CheckPresent(context.Context, string, string) error { return nil }

type rebuildToolReference struct {
	Tool      string         `json:"tool"`
	Arguments map[string]any `json:"arguments"`
}

func fastAPICatalogRequestCount(t *testing.T, ctx context.Context, fastAPI string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fastAPI+"/fixture/catalog-requests", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var counts struct {
		Count int `json:"count"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&counts); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("could not read fixture request count: status %d, %v", resp.StatusCode, err)
	}
	return counts.Count
}

type failedReleaseBuildLogVM struct {
	rebuildFixtureVM
	output string
}

func (v *failedReleaseBuildLogVM) WaitForCompletion(ctx context.Context, handle builderd.BuildHandle) (builderd.BuildOutcome, error) {
	if v.artifact == "" {
		return builderd.BuildOutcome{ExitCode: 1, LogTail: v.output}, nil
	}
	out, err := v.rebuildFixtureVM.WaitForCompletion(ctx, handle)
	out.LogTail = v.output
	return out, err
}

type actionsPushGithubFixture struct {
	sourceRefFake
	runs        map[int64]githubdgrpc.PushWorkflowRun
	deploys     map[int64]githubdgrpc.PushWorkflowRun
	workflow    string
	ambiguous   bool
	repairDraft atomic.Pointer[githubdgrpc.CIPullRequest]
}

func (g *actionsPushGithubFixture) GetCIPullRequest(_ context.Context, _ string, installation int64, repo string, number int64) (githubdgrpc.CIPullRequest, error) {
	draft := g.repairDraft.Load()
	if draft == nil || installation != 7 || draft.BaseRepository != repo || draft.Number != number {
		return githubdgrpc.CIPullRequest{}, errors.New("unexpected repair draft lookup")
	}
	return *draft, nil
}
func (g *actionsPushGithubFixture) GetPushWorkflowRun(_ context.Context, target githubdgrpc.PushWorkflowTarget) (githubdgrpc.PushWorkflowRun, error) {
	if target.RepositoryID != 8 || target.InstallationID != 7 || target.CommitSHA != g.streamSHA || target.Branch != "main" {
		return githubdgrpc.PushWorkflowRun{}, fmt.Errorf("unexpected Actions lookup: %+v", target)
	}
	if target.CITriggerTitle != "" {
		if target.Workflow != api.DefaultPreviewBrowserWorkflow || target.CITriggerTitle != api.GitHubCIDeployRunNamePrefix+"actions-fastapi/42/2/"+g.streamSHA {
			return githubdgrpc.PushWorkflowRun{}, fmt.Errorf("unexpected downstream lookup: %+v", target)
		}
		attempt := target.Attempt
		if target.RunID == 0 {
			attempt = int64(len(g.deploys))
		}
		run := g.deploys[attempt]
		run.Workflow, run.CITriggerTitle = target.Workflow, target.CITriggerTitle
		return run, nil
	}
	if target.Workflow != g.workflow {
		return githubdgrpc.PushWorkflowRun{}, fmt.Errorf("unexpected upstream workflow: %+v", target)
	}
	if g.ambiguous && target.RunID == 0 {
		return githubdgrpc.PushWorkflowRun{Workflow: target.Workflow, Ambiguous: true}, nil
	}
	attempt := target.Attempt
	if target.RunID == 0 {
		attempt = int64(len(g.runs))
	}
	run := g.runs[attempt]
	if !target.IncludeFailedJobs {
		run.Failure = nil
	}
	run.Workflow = target.Workflow
	return run, nil
}

type githubPushTestClaims struct {
	Ref         string `json:"ref"`
	Event       string `json:"event_name"`
	SHA         string `json:"sha"`
	Repo        string `json:"repository"`
	RepoID      string `json:"repository_id"`
	RunID       string `json:"run_id"`
	RunAttempt  string `json:"run_attempt"`
	WorkflowRef string `json:"workflow_ref"`
}

// This fixture verifies an RSA signature without reaching GitHub's JWKS.
// The production exchange handler still resolves the binding and mints the bearer.
type githubPushSignatureVerifier struct{ public *rsa.PublicKey }

func (v githubPushSignatureVerifier) Verify(_ context.Context, raw string, policy *oidc.OIDCTrustPolicy) (*oidc.Claims, error) {
	token, err := jwt.ParseSigned(raw, []jose.SignatureAlgorithm{jose.RS256})
	if err != nil {
		return nil, err
	}
	var standard jwt.Claims
	var run githubPushTestClaims
	if err := token.Claims(v.public, &standard, &run); err != nil {
		return nil, err
	}
	if err := standard.Validate(jwt.Expected{Issuer: policy.IssuerURL, AnyAudience: policy.Audience, Time: time.Now()}); err != nil {
		return nil, err
	}
	return &oidc.Claims{Subject: standard.Subject, Issuer: standard.Issuer, Aud: standard.Audience,
		Exp: standard.Expiry.Time(), Ref: run.Ref, EventName: run.Event, SHA: run.SHA, Repository: run.Repo,
		RepositoryID: run.RepoID, RunID: run.RunID, RunAttempt: run.RunAttempt, WorkflowRef: run.WorkflowRef}, nil
}

type hostedRepairFixtureTransport func(*http.Request) (*http.Response, error)

func (f hostedRepairFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}
