//go:build !no_pg

package apidserver

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidsource"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/builderd"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/session"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestGitHubPushReleaseFastAPI(t *testing.T) {
	fastAPI, cli := os.Getenv("GREGALE_TEST_PREVIEW_PRODUCTION_FASTAPI"), os.Getenv("GREGALE_TEST_PREVIEW_PRODUCTION_CLI")
	if fastAPI == "" || cli == "" {
		t.Skip("set the private FastAPI fixture URL and built CLI path")
	}
	t.Setenv("FAAS_SPOOL_ROOT", t.TempDir())
	t.Setenv("FAAS_SCAN_SPOOL_ROOT", t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	pool := pgtest.OpenMigrated(t)
	store := state.NewPgStore(pool)
	account, err := store.CreateAccount(ctx, "push-release@example.test", api.PlanPro)
	must(err)
	must(store.MarkAccountEmailVerified(ctx, account.ID))
	adminKey, hash, err := api.GenerateAPIKey()
	must(err)
	_, err = store.CreateAPIKey(ctx, account.ID, hash, "push-release-admin", api.ScopesAdminOnly)
	must(err)
	readKey, hash, err := api.GenerateAPIKey()
	must(err)
	_, err = store.CreateAPIKey(ctx, account.ID, hash, "push-release-agent", []string{api.ScopeAgent, api.ScopeAppsRead})
	must(err)

	const repo = "octo/private-fastapi"
	const deliveryID = "fixture-github-push"
	commit := strings.Repeat("c", 40)
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "fastapi-push-release", Type: state.AppTypeApp,
		Status: state.AppActive, Visibility: api.AppVisibilityPublic, RequireAuthn: true, RAMMB: 128})
	must(err)
	must(store.UpsertGitHubInstall(ctx, state.GitHubInstall{AccountID: account.ID, InstallationID: 7, DefaultBranch: "main",
		SealedToken: []byte("fixture-sealed"), TokenExpiresAt: time.Now().Add(time.Hour), AuditGithubLogin: "push-release-fixture"}))
	must(store.UpsertGithubInstallBinding(ctx, state.GitHubBinding{AppID: app.ID, AccountID: account.ID, BindingID: "push-release-fixture",
		InstallID: 7, RepoID: 8, OwnerID: 6, RepoFullName: repo, ProductionBranch: "main"}))
	baseline, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindGitHub,
		SourceURL: "github://" + repo + "@" + commit, CommitSHA: commit, RootfsKey: "fixture/rootfs.ext4", TrafficPercent: 100, TrafficPercentExplicit: true})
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
	firstRead, pinnedRead, allowRead := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var first, pinned, unblock sync.Once
	customer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/github/pushes/"+commit) {
			if r.URL.Query().Get("deployment_id") != "" {
				pinned.Do(func() { close(pinnedRead) })
				select {
				case <-allowRead:
				case <-r.Context().Done():
					return
				}
			} else {
				defer first.Do(func() { close(firstRead) })
			}
		}
		handler.ServeHTTP(w, r)
	}))
	defer customer.Close()
	defer unblock.Do(func() { close(allowRead) })
	admin := api.NewClient(customer.URL, adminKey)
	view := newStagedCheckSurfaceFixture(t, s, handler, customer.URL, cli, readKey, account.ID)

	dir := t.TempDir()
	if output, err := exec.CommandContext(ctx, "git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("create linked checkout: %v (%s)", err, output)
	}
	must(os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte(commit+"\n"), 0600))
	must(os.Mkdir(filepath.Join(dir, ".gregale"), 0700))
	must(os.WriteFile(filepath.Join(dir, ".gregale", "project.json"), []byte(fmt.Sprintf(`{"version":2,"app":%q}`, app.Slug)), 0600))
	cmd := exec.CommandContext(ctx, cli, "--non-interactive", "--json", "release", "follow", "--timeout", "40s")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GREGALE_API_URL="+customer.URL, "GREGALE_TOKEN="+readKey, "XDG_STATE_HOME="+view.stateHome)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	must(cmd.Start())
	wait := make(chan error, 1)
	go func() { wait <- cmd.Wait() }()
	waitRead := func(signal <-chan struct{}) {
		t.Helper()
		select {
		case <-signal:
		case err := <-wait:
			t.Fatalf("CLI exited before reading the receipt: %v\n%s\n%s", err, stdout.String(), stderr.String())
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}

	readMCP := func(sha, branch, deployment string) api.GitHubPushRelease {
		t.Helper()
		args := map[string]any{"app": app.Slug, "commit_sha": sha}
		if branch != "" {
			args["branch"] = branch
		}
		if deployment != "" {
			args["deployment_id"] = deployment
		}
		call, err := view.connection.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_get_github_push_release", Arguments: args})
		must(err)
		raw, err := json.Marshal(call.StructuredContent)
		must(err)
		if call.IsError {
			t.Fatalf("MCP GitHub push read: %s", raw)
		}
		var out api.GitHubPushRelease
		must(json.Unmarshal(raw, &out))
		return out
	}
	waitRead(firstRead)
	if pending := readMCP(commit, "", ""); pending.Status != "waiting_for_delivery" || pending.Terminal || pending.DeploymentID != "" {
		t.Fatalf("MCP before webhook: %+v", pending)
	}

	inbox := githubd.NewPGWebhookDeliveryStore(pool)
	secret := []byte("fixture-webhook-secret")
	webhook := (&githubd.Server{Log: log, WebhookSecret: secret, Deliveries: inbox}).WebhookLoopbackHandler()
	deliver := func(id, sha, ref, status string) {
		t.Helper()
		body := fmt.Sprintf(`{"ref":%q,"after":%q,"repository":{"full_name":%q},"installation":{"id":7}}`, ref, sha, repo)
		mac := hmac.New(sha256.New, secret)
		_, _ = io.WriteString(mac, body)
		req := httptest.NewRequest(http.MethodPost, "/webhooks/github", strings.NewReader(body))
		req.Header.Set("X-GitHub-Delivery", id)
		req.Header.Set("X-GitHub-Event", "push")
		req.Header.Set("X-Hub-Signature-256", fmt.Sprintf("sha256=%x", mac.Sum(nil)))
		res := httptest.NewRecorder()
		webhook.ServeHTTP(res, req)
		if res.Code != http.StatusAccepted || res.Body.String() != fmt.Sprintf(`{"status":%q}`, status) {
			t.Fatalf("webhook %s: %d %s", id, res.Code, res.Body)
		}
	}
	deliver(deliveryID, commit, "refs/heads/main", "accepted")
	deliver(deliveryID, commit, "refs/heads/main", "duplicate")
	if pending := readMCP(commit, "", ""); pending.Status != "processing_delivery" || pending.DeploymentID != "" || pending.Terminal {
		t.Fatalf("MCP after webhook: %+v", pending)
	}
	delivery, err := inbox.Claim(ctx)
	must(err)
	event, err := githubd.DecodePush(delivery.Payload)
	must(err)
	if delivery.DeliveryID != deliveryID || event.Ref != "refs/heads/main" {
		t.Fatalf("unexpected push in durable inbox: %s, %s", delivery.DeliveryID, event.Ref)
	}
	sourcePath := filepath.Join(t.TempDir(), "fastapi.tar.gz")
	stagedArchive := buildSourceRefTarGzWithEntries(t, map[string]string{
		"main.py": rebuildFastAPISource, "requirements.txt": "fastapi\nuvicorn\n",
	})
	must(os.WriteFile(sourcePath, stagedArchive, 0600))
	params := apidsource.EnqueueParams{AppID: app.ID, Kind: state.DeploymentKindGitHub, SourcePath: sourcePath,
		SourceBytes: int64(len(stagedArchive)), SourceURL: "https://codeload.github.com/" + repo + "/tar.gz/" + event.After, CommitSHA: event.After,
		DeliveryID: delivery.DeliveryID, GitHubSourceRef: strings.TrimPrefix(event.Ref, "refs/heads/"), GitHubInstallationID: event.Installation.ID,
		Scope: api.DefaultEnvScope, Source: "github", Log: log, LogSpool: t.TempDir(), TrafficPercentExplicit: true}
	push, err := apidsource.Enqueue(ctx, store, noopNotifier{}, params)
	must(err)
	replayed, err := apidsource.Enqueue(ctx, store, noopNotifier{}, params)
	must(err)
	if push.DeploymentID != replayed.DeploymentID || push.BuildID != replayed.BuildID {
		t.Fatal("native retry enqueued a different deployment or build")
	}
	must(inbox.RecordDeliveryTarget(ctx, deliveryID, account.ID, true, ""))
	must(inbox.Complete(ctx, deliveryID))
	if queued := readMCP(commit, "", ""); queued.Status != "queued" || queued.BuildID != push.BuildID || queued.DeploymentID != push.DeploymentID {
		t.Fatalf("MCP queued snapshot: %+v", queued)
	}
	waitRead(pinnedRead)

	artifact := filepath.Join(t.TempDir(), "fastapi.oci")
	must(os.WriteFile(artifact, []byte("fixture builder output"), 0600))
	worker := builderd.New(store, noopNotifier{}, &rebuildFixtureVM{artifact: artifact}, builderd.NewCache(t.TempDir()), builderd.NewDetector(), nil, builderd.Config{}, log)
	_, err = worker.ProcessOne(ctx, push.BuildID)
	must(err)
	smoke := verifyPrivatePushFastAPI(t, fastAPI, app.Slug, push.DeploymentID)
	receipt, err := apihostingreceipt.Encode(apihostingreceipt.Receipt{SchemaVersion: apihostingreceipt.SchemaVersion, AppID: app.ID,
		DeploymentID: push.DeploymentID, Profile: frameworkprofile.Profile{Version: frameworkprofile.Version}, Smoke: smoke})
	must(err)
	_, err = pool.Exec(ctx, "UPDATE deployments SET rootfs_key = $2 WHERE id = $1", push.DeploymentID, "fixture/rootfs.ext4")
	must(err)
	_, err = store.UpsertDeploymentHostingReceipt(ctx, push.DeploymentID, receipt)
	must(err)
	must(store.MarkDeploymentLive(ctx, push.DeploymentID))
	beginPushFixtureReadiness(t, ctx, store, push.DeploymentID)
	pending := readMCP(commit, "", "")
	if pending.Status != "checking" || pending.Terminal || pending.DeploymentID != push.DeploymentID ||
		pending.HTTPCheck == nil || pending.HTTPCheck.DeploymentID != push.DeploymentID {
		t.Fatalf("MCP should continue watching the exact deployment while readiness is open: %+v", pending)
	}
	_, err = store.CloseDeploymentStage(ctx, push.DeploymentID, state.StageReadiness, time.Now())
	must(err)

	review, err := admin.PlanDeploymentRebuild(ctx, baseline.ID, api.DeploymentRebuildCacheBypass)
	must(err)
	rebuild, err := admin.ApplyDeploymentRebuild(ctx, baseline.ID, review.ID)
	must(err)
	if rebuild.DeploymentID == "" || rebuild.DeploymentID == push.DeploymentID || rebuild.BuildID == push.BuildID || rebuild.BuildStatus != "queued" || rebuild.CommitSHA != commit {
		t.Fatalf("independent same-commit rebuild: %+v", rebuild)
	}
	unblock.Do(func() { close(allowRead) })
	if err := <-wait; err != nil {
		t.Fatalf("CLI follow: %v\n%s\n%s", err, stdout.String(), stderr.String())
	}
	var cliResult api.GitHubPushRelease
	must(json.Unmarshal(stdout.Bytes(), &cliResult))
	mcpResult := readMCP(commit, "main", push.DeploymentID)
	if unpinned := readMCP(commit, "main", ""); !reflect.DeepEqual(mcpResult, unpinned) {
		t.Fatalf("unpinned MCP picked a different release: %+v", unpinned)
	}
	if !reflect.DeepEqual(cliResult, mcpResult) || cliResult.Status != "verified" ||
		cliResult.DeploymentID != push.DeploymentID || cliResult.BuildID != push.BuildID ||
		cliResult.HTTPCheck == nil || cliResult.HTTPCheck.HTTPStatus != http.StatusOK || cliResult.HTTPCheck.DeploymentID != push.DeploymentID {
		t.Fatalf("readers disagree on the exact HTTP release: CLI %+v, MCP %+v", cliResult, mcpResult)
	}
	if _, err := admin.GetGitHubPushRelease(ctx, app.Slug, commit, "main", rebuild.DeploymentID); err == nil {
		t.Fatal("accepted the same-commit rebuild as a webhook deployment")
	}
	if branch := readMCP(commit, "other", ""); branch.Status != "waiting_for_delivery" || branch.DeploymentID != "" {
		t.Fatalf("cross-branch match: %+v", branch)
	}
	for _, example := range []struct{ reason, status, sha string }{
		{githubd.SkipReasonActionsTrigger, "awaiting_actions", strings.Repeat("d", 40)},
		{"skip_marker", "skipped", strings.Repeat("e", 40)},
	} {
		deliver(example.reason, example.sha, "refs/heads/main", "accepted")
		must(inbox.RecordDeliveryTarget(ctx, example.reason, account.ID, true, example.reason))
		must(inbox.Complete(ctx, example.reason))
		if result := readMCP(example.sha, "", ""); result.Status != example.status || result.SkipReason != example.reason ||
			result.DeploymentID != "" || !result.Terminal {
			t.Fatalf("wrong push outcome: %+v", result)
		}
	}
	t.Logf("CLI and hosted MCP agreed that signed push deployment %s / build %s returned FastAPI HTTP %d. The separate same-SHA rebuild %s remained queued.",
		push.DeploymentID, push.BuildID, cliResult.HTTPCheck.HTTPStatus, rebuild.DeploymentID)
}

func beginPushFixtureReadiness(t *testing.T, ctx context.Context, store *state.PgStore, deploymentID string) {
	t.Helper()
	deployment, err := store.DeploymentByID(ctx, deploymentID)
	if err != nil {
		t.Fatal(err)
	}
	var stage state.StageState
	if err := json.Unmarshal(deployment.StageState, &stage); err != nil {
		t.Fatal(err)
	}
	if stage.Current != state.StageReadiness {
		if _, err := store.AppendDeploymentStage(ctx, deploymentID, stage.Current, state.StageReadiness, time.Now(), ""); err != nil {
			t.Fatal(err)
		}
	}
}

func verifyPrivatePushFastAPI(t *testing.T, baseURL, slug, release string) apihostingreceipt.SmokeResult {
	t.Helper()
	upstream := baseURL + "/" + release + "/catalog"
	response, err := http.Get(upstream)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("private FastAPI route was accessible without authentication: %d", response.StatusCode)
	}
	challenge := make(chan string, 1)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/catalog" || r.Header.Get(apihostingreceipt.PlatformSmokeDeploymentHeader) != release {
			http.NotFound(w, r)
			return
		}
		token := r.Header.Get(apihostingreceipt.PlatformSmokeTokenHeader)
		select {
		case expected := <-challenge:
			if token == "" || token != expected {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		default:
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, upstream, nil)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		req.Header.Set("X-Fixture-Authorization", "private-preview")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer res.Body.Close()
		served := res.Header.Get(api.DeploymentIDHeader)
		w.Header().Set(apihostingreceipt.ServedDeploymentHeader, served)
		w.Header().Set(apihostingreceipt.ServedResponseHeader, apihostingreceipt.CandidateResponseProof(served, token))
		w.WriteHeader(res.StatusCode)
		_, _ = io.Copy(w, res.Body)
	}))
	defer gateway.Close()
	verifier := apihostingreceipt.Verifier{BaseURL: gateway.URL, Timeout: 2 * time.Second, Required: true,
		Authorize: func(_ context.Context, id, token string, _ time.Time) error {
			if id != release {
				return fmt.Errorf("unexpected platform smoke deployment %s", id)
			}
			challenge <- token
			return nil
		}}
	smoke, err := verifier.VerifyDeployment(t.Context(), slug, "/catalog", release)
	if err != nil || smoke.Status != apihostingreceipt.SmokeVerified || smoke.DeploymentID != release || smoke.StatusCode != http.StatusOK {
		t.Fatalf("exact private FastAPI probe: %+v (%v)", smoke, err)
	}
	return smoke
}
