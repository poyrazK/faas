package apidserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/reconcile"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

const firstPreviewTestRepo = "fixtures/private-fastapi"
const firstPreviewTestPR = "https://github.com/" + firstPreviewTestRepo + "/pull/42"
const firstPreviewFixtureBody = `{"release":"approved-fastapi"}`
const firstPreviewFixture = `from fastapi import FastAPI

app = FastAPI()

@app.get("/ready")
def ready():
    return {"release": "approved-fastapi"}
`

const firstPreviewTestKeyName = "PREVIEW_TEST_TOKEN"
const firstPreviewTestSecret = "test-value-entered-in-browser"
const firstProductionTestSecret = "production-fixture-value"

const firstPreviewConfiguredFixture = `import os
from fastapi import FastAPI, HTTPException
from fastapi.responses import JSONResponse

app = FastAPI()

@app.get("/ready")
def ready():
    value = os.environ.get("PREVIEW_TEST_TOKEN")
    if not value:
        raise HTTPException(status_code=503)
    if value == "production-fixture-value":
        return JSONResponse({"release": "staged-fastapi"}, status_code=201)
    return {"release": "approved-fastapi"}
`

type firstPreviewGitHubFixture struct {
	sourceRefFake
	head        atomic.Pointer[string]
	archive     []byte
	streams     atomic.Int32
	prLookups   atomic.Int32
	failArchive atomic.Bool
}

func (g *firstPreviewGitHubFixture) GetCIPullRequest(_ context.Context, _ string, installation int64, repo string, number int64) (githubdgrpc.CIPullRequest, error) {
	g.prLookups.Add(1)
	if installation != 77 || repo != firstPreviewTestRepo || number != 42 {
		return githubdgrpc.CIPullRequest{}, errors.New("unexpected pull request target")
	}
	return githubdgrpc.CIPullRequest{Number: number, State: "open", HeadSHA: *g.head.Load(), BaseBranch: "main",
		HeadRepository: repo, BaseRepository: repo, HeadRepositoryID: 91, BaseRepositoryID: 91}, nil
}

func (g *firstPreviewGitHubFixture) GetBranchHead(_ context.Context, _ string, installation int64, repo, branch string) (string, bool, error) {
	if installation != 77 || repo != firstPreviewTestRepo || branch != "main" {
		return "", false, errors.New("unexpected repository branch target")
	}
	return *g.head.Load(), true, nil
}

func (g *firstPreviewGitHubFixture) CurrentPullRequest(_ context.Context, installation int64, repo string, number int) (githubd.PullRequestSnapshot, error) {
	if installation != 77 || repo != firstPreviewTestRepo || number != 42 && number != 43 && number != 44 {
		return githubd.PullRequestSnapshot{}, errors.New("unexpected current pull request target")
	}
	return githubd.PullRequestSnapshot{State: "open", HeadSHA: *g.head.Load(), HeadRepoFullName: repo,
		HeadRepositoryID: 91, BaseRepositoryID: 91, BaseBranch: "main"}, nil
}

func (g *firstPreviewGitHubFixture) StreamSourceRef(_ context.Context, _ string, installation int64, repo, commit string, _ int64) (*StreamSourceRefResult, error) {
	if installation != 77 || repo != firstPreviewTestRepo || commit != *g.head.Load() {
		return nil, fmt.Errorf("unexpected source target %s@%s", repo, commit)
	}
	g.streams.Add(1)
	if g.failArchive.Load() {
		return nil, errors.New("fixture source archive unavailable")
	}
	return &StreamSourceRefResult{Body: io.NopCloser(bytes.NewReader(g.archive)),
		Stats: &StreamSourceRefStats{BytesStreamed: int64(len(g.archive)), ResolvedCommitSHA: commit}}, nil
}

func firstPreviewTestAPI(t *testing.T, g *firstPreviewGitHubFixture, plan api.Plan) (*server, *state.MemStore, state.Account, string) {
	t.Helper()
	t.Setenv("FAAS_SPOOL_ROOT", t.TempDir())
	t.Setenv("FAAS_SCAN_SPOOL_ROOT", t.TempDir())
	oldKey := hostHMACKey
	hostHMACKey = func() []byte { return []byte("first-git-preview-test-only-signing-key") }
	t.Cleanup(func() { hostHMACKey = oldKey })
	store := state.NewMemStore()
	created, err := store.CreateAccountWithPersonalOrg(t.Context(), state.CreateAccountWithPersonalOrgParams{Email: "private-preview@example.test", Plan: plan})
	if err != nil {
		t.Fatal(err)
	}
	acct := created.Account
	if err := store.UpsertGitHubInstall(t.Context(), state.GitHubInstall{AccountID: acct.ID, InstallationID: 77, AuditGithubLogin: "fixture"}); err != nil {
		t.Fatal(err)
	}
	token := firstPreviewTestKey(t, store, acct)
	g.reposByInstall = map[int64][]Repo{77: {{ID: 91, FullName: firstPreviewTestRepo, DefaultBranch: "main", Private: true}}}
	s := newServerWithDeps(store, slog.New(slog.DiscardHandler), "gregale.dev",
		noopNotifier{}, "", noopMailer{}, g, nil, nil, time.Minute, "")
	return s, store, acct, token
}

func firstPreviewTestKey(t *testing.T, store *state.MemStore, acct state.Account) string {
	t.Helper()
	token, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateAPIKey(t.Context(), acct.ID, hash, "preview fixture", []string{api.ScopeAgent, api.ScopeAppsRead, api.ScopeDeployWrite, api.ScopeSecretsRequest}); err != nil {
		t.Fatal(err)
	}
	return token
}

type firstPreviewBearer struct {
	base  http.RoundTripper
	token string
}

func (b firstPreviewBearer) RoundTrip(r *http.Request) (*http.Response, error) {
	req := r.Clone(r.Context())
	req.Header.Set("Authorization", "Bearer "+b.token)
	return b.base.RoundTrip(req)
}

func startFirstPreviewMCP(t *testing.T, backend, token string) (*mcp.ClientSession, *httptest.Server) {
	t.Helper()
	remote := httptest.NewUnstartedServer(nil)
	t.Cleanup(remote.Close)
	endpoint := "https://" + remote.Listener.Addr().String() + "/mcp"
	handler, err := mcpmanagement.NewHTTPHandler(mcpmanagement.HTTPOptions{
		APIBase: backend, ResourceURL: endpoint, Hosted: true, AgentKeys: true, AllowWrites: true,
		RedirectURIs: []string{"http://127.0.0.1/callback"}, Toolsets: []string{mcpmanagement.ToolsetCore, mcpmanagement.ToolsetRelease},
	})
	if err != nil {
		t.Fatal(err)
	}
	remote.Config.Handler = handler
	remote.StartTLS()
	client := *remote.Client()
	client.Transport = firstPreviewBearer{base: client.Transport, token: token}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "first-git-preview-test", Version: "1"}, nil).Connect(t.Context(),
		&mcp.StreamableClientTransport{Endpoint: endpoint, HTTPClient: &client, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session, remote
}

func callFirstPreviewTool(t *testing.T, session *mcp.ClientSession, name string, input map[string]any) api.FirstGitPreview {
	t.Helper()
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: input})
	if err != nil || result.IsError {
		t.Fatalf("%s failed: %v %+v", name, err, result)
	}
	raw, err := json.Marshal(result.StructuredContent)
	var out api.FirstGitPreview
	if err != nil || json.Unmarshal(raw, &out) != nil {
		t.Fatalf("%s returned invalid preview receipt: %s", name, raw)
	}
	return out
}

func discoverFirstPreviewTools(t *testing.T, session *mcp.ClientSession, source string) []api.FirstGitPreview {
	t.Helper()
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "gregale_list_first_git_previews", Arguments: map[string]any{"source": source}})
	if err != nil || result.IsError {
		t.Fatalf("discover after reconnect: %v", err)
	}
	raw, err := json.Marshal(result.StructuredContent)
	var found api.FirstGitPreviewList
	if err != nil || json.Unmarshal(raw, &found) != nil || found.Items == nil {
		t.Fatal("invalid preview list")
	}
	return found.Items
}

func TestFirstGitPreviewReconnectsToExactPrivateFastAPI(t *testing.T) {
	t.Run("configured", func(t *testing.T) { testFirstGitPreviewReconnect(t, false) })
	t.Run("missing_preview_secret", func(t *testing.T) { testFirstGitPreviewReconnect(t, true) })
	t.Run("expired_pull_request", testFirstGitPreviewAfterExpiry)
	t.Run("pull_request_closes_during_build_resume", testFirstGitPreviewClosesDuringBuildResume)
}

func testFirstGitPreviewAfterExpiry(t *testing.T) {
	ctx := t.Context()
	head, archive, _ := firstPreviewFixtureArchive(t, false)
	g := &firstPreviewGitHubFixture{archive: archive}
	g.head.Store(&head)
	s, store, acct, token := firstPreviewTestAPI(t, g, api.PlanPro)
	var target atomic.Pointer[firstPreviewGatewayTarget]
	var probes atomic.Int32
	var wrong atomic.Bool
	s.WithGatewaydControlURL(firstPreviewTestGateway(t, &target, &probes, &wrong).URL)
	backend := httptest.NewServer(s.handler())
	t.Cleanup(backend.Close)
	client := api.NewClient(backend.URL, token)
	review := func() api.FirstGitPreview {
		t.Helper()
		plan, err := client.PlanFirstGitPreview(ctx, api.FirstGitPreviewPlanRequest{PullRequest: firstPreviewTestPR, SourceRoot: "api", CheckPath: "/ready"})
		if err != nil || plan.Status != "review_required" {
			t.Fatalf("review preview: %s, %v", plan.Status, err)
		}
		return plan
	}
	apply := func(plan api.FirstGitPreview) state.Deployment {
		t.Helper()
		out, err := client.ApplyFirstGitPreview(ctx, plan.OperationID)
		if err != nil {
			t.Fatal(err)
		}
		dep, err := store.DeploymentByID(ctx, out.DeploymentID)
		if err != nil || dep.AppID == "" || dep.CommitSHA != head {
			t.Fatalf("queued the wrong preview deployment: %s, %v", out.DeploymentID, err)
		}
		return dep
	}
	assertStale := func(plan api.FirstGitPreview) {
		t.Helper()
		_, err := client.ApplyFirstGitPreview(ctx, plan.OperationID)
		var response *api.APIError
		if !errors.As(err, &response) || response.Problem.Code != api.CodeSourceRefStale {
			t.Fatalf("old review applied after its preview expired or was replaced: %v", err)
		}
	}

	original := review()
	first := apply(original)
	if _, err := store.RefreshPRPreview(ctx, first.AppID, time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	assertStale(original)
	renewal := review()
	expired, err := store.AppByID(ctx, first.AppID)
	if err != nil || firstGitPreviewOpen(expired, time.Now()) {
		t.Fatalf("review renewed the expired lease before approval: %v", err)
	}
	g.failArchive.Store(true)
	_, err = client.ApplyFirstGitPreview(ctx, renewal.OperationID)
	g.failArchive.Store(false)
	var failure *api.APIError
	if !errors.As(err, &failure) || failure.Problem.Code != api.CodeSourceRefUnavailable {
		t.Fatalf("apply with an unavailable archive: %v", err)
	}
	afterFailure, err := store.AppByID(ctx, first.AppID)
	if err != nil || afterFailure.PreviewExpiresAt == nil || !afterFailure.PreviewExpiresAt.Equal(*expired.PreviewExpiresAt) {
		t.Fatalf("failed apply changed the expired lease: %v, %v", afterFailure.PreviewExpiresAt, err)
	}
	assertStale(original)
	renewed := apply(renewal)
	if renewed.AppID != first.AppID || renewed.ID == first.ID {
		t.Fatal("approval did not renew the existing app with a new deployment")
	}
	afterAccept, err := store.AppByID(ctx, first.AppID)
	if err != nil || !firstGitPreviewOpen(afterAccept, time.Now()) {
		t.Fatalf("accepting the reviewed deployment did not renew the lease: %v", err)
	}
	if err := store.DeleteApp(ctx, renewed.AppID); err != nil {
		t.Fatal(err)
	}
	assertStale(renewal)
	replacementReview := review()
	decoded, problem := decodeFirstGitPreview(replacementReview.OperationID, hostHMACKeyBytes(), acct)
	if problem != nil {
		t.Fatal(problem)
	}
	replacement := apply(replacementReview)
	if replacement.AppID == first.AppID || replacement.AppID != decoded.previewID().String() ||
		replacementReview.PreviewApp != original.PreviewApp {
		t.Fatal("approval did not replace the deleted app at the reviewed hostname")
	}
	if retry := apply(replacementReview); retry.ID != replacement.ID {
		t.Fatal("replacement apply did not recover the exact accepted deployment")
	}
	assertStale(renewal)
}

func testFirstGitPreviewReconnect(t *testing.T, needsSecret bool) {
	head, archive, fixtureDir := firstPreviewFixtureArchive(t, needsSecret)
	g := &firstPreviewGitHubFixture{archive: archive}
	g.head.Store(&head)
	tier := api.PlanFree
	if needsSecret {
		tier = api.PlanHobby // exercise two simultaneous previews under the ordinary quota
	}
	s, store, acct, token := firstPreviewTestAPI(t, g, tier)
	if needsSecret {
		t.Cleanup(withTestRecipient(t))
	}
	var target atomic.Pointer[firstPreviewGatewayTarget]
	var probes atomic.Int32
	var wrongIdentity atomic.Bool
	gateway := firstPreviewTestGateway(t, &target, &probes, &wrongIdentity)
	s.WithGatewaydControlURL(gateway.URL)
	handler := s.handler()
	backend := httptest.NewServer(handler)
	t.Cleanup(backend.Close)

	client := api.NewClient(backend.URL, token)
	session, remote := startFirstPreviewMCP(t, backend.URL, token)
	plan := callFirstPreviewTool(t, session, "gregale_plan_first_git_preview",
		map[string]any{"pull_request": firstPreviewTestPR, "source_root": "api", "check_path": "/ready"})
	apps, _ := store.ListApps(t.Context(), acct.ID)
	wantStatus := "review_required"
	if needsSecret {
		wantStatus = "configuration_required"
	}
	if plan.Status != wantStatus || plan.OperationID == "" || plan.CommitSHA != head || plan.SecretEntry != nil ||
		plan.Visibility != api.AppVisibilityInternal || plan.StartCommand != "uvicorn main:app --host 0.0.0.0 --port $PORT" ||
		len(apps) != 0 || probes.Load() != 0 {
		t.Fatalf("unexpected review or planning side effect: %+v (%d apps)", plan, len(apps))
	}

	newHead := strings.Repeat("b", 40)
	g.head.Store(&newHead)
	_, err := client.ApplyFirstGitPreview(t.Context(), plan.OperationID)
	var response *api.APIError
	if !errors.As(err, &response) || response.Problem.Code != api.CodeSourceRefStale {
		t.Fatalf("accepted stale review: %v", err)
	}
	apps, _ = store.ListApps(t.Context(), acct.ID)
	if len(apps) != 0 {
		t.Fatal("stale review created apps")
	}
	g.head.Store(&head)
	if needsSecret {
		browser := &cliAuthTestServer{Handler: handler, apid: s, store: store, sessionCookies: make(map[string]string)}
		session, remote = completeFirstPreviewSecretHandoff(t, g, browser, acct, backend.URL, session, remote, plan, newHead)
	}
	submitted := callFirstPreviewTool(t, session, "gregale_continue_first_git_preview", map[string]any{"operation_id": plan.OperationID, "apply": true})
	if submitted.Status != "pending" || submitted.DeploymentID == "" || probes.Load() != 0 {
		t.Fatalf("first apply did not return a pending receipt: %+v", submitted)
	}
	_ = session.Close()
	remote.Close()

	dep := assertFirstPreviewSubmission(t, store, acct, g, submitted)
	finishFirstPreviewFixtureDeployment(t, store, dep.ID)
	source, _, found, err := readSourceRefArchiveFile(dep.SourcePath, dep.SourceRoot, []string{"main.py"}, 65536, "FastAPI acceptance fixture", true)
	if err != nil || !found {
		t.Fatalf("accepted archive did not contain the FastAPI application: %v", err)
	}
	wantSource := firstPreviewFixture
	var env []string
	if needsSecret {
		wantSource = firstPreviewConfiguredFixture
		env = checkedFirstPreviewRuntimeEnv(t, store, acct, dep)
	}
	if string(source) != wantSource {
		t.Fatal("accepted archive contains an unexpected FastAPI release")
	}
	target.Store(&firstPreviewGatewayTarget{deployment: dep, guest: serveFirstPreviewFixture(t, source, env...)})
	g.head.Store(&newHead)
	session, _ = startFirstPreviewMCP(t, backend.URL, firstPreviewTestKey(t, store, acct))
	reviews := discoverFirstPreviewTools(t, session, firstPreviewTestPR)
	if len(reviews) != 1 {
		t.Fatalf("expected one review, got %d", len(reviews))
	}
	item := reviews[0]
	if item.OperationID != plan.OperationID || item.DeploymentID != dep.ID || item.CommitSHA != head || item.SecretEntry != nil || probes.Load() != 0 {
		t.Fatal("discovery lost the original deployment or probed the guest")
	}
	recovered := callFirstPreviewTool(t, session, "gregale_continue_first_git_preview", map[string]any{"operation_id": item.OperationID})
	if !recovered.Verified || recovered.CommitSHA != head || recovered.CurrentHeadSHA != newHead || recovered.HeadStatus != "changed" ||
		recovered.DeploymentID != dep.ID || recovered.Verification == nil ||
		recovered.Verification.DeploymentID != dep.ID || recovered.Verification.HTTPStatus != 200 ||
		recovered.Verification.Body != firstPreviewFixtureBody || probes.Load() != 1 || len(recovered.MissingKeys) != 0 || recovered.SecretEntry != nil {
		t.Fatalf("reconnect lost verification for %s in state %s (%s), probes %d",
			recovered.DeploymentID, recovered.DeploymentState, recovered.Status, probes.Load())
	}
	retry, err := client.ApplyFirstGitPreview(t.Context(), plan.OperationID)
	if err != nil || retry.DeploymentID != dep.ID || probes.Load() != 1 || g.streams.Load() != 2 {
		t.Fatalf("apply replay changed the exact release or reran work: %+v, %v", retry, err)
	}
	wrongIdentity.Store(true)
	if out, err := client.ContinueFirstGitPreview(t.Context(), plan.OperationID); err == nil || out.Verified {
		t.Fatal("accepted a response from another deployment")
	}
	if needsSecret {
		wrongIdentity.Store(false)
		g.head.Store(&head)
		completeFirstPreviewAutomation(t, session, s, store, acct, g, dep, plan, &target, fixtureDir, backend.URL)
	}
}

type firstGitInterruptedBuildStore struct {
	MemStore    *state.MemStore
	failNext    atomic.Bool
	loseRead    atomic.Bool
	beforeQueue func(context.Context, string) error
}

func (s *firstGitInterruptedBuildStore) DeploymentByID(ctx context.Context, id string) (state.Deployment, error) {
	if s.loseRead.Swap(false) {
		return state.Deployment{}, errors.New("fixture lost the acceptance lookup")
	}
	return s.MemStore.DeploymentByID(ctx, id)
}

func (s *firstGitInterruptedBuildStore) checkQueue(ctx context.Context, deploymentID string) error {
	if s.failNext.Swap(false) {
		s.loseRead.Store(true)
		return errors.New("fixture interrupted before queue commit")
	}
	if s.beforeQueue != nil {
		return s.beforeQueue(ctx, deploymentID)
	}
	return nil
}

func (s *firstGitInterruptedBuildStore) CreateBuildWithID(ctx context.Context, id, deploymentID string, kind state.DeploymentKind, size int64, logPath string) (state.Build, error) {
	if err := s.checkQueue(ctx, deploymentID); err != nil {
		return state.Build{}, err
	}
	return s.MemStore.CreateBuildWithID(ctx, id, deploymentID, kind, size, logPath)
}

func (s *firstGitInterruptedBuildStore) CreateBuildWithIDAndActivity(ctx context.Context, id, deploymentID string, kind state.DeploymentKind, size int64, logPath string, activity state.OrgActivity) (state.Build, int64, error) {
	if err := s.checkQueue(ctx, deploymentID); err != nil {
		return state.Build{}, 0, err
	}
	return s.MemStore.CreateBuildWithIDAndActivity(ctx, id, deploymentID, kind, size, logPath, activity)
}

func testFirstGitPreviewClosesDuringBuildResume(t *testing.T) {
	ctx := t.Context()
	head, archive, _ := firstPreviewFixtureArchive(t, false)
	g := &firstPreviewGitHubFixture{archive: archive}
	g.head.Store(&head)
	s, store, acct, token := firstPreviewTestAPI(t, g, api.PlanPro)
	closeDeadline := time.Now().Add(state.PRPreviewClosedGrace)
	var closeOnQueue atomic.Bool
	interrupted := &firstGitInterruptedBuildStore{MemStore: store, beforeQueue: func(ctx context.Context, deploymentID string) error {
		if !closeOnQueue.Swap(false) {
			return nil
		}
		d, err := store.DeploymentByID(ctx, deploymentID)
		if err != nil {
			return err
		}
		_, err = store.ClosePRPreview(ctx, d.AppID, closeDeadline)
		return err
	}}
	s.store = statetest.NewMem(interrupted)
	var target atomic.Pointer[firstPreviewGatewayTarget]
	var probes atomic.Int32
	var wrong atomic.Bool
	s.WithGatewaydControlURL(firstPreviewTestGateway(t, &target, &probes, &wrong).URL)
	backend := httptest.NewServer(s.handler())
	t.Cleanup(backend.Close)
	client := api.NewClient(backend.URL, token)
	review, err := client.PlanFirstGitPreview(ctx, api.FirstGitPreviewPlanRequest{PullRequest: firstPreviewTestPR, SourceRoot: "api", CheckPath: "/ready"})
	if err != nil || review.Status != "review_required" {
		t.Fatalf("review preview: %s, %v", review.Status, err)
	}
	interrupted.failNext.Store(true)
	if _, err := client.ApplyFirstGitPreview(ctx, review.OperationID); err == nil {
		t.Fatal("expected interruption before the build was queued")
	}
	plan, problem := decodeFirstGitPreview(review.OperationID, hostHMACKeyBytes(), acct)
	if problem != nil {
		t.Fatal(problem)
	}
	appID := plan.previewID().String()
	receipt, err := store.DeploymentSubmission(ctx, appID, plan.AttemptID)
	if err != nil {
		t.Fatal(err)
	}
	closeOnQueue.Store(true)
	_, err = client.ApplyFirstGitPreview(ctx, review.OperationID)
	var response *api.APIError
	if !errors.As(err, &response) || response.Problem.Code != api.CodeSourceRefStale || closeOnQueue.Load() {
		t.Fatalf("resume did not reject the close at build queueing: %v", err)
	}
	dep, err := store.DeploymentByID(ctx, receipt.DeploymentID)
	if err != nil || dep.Status != state.DeployPending || dep.BuildID != "" {
		t.Fatalf("resume queued or changed the deployment: %s %s, %v", dep.Status, dep.BuildID, err)
	}
	app, err := store.AppByID(ctx, appID)
	if err != nil || app.PreviewPrState != state.PreviewPrStateClosed || app.PreviewExpiresAt == nil || !app.PreviewExpiresAt.Equal(closeDeadline) {
		t.Fatalf("resume changed the closed lease: %s %v, %v", app.PreviewPrState, app.PreviewExpiresAt, err)
	}
}

func TestFirstGitApplyRecoversInterruptedBuildAndRestages(t *testing.T) {
	ctx := t.Context()
	head, archive, dir := firstPreviewFixtureArchive(t, false)
	g := &firstPreviewGitHubFixture{archive: archive}
	g.head.Store(&head)
	s, store, acct, token := firstPreviewTestAPI(t, g, api.PlanPro)
	interrupted := &firstGitInterruptedBuildStore{MemStore: store}
	s.store = statetest.NewMem(interrupted)
	var target atomic.Pointer[firstPreviewGatewayTarget]
	var probes atomic.Int32
	var wrong atomic.Bool
	s.WithGatewaydControlURL(firstPreviewTestGateway(t, &target, &probes, &wrong).URL)
	backend := httptest.NewServer(s.handler())
	t.Cleanup(backend.Close)
	client := api.NewClient(backend.URL, token)
	firstPreviewGit(t, dir, "commit", "--quiet", "--allow-empty", "--no-gpg-sign", "-m", "Advance after acceptance")
	moved := strings.TrimSpace(string(firstPreviewGit(t, dir, "rev-parse", "HEAD")))
	review := func() api.FirstGitPreview {
		t.Helper()
		out, err := client.PlanFirstGitPreview(ctx, api.FirstGitPreviewPlanRequest{RepositoryURL: "https://github.com/" + firstPreviewTestRepo, CheckPath: "/ready"})
		if err != nil || out.Status != "review_required" {
			t.Fatalf("review first preview: %s %v", out.Status, err)
		}
		return out
	}
	accepted := func(slug, operation string) state.Deployment {
		t.Helper()
		plan, problem := decodeFirstGitPreview(operation, hostHMACKeyBytes(), acct)
		if problem != nil {
			t.Fatal(problem)
		}
		app, err := store.AppBySlug(ctx, slug)
		if err != nil {
			t.Fatal(err)
		}
		receipt, err := store.DeploymentSubmission(ctx, app.ID, plan.AttemptID)
		if err != nil {
			t.Fatal(err)
		}
		dep, err := store.DeploymentByID(ctx, receipt.DeploymentID)
		if err != nil {
			t.Fatal(err)
		}
		return dep
	}
	reopen := func(plan api.FirstGitPreview, prod bool, slug string, prior state.Deployment) {
		t.Helper()
		ctx := t.Context()
		if prior.BuildID != "" || prior.Status != state.DeployPending {
			t.Fatalf("fixture did not interrupt the accepted deployment: %s %s", prior.Status, prior.BuildID)
		}
		g.head.Store(&moved)
		streams := g.streams.Load()
		session, _ := startFirstPreviewMCP(t, backend.URL, firstPreviewTestKey(t, store, acct))
		args := map[string]any{"operation_id": plan.OperationID, "stage_production": prod, "apply": true}
		out := callFirstPreviewTool(t, session, "gregale_continue_first_git_preview", args)
		if out.DeploymentID != prior.ID || out.CommitSHA != head || g.streams.Load() != streams {
			t.Fatalf("resume replaced or refetched accepted source: %+v", out)
		}
		queued := accepted(slug, plan.OperationID)
		build, err := store.BuildByID(ctx, queued.BuildID)
		if err != nil || build.DeploymentID != prior.ID || build.Status != state.BuildQueued {
			t.Fatalf("resume did not queue the accepted deployment: %+v %v", build, err)
		}
		replayed := callFirstPreviewTool(t, session, "gregale_continue_first_git_preview", args)
		if replayed.DeploymentID != prior.ID || accepted(slug, plan.OperationID).BuildID != build.ID {
			t.Fatal("replay replaced the recovered build")
		}
		g.head.Store(&head)
	}
	verify := func(plan api.FirstGitPreview, dep state.Deployment, prod bool) {
		t.Helper()
		ctx := t.Context()
		finishFirstPreviewFixtureDeployment(t, store, dep.ID)
		target.Store(&firstPreviewGatewayTarget{deployment: dep, guest: serveFirstPreviewFixture(t, []byte(firstPreviewFixture))})
		check := client.ContinueFirstGitPreview
		if prod {
			check = client.ContinueFirstGitProduction
		}
		proof, err := check(ctx, plan.OperationID)
		if err != nil || !proof.Verified || proof.Proof == nil || proof.Proof.DeploymentID != dep.ID || proof.Proof.HTTPStatus != http.StatusOK {
			t.Fatalf("resumed verification did not prove the exact release: %+v %v", proof, err)
		}
	}
	plan := review()
	previewPlan, problem := decodeFirstGitPreview(plan.OperationID, hostHMACKeyBytes(), acct)
	if problem != nil {
		t.Fatal(problem)
	}
	setup := httptest.NewRequestWithContext(authmw.WithPrincipal(ctx, acct, nil, nil), http.MethodPost, "/", nil)
	if problem := s.prepareFirstGitPreview(setup, acct, previewPlan); problem != nil {
		t.Fatal(problem)
	}
	previewID := previewPlan.previewID().String()
	previewApp, err := store.AppByID(ctx, previewID)
	if err != nil {
		t.Fatal(err)
	}
	// Reviewed source ignores the incoming manifest. Successful queueing
	// clears an existing declaration, but failures before queueing leave it.
	manifest := previewApp.Manifest
	manifest.DeclaredAccess = api.ServiceAccessPublic
	requireAuthn := false
	if _, err := store.UpdateApp(ctx, previewID, state.UpdateAppParams{
		Manifest: &manifest, RequireAuthn: &requireAuthn, SetRequireAuthn: true,
		PublicAuth: &state.AppPublicAuthUpdate{Mode: api.AppPublicAuthModeOpen}, SetPublicAuth: true,
	}); err != nil {
		t.Fatal(err)
	}
	checkAccess := func(t *testing.T, declared, mode string, requireAuthn bool) {
		t.Helper()
		app, err := store.AppByID(t.Context(), previewID)
		if err != nil || app.Visibility != api.AppVisibilityInternal || app.Manifest.DeclaredAccess != declared || app.PublicAuthMode != mode || app.RequireAuthn != requireAuthn {
			t.Fatalf("preview access declaration %q, mode %q, require auth %v: %v", app.Manifest.DeclaredAccess, app.PublicAuthMode, app.RequireAuthn, err)
		}
	}
	t.Run("failed source storage preserves manifest access", func(t *testing.T) {
		t.Setenv("FAAS_STORAGE_BACKEND", "oci")
		t.Setenv("FAAS_OCI_REGISTRY", "")
		interrupted.loseRead.Store(true)
		t.Cleanup(func() { interrupted.loseRead.Store(false) })
		if _, err := client.ApplyFirstGitPreview(t.Context(), plan.OperationID); err == nil {
			t.Fatal("expected a source storage failure")
		}
		checkAccess(t, api.ServiceAccessPublic, api.AppPublicAuthModeOpen, false)
		if !interrupted.loseRead.Load() {
			t.Fatal("a failure before acceptance must not attempt an acceptance lookup")
		}
		if _, err := store.LatestDeployment(t.Context(), previewID); !errors.Is(err, state.ErrNotFound) {
			t.Fatalf("source handoff failure created a deployment: %v", err)
		}
	})
	interrupted.failNext.Store(true)
	if _, err := client.ApplyFirstGitPreview(ctx, plan.OperationID); err == nil {
		t.Fatal("the test did not interrupt first preview apply")
	}
	preview := accepted(plan.PreviewApp, plan.OperationID)
	checkAccess(t, api.ServiceAccessPublic, api.AppPublicAuthModeOpen, false)
	reopen(plan, false, plan.PreviewApp, preview)
	checkAccess(t, "", api.AppPublicAuthModeBearer, true)
	verify(plan, preview, false)

	expired := expiredFirstGitFixtureOperation(t, acct, plan.OperationID)
	assertStageExpired := func() {
		t.Helper()
		_, err := client.StageFirstGitProduction(ctx, expired)
		var apiErr *api.APIError
		if !errors.As(err, &apiErr) || apiErr.Problem.Code != "first_preview_expired" {
			t.Fatalf("expired receipt must require review before starting a build: %v", err)
		}
	}
	assertStageExpired()
	interrupted.failNext.Store(true)
	if _, err := client.StageFirstGitProduction(ctx, plan.OperationID); err == nil {
		t.Fatal("the test did not interrupt production stage apply")
	}
	stage := accepted(plan.App, plan.OperationID)
	assertStageExpired()
	reopen(plan, true, plan.App, stage)
	if _, err := store.SetDeploymentFailed(ctx, stage.ID, api.CodeDeployFailed, "fixture first stage failed"); err != nil {
		t.Fatal(err)
	}

	replacement := review()
	applied, err := client.ApplyFirstGitPreview(ctx, replacement.OperationID)
	if err != nil || applied.DeploymentID == preview.ID || applied.DeploymentID == "" {
		t.Fatalf("replacement preview was not accepted: %+v %v", applied, err)
	}
	verify(replacement, accepted(replacement.PreviewApp, replacement.OperationID), false)
	out, err := client.StageFirstGitProduction(ctx, replacement.OperationID)
	if err != nil || out.DeploymentID == "" || out.DeploymentID == stage.ID || out.Production == nil || out.Production.TrafficPercent != 0 {
		t.Fatalf("apply did not replace the failed stage at zero traffic: %+v %v", out, err)
	}
	old := accepted(plan.App, plan.OperationID)
	if old.ID != stage.ID || old.Status != state.DeployFailed {
		t.Fatal("restaging lost the original failure receipt")
	}
	verify(replacement, accepted(replacement.App, replacement.OperationID), true)
}

func expiredFirstGitFixtureOperation(t *testing.T, acct state.Account, operation string) string {
	t.Helper()
	key := hostHMACKeyBytes()
	p, problem := decodeFirstGitPreview(operation, key, acct)
	if problem != nil {
		t.Fatal(problem)
	}
	expired := time.Now().Add(-api.FirstGitPreviewReceiptTTL - time.Minute)
	p.Receipt.ReviewExpires, p.Receipt.OperationID = &expired, ""
	return p.sign(key)
}

func TestFirstGitRepositoryPreviewWithoutPullRequest(t *testing.T) {
	ctx := t.Context()
	head, archive, dir := firstPreviewFixtureArchive(t, true)
	g := &firstPreviewGitHubFixture{archive: archive}
	g.head.Store(&head)
	s, store, acct, token := firstPreviewTestAPI(t, g, api.PlanFree)
	t.Cleanup(withTestRecipient(t))
	var target atomic.Pointer[firstPreviewGatewayTarget]
	var probes atomic.Int32
	var wrongIdentity atomic.Bool
	s.WithGatewaydControlURL(firstPreviewTestGateway(t, &target, &probes, &wrongIdentity).URL)
	backend := httptest.NewServer(s.handler())
	t.Cleanup(backend.Close)
	client := api.NewClient(backend.URL, token)
	repo := "https://github.com/" + firstPreviewTestRepo
	args := map[string]any{"repository_url": repo}
	session, remote := startFirstPreviewMCP(t, backend.URL, token)

	filler, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "full-personal-workspace", Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	blocked := callFirstPreviewTool(t, session, "gregale_plan_first_git_preview", args)
	if blocked.Status != "quota_blocked" || blocked.Quota == nil || blocked.Quota.AppSlotsAvailable != 0 || !blocked.Quota.NeedsAppSlot {
		t.Fatalf("repository plan did not show quota before provisioning: %+v", blocked.Quota)
	}
	var response *api.APIError
	if _, err := client.ApplyFirstGitPreview(ctx, blocked.OperationID); !errors.As(err, &response) ||
		response.Problem.Code != "first_preview_quota_blocked" {
		t.Fatalf("repository apply bypassed quota preflight: %v", err)
	}
	apps, err := store.ListApps(ctx, acct.ID)
	if err != nil || len(apps) != 1 || apps[0].ID != filler.ID {
		t.Fatalf("the blocked review allocated apps: %d %v", len(apps), err)
	}
	if err := store.DeleteApp(ctx, filler.ID); err != nil {
		t.Fatal(err)
	}
	g.streams.Store(0)

	plan := callFirstPreviewTool(t, session, "gregale_plan_first_git_preview", args)
	if plan.Status != "configuration_required" || plan.RepositoryURL != repo || plan.PullRequest != "" ||
		plan.BaseBranch != "main" || plan.SourceRoot != "api" || plan.CommitSHA != head || plan.CheckPath != "/ready" ||
		plan.StartCommand != "uvicorn main:app --host 0.0.0.0 --port $PORT" ||
		plan.Visibility != api.AppVisibilityInternal || plan.Quota == nil || plan.Quota.DeveloperSlotsAvailable != 1 {
		t.Fatalf("unexpected repository preview review: status %s repo %s root %s ref %s quota %+v",
			plan.Status, plan.RepositoryURL, plan.SourceRoot, plan.BaseBranch, plan.Quota)
	}
	firstPreviewGit(t, dir, "commit", "--quiet", "--allow-empty", "--no-gpg-sign", "-m", "Move main beyond the reviewed release")
	moved := strings.TrimSpace(string(firstPreviewGit(t, dir, "rev-parse", "HEAD")))
	browser := &cliAuthTestServer{Handler: backend.Config.Handler, apid: s, store: store, sessionCookies: make(map[string]string)}
	session, remote = completeFirstPreviewSecretHandoff(t, g, browser, acct, backend.URL, session, remote, plan, moved)
	apply := map[string]any{"operation_id": plan.OperationID, "apply": true}
	submitted := callFirstPreviewTool(t, session, "gregale_continue_first_git_preview", apply)
	dep := assertFirstPreviewSubmission(t, store, acct, g, submitted)
	if dep.PRNumber != 0 || dep.Kind != state.DeploymentKindPreview {
		t.Fatalf("repository preview invented a pull request: %s PR %d", dep.Kind, dep.PRNumber)
	}
	_ = session.Close()
	remote.Close()
	session, _ = startFirstPreviewMCP(t, backend.URL, firstPreviewTestKey(t, store, acct))
	reviews := discoverFirstPreviewTools(t, session, repo)
	if len(reviews) != 2 || reviews[0].OperationID != plan.OperationID || reviews[0].DeploymentID != dep.ID ||
		reviews[1].OperationID != blocked.OperationID || reviews[1].DeploymentID != "" || probes.Load() != 0 {
		t.Fatal("recovery confused a blocked review with the accepted deployment")
	}
	resume := map[string]any{"operation_id": reviews[0].OperationID}
	pending := callFirstPreviewTool(t, session, "gregale_continue_first_git_preview", resume)
	if pending.Status != "pending" || pending.DeploymentID != dep.ID || probes.Load() != 0 {
		t.Fatalf("fresh client did not recover the exact pending release: %s %s", pending.Status, pending.DeploymentID)
	}
	assertFirstGitUnfinished(t, client, map[string]string{plan.OperationID: api.UnfinishedActionVerify, blocked.OperationID: api.UnfinishedActionReview}, dep.ID)
	finishFirstPreviewFixtureDeployment(t, store, dep.ID)
	source, _, found, err := readSourceRefArchiveFile(dep.SourcePath, dep.SourceRoot, []string{"main.py"}, 65536, "repository FastAPI fixture", true)
	if err != nil || !found || string(source) != firstPreviewConfiguredFixture {
		t.Fatalf("the repository preview staged different source: %v", err)
	}
	env := checkedFirstPreviewRuntimeEnv(t, store, acct, dep)
	target.Store(&firstPreviewGatewayTarget{deployment: dep, guest: serveFirstPreviewFixture(t, source, env...)})
	verified := callFirstPreviewTool(t, session, "gregale_continue_first_git_preview", resume)
	if !verified.Verified || verified.Proof == nil || !verified.Proof.Matches(plan.PreviewApp, head, dep.ID) ||
		verified.Verification == nil || verified.Verification.Body != firstPreviewFixtureBody || verified.RepositoryPreviews ||
		probes.Load() != 1 {
		t.Fatalf("the preview did not verify the reviewed response: status %s deployment %s", verified.Status, verified.DeploymentID)
	}
	assertFirstGitUnfinished(t, client, map[string]string{blocked.OperationID: api.UnfinishedActionReview}, "")

	g.head.Store(&moved)
	fresh, _ := startFirstPreviewMCP(t, backend.URL, firstPreviewTestKey(t, store, acct))
	checkFirstPreviewCommitLookup(t, fresh, head, dep.ID, http.StatusOK)
	reopened := callFirstPreviewTool(t, fresh, "gregale_continue_first_git_preview", resume)
	if !reopened.HasExactPreviewProof() || reopened.Proof == nil || !reopened.Proof.Matches(plan.PreviewApp, head, dep.ID) || reopened.HeadStatus != "changed" ||
		reopened.CurrentHeadSHA != moved || probes.Load() != 1 || g.prLookups.Load() != 0 {
		t.Fatalf("branch advance displaced the original verification: %s %s", reopened.Status, reopened.CurrentHeadSHA)
	}
	if action, ok := verified.NextAction("review_production"); !ok || action.RequiresApproval || !action.Arguments["stage_production"] {
		t.Fatal("missing stage review guidance")
	}
	if _, ok := reopened.NextAction("review_production"); ok || reopened.Verification != nil {
		t.Fatal("a moved branch offered a new stage or fabricated a probe")
	}
	force := map[string]any{"operation_id": plan.OperationID, "fresh_probe": true}
	probed := callFirstPreviewTool(t, fresh, "gregale_continue_first_git_preview", force)
	if !probed.HasExactPreviewProof() || probed.Verification == nil || probed.Verification.Body != firstPreviewFixtureBody || probed.DeploymentID != dep.ID || probes.Load() != 2 {
		t.Fatal("fresh qualification reused saved evidence")
	}
	if !probed.Proof.CheckedAt.Equal(verified.Proof.CheckedAt) || probed.Proof.HTTPStatus != verified.Proof.HTTPStatus || probed.Proof.DeploymentID != verified.Proof.DeploymentID {
		t.Fatal("a fresh probe returned a proof that was never saved")
	}
	wrongIdentity.Store(true)
	failed, err := fresh.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_continue_first_git_preview", Arguments: force})
	if err != nil || !failed.IsError || probes.Load() != 3 {
		t.Fatal("fresh verification accepted another release")
	}
	wrongIdentity.Store(false)
	toApprove := map[string]any{"operation_id": plan.OperationID, "enable_repository_previews": true}
	result, err := fresh.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_continue_first_git_preview", Arguments: toApprove})
	if err != nil || !result.IsError {
		t.Fatal("updated branch accepted a stale repository preview approval")
	}
	g.head.Store(&head)
	enabled := callFirstPreviewTool(t, fresh, "gregale_continue_first_git_preview", toApprove)
	if !enabled.RepositoryPreviews || enabled.DeploymentID != dep.ID {
		t.Fatal("explicit repository approval did not retain the original release")
	}
	parent, err := store.AppBySlug(ctx, plan.App)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetGithubInstallBindingForApp(ctx, parent.ID, acct.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatal("repository preview approval created a production binding")
	}
	verifyFirstGitProductionFixture(t, backend.URL, s, store, acct, g, plan, dep, parent, moved, &target, &wrongIdentity, &probes)
}

func verifyFirstGitProductionFixture(t *testing.T, backend string, s *server, store *state.MemStore, acct state.Account,
	g *firstPreviewGitHubFixture, plan api.FirstGitPreview, preview state.Deployment, parent state.App, moved string,
	target *atomic.Pointer[firstPreviewGatewayTarget], wrongIdentity *atomic.Bool, probes *atomic.Int32) {
	t.Helper()
	ctx := t.Context()
	confirmed := map[string]any{"operation_id": plan.OperationID, "stage_production": true}
	apply := map[string]any{"operation_id": plan.OperationID, "stage_production": true, "apply": true}
	session, remote := startFirstPreviewMCP(t, backend, firstPreviewTestKey(t, store, acct))
	check := func(session *mcp.ClientSession, args map[string]any) api.FirstGitPreview {
		t.Helper()
		return callFirstPreviewTool(t, session, "gregale_continue_first_git_preview", args)
	}
	planned := check(session, confirmed)
	if planned.Status != "configuration_required" || planned.Production == nil ||
		planned.Production.PreviewDeploymentID != preview.ID || planned.Production.Scope != api.DefaultEnvScope ||
		planned.Production.TrafficPercent != 0 || !slices.Equal(planned.MissingKeys, []string{firstPreviewTestKeyName}) ||
		planned.SecretEntry != nil || planned.DeploymentID != "" {
		t.Fatalf("production review did not identify the scoped setup: %s %+v", planned.Status, planned.Production)
	}
	needsKey := check(session, apply)
	if needsKey.Status != "configuration_required" || needsKey.SecretEntry == nil || needsKey.SecretEntry.Scope != api.DefaultEnvScope {
		t.Fatal("production did not return a default-scope owner link")
	}
	if deps, err := store.ListDeploymentsForApp(ctx, parent.ID, 10, 0); err != nil || len(deps) != 0 {
		t.Fatal("missing production configuration allowed a build")
	}
	browser := &cliAuthTestServer{Handler: s.handler(), apid: s, store: store, sessionCookies: make(map[string]string)}
	owner := browser.issueBrowserSessionForTest(t, acct.Email)
	entry, csrfCookie, csrf := firstPreviewOwnerSecretForm(t, browser, owner, needsKey.SecretEntry.EntryURL, api.DefaultEnvScope)
	forms := secretEntryFixture{server: browser}
	g.head.Store(&moved)
	if response := forms.submit(entry, csrfCookie, csrf, owner, firstProductionTestSecret); response.Code != http.StatusConflict {
		t.Fatalf("a stale production entry link returned %d", response.Code)
	}
	g.head.Store(&plan.CommitSHA)
	if response := forms.submit(entry, csrfCookie, csrf, owner, firstProductionTestSecret); response.Code != http.StatusOK ||
		strings.Contains(response.Body.String(), firstProductionTestSecret) {
		t.Fatalf("the production owner form returned %d", response.Code)
	}
	reviewed := check(session, confirmed)
	if reviewed.Status != "review_required" || len(reviewed.MissingKeys) != 0 {
		t.Fatalf("the production configuration did not unblock staging: %s", reviewed.Status)
	}
	staged := check(session, apply)
	if staged.Status != "pending" || staged.DeploymentID == "" || staged.DeploymentID == preview.ID || staged.Production == nil {
		t.Fatalf("the reviewed production deployment was not staged: %s %s", staged.Status, staged.DeploymentID)
	}
	if retry := check(session, apply); retry.DeploymentID != staged.DeploymentID {
		t.Fatal("replaying apply selected a different production deployment")
	}
	dep, err := store.DeploymentByID(ctx, staged.DeploymentID)
	if err != nil || dep.AppID != parent.ID || dep.CommitSHA != preview.CommitSHA || dep.SourceSHA256 != preview.SourceSHA256 ||
		dep.Kind != state.DeploymentKindGitHub || dep.Scope != api.DefaultEnvScope || dep.TrafficPercent != 0 || !dep.TrafficPercentExplicit {
		t.Fatalf("staging did not pin the reviewed production source at zero traffic: %v", err)
	}
	_ = session.Close()
	remote.Close()
	g.head.Store(&moved)
	fresh, _ := startFirstPreviewMCP(t, backend, firstPreviewTestKey(t, store, acct))
	items := discoverFirstPreviewTools(t, fresh, plan.RepositoryURL)
	if len(items) == 0 {
		t.Fatal("production stage was not discoverable")
	}
	if a, ok := items[0].NextAction("resume_stage"); !ok || a.DeploymentID != dep.ID || a.Arguments["apply"] {
		t.Fatal("reconnection lost the exact production stage")
	}
	pending := check(fresh, confirmed)
	if pending.Status != "pending" || pending.DeploymentID != dep.ID || pending.Production == nil || probes.Load() != 3 {
		t.Fatal("a fresh MCP session did not recover the pending production target")
	}
	finishFirstPreviewFixtureDeployment(t, store, dep.ID)
	baseline, err := store.ReadReleaseReview(ctx, parent.ID, api.DefaultEnvScope)
	if err != nil || len(baseline.ServingDeploymentIDs) != 0 {
		t.Fatal("the staged build appeared in the production serving set")
	}
	source, _, found, err := readSourceRefArchiveFile(dep.SourcePath, dep.SourceRoot, []string{"main.py"}, 65536, "staged FastAPI fixture", true)
	if err != nil || !found || string(source) != firstPreviewConfiguredFixture {
		t.Fatalf("the staged production archive contains unexpected source: %v", err)
	}
	sealed, err := store.GetAppSecretInScope(ctx, acct.ID, parent.ID, api.DefaultEnvScope, firstPreviewTestKeyName)
	if err != nil || sealed == nil {
		t.Fatal("production did not receive the production-scope value")
	}
	env, binding, err := secretbox.OpenMultiBound(mfaIdentities(), sealed.Ciphertext)
	if err != nil || binding.Check(acct.ID) != nil || env[firstPreviewTestKeyName] != firstProductionTestSecret {
		t.Fatal("the stored production value was not the distinct owner entry")
	}
	target.Store(&firstPreviewGatewayTarget{deployment: dep, guest: serveFirstPreviewFixture(t, source, firstPreviewTestKeyName+"="+env[firstPreviewTestKeyName])})
	// Reopen the accepted stage and obtain a new activation review after
	// the original first-preview receipt has expired.
	plan.OperationID = expiredFirstGitFixtureOperation(t, acct, plan.OperationID)
	confirmed["operation_id"] = plan.OperationID
	wrongIdentity.Store(true)
	wrong, err := fresh.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_continue_first_git_preview", Arguments: confirmed})
	if err != nil || !wrong.IsError {
		t.Fatal("the staged verification accepted a response from another deployment")
	}
	wrongIdentity.Store(false)
	verified := check(fresh, confirmed)
	expectedHTTP := http.StatusOK
	if os.Getenv("GREGALE_TEST_FASTAPI_PYTHON") != "" {
		expectedHTTP = http.StatusCreated
	}
	if !verified.Verified || verified.Proof == nil || !verified.Proof.Matches(parent.Slug, dep.CommitSHA, dep.ID) ||
		verified.Proof.HTTPStatus != expectedHTTP || verified.Verification != nil || probes.Load() != 5 {
		t.Fatalf("production proof did not identify the exact response: %s %+v", verified.Status, verified.Proof)
	}
	reconnected, _ := startFirstPreviewMCP(t, backend, firstPreviewTestKey(t, store, acct))
	reopened := check(reconnected, confirmed)
	if reopened.Proof == nil || *reopened.Proof != *verified.Proof ||
		reopened.Production == nil || reopened.Production.TrafficPercent != 0 || probes.Load() != 5 {
		t.Fatal("reconnecting did not return the saved staged response proof")
	}
	if _, err := store.GetGithubInstallBindingForApp(ctx, parent.ID, acct.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatal("production staging configured automatic pushes")
	}
	verifyFirstGitActivationFixture(t, backend, s, store, acct, plan, parent, target.Load(), expectedHTTP)
}

// firstPreviewServingTransport only redirects the connection to the isolated
// gateway; the canonical URL still goes through the real serving proof client.
type firstPreviewServingTransport struct {
	base    http.RoundTripper
	gateway string
}

func (tr firstPreviewServingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	local, err := url.Parse(tr.gateway)
	if err != nil {
		return nil, err
	}
	out := req.Clone(req.Context())
	out.URL.Host = local.Host
	return tr.base.RoundTrip(out)
}

func verifyFirstGitActivationFixture(t *testing.T, backend string, s *server, store *state.MemStore, acct state.Account,
	plan api.FirstGitPreview, parent state.App, target *firstPreviewGatewayTarget, expectedHTTP int) {
	t.Helper()
	ctx := t.Context()
	domain := strings.Trim(hostidentity.Configured().Apps, ".")
	host := parent.Slug + "." + domain
	exactURL := "https://" + host + plan.CheckPath
	var wrong atomic.Bool
	var checks atomic.Int32
	gateway := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		app, err := store.AppByID(r.Context(), parent.ID)
		serving, servingErr := s.soleProductionDeployment(r.Context(), parent.ID)
		if err != nil || servingErr != nil || app.Visibility != api.AppVisibilityPublic || serving != target.deployment.ID ||
			r.Host != host || r.URL.Path != plan.CheckPath || r.Header.Get("Authorization") != "" {
			t.Error("public check did not use the canonical unauthenticated route and exact serving deployment")
			http.Error(w, "unexpected public route", http.StatusConflict)
			return
		}
		checks.Add(1)
		req, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, target.guest+r.URL.Path, nil)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Error(err)
			http.Error(w, "fixture unavailable", http.StatusBadGateway)
			return
		}
		defer func() { _ = res.Body.Close() }()
		id := serving
		if wrong.Load() {
			id = uuid.NewString()
		}
		token := r.Header.Get(routeprobe.ServingTokenHeader)
		w.Header().Set(api.DeploymentIDHeader, id)
		w.Header().Set(apihostingreceipt.ServedResponseHeader, apihostingreceipt.CandidateResponseProof(id, token))
		w.WriteHeader(res.StatusCode)
		_, _ = io.Copy(w, res.Body)
	}))
	t.Cleanup(gateway.Close)
	client := gateway.Client()
	client.Transport = firstPreviewServingTransport{base: client.Transport, gateway: gateway.URL}
	s.servingPromotionProbe = (routeprobe.Client{AppsDomain: domain, HTTP: client}).ProbeServing
	t.Cleanup(func() { s.servingPromotionProbe = nil })

	input := map[string]any{"operation_id": plan.OperationID, "activate_production": true}
	session, remote := startFirstPreviewMCP(t, backend, firstPreviewTestKey(t, store, acct))
	check := func(client *mcp.ClientSession, args map[string]any) api.FirstGitPreview {
		t.Helper()
		return callFirstPreviewTool(t, client, "gregale_continue_first_git_preview", args)
	}
	review := check(session, input)
	if review.Status != api.FirstGitActivationReviewRequired || review.DeploymentID != target.deployment.ID ||
		review.CommitSHA != plan.CommitSHA || review.Activation == nil || review.Activation.ProductionURL != exactURL ||
		review.Activation.ReviewToken == "" || review.Activation.Visibility != api.AppVisibilityPublic ||
		review.Visibility != api.AppVisibilityInternal || review.Activation.TrafficPercent != 100 || checks.Load() != 0 {
		t.Fatalf("first activation review did not pin the public route: %s %s", review.Status, review.DeploymentID)
	}
	if a, ok := review.NextAction("activate_production"); !ok || !a.RequiresApproval || a.TrafficEffect != "public_100_percent" || a.ExpiresAt == nil || !a.Arguments["apply"] {
		t.Fatal("missing separate activation approval")
	}
	approval := map[string]any{"operation_id": plan.OperationID, "activate_production": true, "apply": true}
	expectRejected := func() {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_continue_first_git_preview", Arguments: approval})
		if err != nil || !result.IsError {
			t.Fatal("unreviewed first activation was accepted")
		}
		app, appErr := store.AppByID(ctx, parent.ID)
		serving, servingErr := s.soleProductionDeployment(ctx, parent.ID)
		if appErr != nil || servingErr != nil || app.Visibility != api.AppVisibilityInternal || serving != "" {
			t.Fatal("the rejected activation changed production routing")
		}
	}
	expectRejected()
	approval["activation_review"] = review.Activation.ReviewToken + "x"
	expectRejected()
	approval["activation_review"] = review.Activation.ReviewToken
	published := check(session, approval)
	if published.Status != api.FirstGitActivationPending || published.DeploymentID != target.deployment.ID ||
		published.Visibility != api.AppVisibilityPublic || published.Activation == nil || published.Activation.AcceptedAt == nil ||
		published.Activation.ReviewToken != "" || checks.Load() != 0 {
		t.Fatalf("activation did not return the exact accepted release: %s", published.Status)
	}

	_ = session.Close()
	remote.Close()
	reconnected, _ := startFirstPreviewMCP(t, backend, firstPreviewTestKey(t, store, acct))
	wrong.Store(true)
	pending := check(reconnected, input)
	if pending.Status != api.FirstGitActivationPending || pending.Verified || pending.Activation.Proof != nil {
		t.Fatal("a response attested for a different release completed the activation")
	}
	wrong.Store(false)
	// Process the durable record with no MCP request running. A later session
	// must be able to read the recorded proof without making another GET.
	_ = reconnected.Close()
	s.runFirstGitActivationCheckPass(ctx, store)
	fresh, _ := startFirstPreviewMCP(t, backend, firstPreviewTestKey(t, store, acct))
	verified := check(fresh, input)
	if verified.Status != api.FirstGitActivationVerified || !verified.Verified || verified.Activation == nil ||
		verified.Activation.Proof == nil || !verified.Activation.Proof.VerifiesExpectedDeployment() ||
		verified.Activation.Proof.ObservedDeploymentID != target.deployment.ID || verified.Activation.Proof.URL != exactURL ||
		verified.Activation.Proof.HTTPStatus != expectedHTTP || verified.Verification != nil || checks.Load() != 2 {
		t.Fatalf("fresh MCP client did not recover exact public proof: %s %+v", verified.Status, verified.Activation)
	}
	if !verified.HasExactActivationProof() {
		t.Fatal("public evidence does not match the reviewed production route")
	}
	rows := discoverFirstPreviewTools(t, fresh, plan.RepositoryURL)
	if len(rows) == 0 {
		t.Fatal("activation is not discoverable")
	}
	if a, ok := rows[0].NextAction("resume_activation"); !ok || a.DeploymentID != target.deployment.ID || a.Arguments["apply"] {
		t.Fatal("discovery did not recover the activated release")
	}
	again := check(fresh, approval)
	if again.Status != verified.Status || again.Activation.Proof == nil || *again.Activation.Proof != *verified.Activation.Proof || checks.Load() != 2 {
		t.Fatal("retrying approval repeated or changed a verified activation")
	}
}

func finishFirstPreviewFixtureDeployment(t *testing.T, store *state.MemStore, deploymentID string) {
	t.Helper()
	ctx := t.Context()
	if _, err := store.AppendDeploymentStage(ctx, deploymentID, state.StageSourceDownload, state.StageReadiness, time.Now(), "fixture source ready"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CloseDeploymentStage(ctx, deploymentID, state.StageReadiness, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateDeploymentStatus(ctx, deploymentID, state.DeployLive, ""); err != nil {
		t.Fatal(err)
	}
}

func firstPreviewFixtureArchive(t *testing.T, needsSecret bool) (string, []byte, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "api"), 0700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"api/main.py": firstPreviewFixture, "api/requirements.txt": "fastapi\nuvicorn\n", "README.md": "private fixture\n"}
	if needsSecret {
		if err := os.Mkdir(filepath.Join(root, "api", ".gregale"), 0700); err != nil {
			t.Fatal(err)
		}
		files["api/main.py"] = firstPreviewConfiguredFixture
		files["api/.gregale/required-secrets.json"] = fmt.Sprintf("[%q]", firstPreviewTestKeyName)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	firstPreviewGit(t, root, "init", "--quiet", "--initial-branch=main", "--object-format=sha1")
	firstPreviewGit(t, root, "add", ".")
	firstPreviewGit(t, root, "commit", "--quiet", "--no-gpg-sign", "-m", "Private FastAPI release")
	head := strings.TrimSpace(string(firstPreviewGit(t, root, "rev-parse", "HEAD")))
	return head, firstPreviewGit(t, root, "archive", "--format=tar.gz", "--prefix=fixture/", head), root
}

func firstPreviewGit(t *testing.T, dir string, args ...string) []byte {
	t.Helper()
	prefix := []string{"-c", "core.hooksPath=/dev/null", "-c", "user.name=Fixture", "-c", "user.email=fixture@example.test"}
	cmd := exec.CommandContext(t.Context(), "git", append(prefix, args...)...)
	cmd.Dir = dir
	raw, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return raw
}

func assertFirstPreviewSubmission(t *testing.T, store *state.MemStore, acct state.Account, g *firstPreviewGitHubFixture, submitted api.FirstGitPreview) state.Deployment {
	t.Helper()
	ctx := t.Context()
	dep, err := store.DeploymentByID(ctx, submitted.DeploymentID)
	if err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(dep.SourcePath)
	digest := sha256.Sum256(g.archive)
	if err != nil || !bytes.Equal(contents, g.archive) || dep.SourceSHA256 != hex.EncodeToString(digest[:]) || dep.CommitSHA != submitted.CommitSHA {
		t.Fatalf("accepted deployment did not pin the reviewed Git source: %+v, %v", dep, err)
	}
	if _, err := store.BuildByDeployment(ctx, dep.ID); err != nil {
		t.Fatal(err)
	}
	apps, _ := store.ListApps(ctx, acct.ID)
	if len(apps) != 2 {
		t.Fatalf("wanted one parent and its preview, got %d", len(apps))
	}
	for _, app := range apps {
		if app.Visibility != api.AppVisibilityInternal {
			t.Fatalf("app %s is not private", app.Slug)
		}
		if _, err := store.GetGithubInstallBindingForApp(ctx, app.ID, acct.ID); !errors.Is(err, state.ErrNotFound) {
			t.Fatalf("first preview created a GitHub automation binding: %v", err)
		}
		deployments, err := store.ListDeploymentsForApp(ctx, app.ID, 10, 0)
		if err != nil || app.Slug == submitted.App && len(deployments) != 0 ||
			app.Slug == submitted.PreviewApp && (len(deployments) != 1 || deployments[0].ID != dep.ID) {
			t.Fatalf("unexpected deployments for %s: %+v, %v", app.Slug, deployments, err)
		}
	}
	return dep
}

type firstPreviewGatewayTarget struct {
	deployment state.Deployment
	guest      string
}

func firstPreviewTestGateway(t *testing.T, target *atomic.Pointer[firstPreviewGatewayTarget], probes *atomic.Int32, wrong *atomic.Bool) *httptest.Server {
	t.Helper()
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == api.DeploymentResponseCheckCapabilitiesControlPath {
			_ = json.NewEncoder(w).Encode(api.DeploymentResponseCheckCapabilities{ProtocolVersion: api.DeploymentResponseCheckProtocolVersion, Available: true})
			return
		}
		selected := target.Load()
		var check api.DeploymentResponseCheckRequest
		if selected == nil || r.Header.Get("Authorization") != "" || r.URL.Query().Get("deployment_id") != selected.deployment.ID ||
			json.NewDecoder(r.Body).Decode(&check) != nil || check.Path != "/ready" || check.AppID != selected.deployment.AppID {
			t.Error("gateway check did not pin the accepted private deployment")
			http.Error(w, "incorrect target", http.StatusConflict)
			return
		}
		probes.Add(1)
		request, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, selected.guest+check.Path, nil)
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Error(err)
			http.Error(w, "guest unavailable", http.StatusBadGateway)
			return
		}
		defer func() { _ = response.Body.Close() }()
		raw, _ := io.ReadAll(io.LimitReader(response.Body, api.DeploymentResponseCheckMaxBodyBytes))
		id := selected.deployment.ID
		if wrong.Load() {
			id = uuid.NewString()
		}
		_ = json.NewEncoder(w).Encode(api.DeploymentResponseCheckResult{AppID: check.AppID, DeploymentID: id, Scope: check.Scope,
			InstanceID: uuid.NewString(), HTTPStatus: response.StatusCode, Body: string(raw)})
	}))
	t.Cleanup(gateway.Close)
	return gateway
}

func serveFirstPreviewFixture(t *testing.T, source []byte, env ...string) string {
	t.Helper()
	python := os.Getenv("GREGALE_TEST_FASTAPI_PYTHON")
	if python == "" {
		guest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/ready" {
				t.Error("unexpected fixture request")
				http.NotFound(w, r)
				return
			}
			_, _ = io.WriteString(w, firstPreviewFixtureBody)
		}))
		t.Cleanup(guest.Close)
		return guest.URL
	}

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.py"), source, 0600); err != nil {
		t.Fatal(err)
	}
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	url := "http://" + listener.Addr().String()
	file, err := listener.File()
	_ = listener.Close()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	cmd := exec.CommandContext(t.Context(), python, "-m", "uvicorn", "main:app", "--fd", "3", "--log-level", "warning")
	cmd.Dir = root
	cmd.Env = append(cmd.Environ(), env...)
	cmd.ExtraFiles = []*os.File{file}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	client := &http.Client{Timeout: 250 * time.Millisecond}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if response, err := client.Get(url + "/openapi.json"); err == nil {
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return url
			}
		}
	}
	t.Fatal("isolated FastAPI workload did not become ready")
	return ""
}

func completeFirstPreviewSecretHandoff(
	t *testing.T, g *firstPreviewGitHubFixture, browser *cliAuthTestServer, acct state.Account, backend string,
	session *mcp.ClientSession, remote *httptest.Server, plan api.FirstGitPreview, movedHead string,
) (*mcp.ClientSession, *httptest.Server) {
	t.Helper()
	ctx := t.Context()
	if len(plan.MissingKeys) != 1 || plan.MissingKeys[0] != firstPreviewTestKeyName {
		t.Fatalf("the declared key did not block the review: %+v", plan.MissingKeys)
	}
	assertPreviewSecretRequestScope(t, browser.store, acct, backend, plan.OperationID)
	apply := map[string]any{"operation_id": plan.OperationID, "apply": true}
	blocked := callFirstPreviewTool(t, session, "gregale_continue_first_git_preview", apply)
	if blocked.Status != "configuration_required" || blocked.OperationID != plan.OperationID || blocked.DeploymentID != "" ||
		blocked.SecretEntry == nil || blocked.SecretEntry.Scope != api.PreviewEnvScope ||
		blocked.SecretEntry.Key != firstPreviewTestKeyName || blocked.SecretEntry.EntryURL == "" {
		t.Fatalf("apply did not return the scoped owner handoff: %+v", blocked)
	}
	apps, err := browser.store.ListApps(ctx, acct.ID)
	if err != nil || len(apps) != 1 || apps[0].Slug != plan.App || apps[0].Visibility != api.AppVisibilityInternal || g.streams.Load() != 1 {
		t.Fatalf("secret setup admitted a workload before the key was ready: %d apps, %d source reads, %v", len(apps), g.streams.Load(), err)
	}
	if deps, err := browser.store.ListDeploymentsForApp(ctx, apps[0].ID, 10, 0); err != nil || len(deps) != 0 {
		t.Fatalf("secret setup queued a deployment: %d, %v", len(deps), err)
	}
	_ = session.Close()
	remote.Close()

	token := firstPreviewTestKey(t, browser.store, acct)
	session, remote = startFirstPreviewMCP(t, backend, token)
	resume := map[string]any{"operation_id": plan.OperationID}
	waiting := callFirstPreviewTool(t, session, "gregale_continue_first_git_preview", resume)
	if waiting.Status != "configuration_required" || len(waiting.MissingKeys) != 1 {
		t.Fatalf("fresh client lost the blocked review: %+v", waiting)
	}
	replayed := callFirstPreviewTool(t, session, "gregale_continue_first_git_preview", apply)
	if replayed.SecretEntry == nil || replayed.SecretEntry.EntryURL != blocked.SecretEntry.EntryURL {
		t.Fatal("retry issued a second secret-entry page")
	}

	owner := browser.issueBrowserSessionForTest(t, acct.Email)
	entry, csrfCookie, csrf := firstPreviewOwnerSecretForm(t, browser, owner, blocked.SecretEntry.EntryURL, api.PreviewEnvScope)
	forms := secretEntryFixture{server: browser}
	g.head.Store(&movedHead)
	if got := forms.submit(entry, csrfCookie, csrf, owner, firstPreviewTestSecret); got.Code != http.StatusConflict {
		t.Fatalf("stale secret-entry page returned %d", got.Code)
	}
	if _, err := browser.store.GetAppSecretInScope(ctx, acct.ID, apps[0].ID, api.PreviewEnvScope, firstPreviewTestKeyName); !errors.Is(err, state.ErrNotFound) {
		t.Fatal("a moved PR still allowed the owner page to write")
	}
	stale := callFirstPreviewTool(t, session, "gregale_continue_first_git_preview", resume)
	if stale.Status != "review_stale" || stale.CurrentHeadSHA != movedHead {
		t.Fatalf("resume did not request review of the new head: %+v", stale)
	}
	g.head.Store(&plan.CommitSHA)
	if got := forms.submit(entry, csrfCookie, csrf, owner, firstPreviewTestSecret); got.Code != http.StatusOK ||
		!strings.Contains(got.Body.String(), "Saved") || strings.Contains(got.Body.String(), firstPreviewTestSecret) {
		t.Fatalf("secure owner entry did not complete: %d", got.Code)
	}
	ready := callFirstPreviewTool(t, session, "gregale_continue_first_git_preview", resume)
	wire, _ := json.Marshal(ready)
	if ready.Status != "review_required" || ready.OperationID != plan.OperationID || len(ready.MissingKeys) != 0 ||
		ready.DeploymentID != "" || ready.SecretEntry != nil || bytes.Contains(wire, []byte(firstPreviewTestSecret)) {
		t.Fatalf("setting the test secret did not unblock the original reviewed commit: %s", ready.Status)
	}
	return session, remote
}

func assertPreviewSecretRequestScope(t *testing.T, store *state.MemStore, acct state.Account, backend, operation string) {
	t.Helper()
	token, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateAPIKey(t.Context(), acct.ID, hash, "deploy-only fixture", []string{api.ScopeDeployWrite}); err != nil {
		t.Fatal(err)
	}
	_, err = api.NewClient(backend, token).ApplyFirstGitPreview(t.Context(), operation)
	var response *api.APIError
	if !errors.As(err, &response) || response.Problem.Status != http.StatusForbidden {
		t.Fatalf("a deploy-only credential obtained a secret-entry page: %v", err)
	}
	if apps, err := store.ListApps(t.Context(), acct.ID); err != nil || len(apps) != 0 {
		t.Fatal("missing secret-entry scope still allocated a private app")
	}
}

func firstPreviewOwnerSecretForm(t *testing.T, browser *cliAuthTestServer, session, rawURL, scope string) (api.SecretEntryResponse, string, string) {
	t.Helper()
	entryURL, err := url.Parse(rawURL)
	if err != nil || entryURL.Query().Get("secret") == "" {
		t.Fatal("the owner link is missing its browser ticket")
	}
	r := httptest.NewRequest(http.MethodGet, rawURL, nil)
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: session})
	w := httptest.NewRecorder()
	browser.ServeHTTP(w, r)
	body := w.Body.String()
	csrf := regexp.MustCompile(`name="csrf_token" value="([^"]+)"`).FindStringSubmatch(body)
	if w.Code != http.StatusOK || len(csrf) != 2 || !strings.Contains(body, scope) || !strings.Contains(body, firstPreviewTestKeyName) {
		t.Fatalf("owner link did not render the scoped form: %d", w.Code)
	}
	for _, cookie := range w.Result().Cookies() {
		if cookie.Name == middleware.CookieNameAuthenticated {
			return api.SecretEntryResponse{Ticket: entryURL.Query().Get("secret")}, cookie.Value, csrf[1]
		}
	}
	t.Fatal("the owner form lacked a CSRF cookie")
	return api.SecretEntryResponse{}, "", ""
}

func checkedFirstPreviewRuntimeEnv(t *testing.T, store *state.MemStore, acct state.Account, dep state.Deployment) []string {
	t.Helper()
	ctx := t.Context()
	preview, err := store.AppByID(ctx, dep.AppID)
	if err != nil {
		t.Fatal(err)
	}
	parent, err := store.AppBySlug(ctx, preview.PreviewOfSlug)
	if err != nil {
		t.Fatal(err)
	}
	parentSecret, err := store.GetAppSecretInScope(ctx, acct.ID, parent.ID, api.PreviewEnvScope, firstPreviewTestKeyName)
	if err != nil || parentSecret == nil {
		t.Fatal("the secure entry did not set a preview-scoped test key")
	}
	if _, err := store.GetAppSecretInScope(ctx, acct.ID, parent.ID, api.DefaultEnvScope, firstPreviewTestKeyName); !errors.Is(err, state.ErrNotFound) {
		t.Fatal("secret entry wrote into the parent's production scope")
	}
	copied, err := store.GetAppSecretInScope(ctx, acct.ID, dep.AppID, api.DefaultEnvScope, firstPreviewTestKeyName)
	if err != nil || copied == nil || !bytes.Equal(parentSecret.Ciphertext, copied.Ciphertext) {
		t.Fatal("the exact private preview did not receive the sealed test key")
	}
	env, binding, err := secretbox.OpenMultiBound(mfaIdentities(), copied.Ciphertext)
	if err != nil || binding.Check(acct.ID) != nil || env[firstPreviewTestKeyName] != firstPreviewTestSecret {
		t.Fatal("the fixture could not open the authorized preview configuration")
	}
	return []string{firstPreviewTestKeyName + "=" + env[firstPreviewTestKeyName]}
}

type firstPreviewWebhookBindings struct{ store *state.MemStore }

func (b firstPreviewWebhookBindings) GetAppBinding(context.Context, string, string) (state.GitHubBinding, error) {
	return state.GitHubBinding{}, state.ErrNotFound
}

func (b firstPreviewWebhookBindings) ListBindingsForInstallation(context.Context, int64) ([]state.GitHubBinding, error) {
	return nil, nil
}

func (b firstPreviewWebhookBindings) ForAccount(ctx context.Context, account string) (state.GitHubInstall, error) {
	return b.store.GitHubInstallForAccountInstallation(ctx, account, 77)
}

type firstPreviewSourceTree struct{ files fstest.MapFS }

func (tree firstPreviewSourceTree) FS() fs.FS    { return tree.files }
func (tree firstPreviewSourceTree) Close() error { return nil }

func (tree firstPreviewSourceTree) Fetch(context.Context, string, int64, string, string) (githubd.SourceTree, error) {
	return tree, nil
}

func completeFirstPreviewAutomation(t *testing.T, session *mcp.ClientSession, s *server, store *state.MemStore, acct state.Account,
	g *firstPreviewGitHubFixture, first state.Deployment, plan api.FirstGitPreview,
	target *atomic.Pointer[firstPreviewGatewayTarget], fixtureDir, backend string) {
	t.Helper()
	ctx := t.Context()
	enable := map[string]any{"operation_id": plan.OperationID, "enable_repository_previews": true}
	for range 2 {
		enabled := callFirstPreviewTool(t, session, "gregale_continue_first_git_preview", enable)
		if !enabled.AutomaticPreviews || !enabled.RepositoryPreviews || !enabled.Verified || enabled.DeploymentID != first.ID ||
			enabled.BaseBranch != "main" || enabled.PreviewAppLimit != 2 {
			t.Fatalf("automation did not retain the first private release: %+v", enabled)
		}
	}
	parent, err := store.AppBySlug(ctx, plan.App)
	if err != nil {
		t.Fatal(err)
	}
	workDir := t.TempDir()
	nextBody := strings.Replace(firstPreviewConfiguredFixture, "approved-fastapi", "next-fastapi", 1)
	nextBody = strings.Replace(nextBody, `@app.get("/ready")`, `@app.get("/ready", status_code=201)`, 1)
	tree := firstPreviewSourceTree{files: fstest.MapFS{
		"api/main.py": {Data: []byte(nextBody)}, "api/requirements.txt": {Data: []byte("fastapi\nuvicorn\n")},
		"api/.gregale/required-secrets.json": {Data: []byte(fmt.Sprintf("[%q]", firstPreviewTestKeyName))},
	}}
	bridge := &githubdBridge{store: store, notif: noopNotifier{}, log: s.log, spool: spoolRoot(), stagingRoot: workDir,
		previewConfiguration: s.preparePreviewConfiguration, previewVerificationAllowed: s.firstGitPreviewNativeCheckAllowed}
	bindings := firstPreviewWebhookBindings{store: store}
	webhook := &githubd.Service{
		Bindings: bindings, Installs: bindings, Log: s.log, Reconcile: reconcile.NewService(store, s.audit.inner, s.log),
		Source: tree, Enqueuer: githubd.NewApidEnqueuer(bridge, s.log), WorkDir: workDir, PullRequests: g,
	}
	if err := os.WriteFile(filepath.Join(fixtureDir, "api", "main.py"), []byte(nextBody), 0600); err != nil {
		t.Fatal(err)
	}
	firstPreviewGit(t, fixtureDir, "add", "api/main.py")
	firstPreviewGit(t, fixtureDir, "commit", "--quiet", "--no-gpg-sign", "-m", "Change the private FastAPI response")
	nextSHA := strings.TrimSpace(string(firstPreviewGit(t, fixtureDir, "rev-parse", "HEAD")))
	g.head.Store(&nextSHA)
	event := githubd.PullRequestEvent{Action: githubd.PullRequestActionSynchronize, Number: 42,
		Repository:   githubd.PushRepository{ID: 91, FullName: firstPreviewTestRepo, DefaultBranch: "main"},
		Installation: githubd.InstallationPayload{ID: 77},
		PullRequest: githubd.PullRequestPayload{State: "open", HeadSHA: nextSHA,
			Head: githubd.PullRequestHeadRef{SHA: nextSHA, Ref: "feature", Repo: githubd.PullRequestHeadRepo{FullName: firstPreviewTestRepo}},
			Base: githubd.PullRequestBaseRef{Ref: "main"}}}
	payload, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	delivery := githubd.WebhookDelivery{EventType: "pull_request", DeliveryID: uuid.NewString(), Payload: payload}
	if err := webhook.HandleWebhookDelivery(ctx, delivery); err != nil {
		t.Fatalf("could not process the next private preview: %v", err)
	}
	deploys, err := store.ListDeploymentsForApp(ctx, first.AppID, 10, 0)
	if err != nil || len(deploys) != 2 {
		t.Fatalf("expected one new preview deployment from the webhook, got %d deployments: %v", len(deploys), err)
	}
	next := deploys[0]
	if next.CommitSHA != nextSHA || next.Kind != state.DeploymentKindPreview || next.PreviewResponseContractSHA() == "" {
		t.Fatalf("webhook deployment %s has commit %s (want %s), kind %s and a pinned response contract: %t",
			next.ID, next.CommitSHA, nextSHA, next.Kind, next.PreviewResponseContractSHA() != "")
	}
	build, err := store.BuildByDeployment(ctx, next.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := webhook.HandleWebhookDelivery(ctx, delivery); err != nil {
		t.Fatalf("could not replay the webhook: %v", err)
	}
	replayed, err := store.ListDeploymentsForApp(ctx, first.AppID, 10, 0)
	if err != nil || len(replayed) != 2 || replayed[0].ID != next.ID {
		t.Fatalf("webhook replay did not retain deployment %s: %v", next.ID, err)
	}
	if same, err := store.BuildByDeployment(ctx, next.ID); err != nil || same.ID != build.ID {
		t.Fatalf("webhook replay did not retain build %s: %v", build.ID, err)
	}
	finishFirstPreviewFixtureDeployment(t, store, next.ID)
	source, _, found, err := readSourceRefArchiveFile(next.SourcePath, next.SourceRoot, []string{"main.py"}, 65536, "next FastAPI fixture", true)
	if err != nil || !found || string(source) != nextBody {
		t.Fatalf("the next preview did not stage the changed committed source: %v", err)
	}
	env := checkedFirstPreviewRuntimeEnv(t, store, acct, next)
	target.Store(&firstPreviewGatewayTarget{deployment: next, guest: serveFirstPreviewFixture(t, source, env...)})
	client := api.NewClient(backend, firstPreviewTestKey(t, store, acct))
	proof, err := client.VerifyPreview(ctx, plan.PreviewApp, api.PreviewVerificationRequest{
		ParentApp: plan.App, CommitSHA: nextSHA, DeploymentID: next.ID, Path: "/ready",
	})
	expectedStatus := http.StatusOK
	if os.Getenv("GREGALE_TEST_FASTAPI_PYTHON") != "" {
		expectedStatus = http.StatusCreated
	}
	if err != nil || !proof.Matches(plan.PreviewApp, nextSHA, next.ID) || !proof.Verified || proof.HTTPStatus != expectedStatus {
		t.Fatalf("second release did not verify: %+v %v", proof, err)
	}
	storedFirst, err := store.DeploymentByID(ctx, first.ID)
	var stages struct {
		Verification api.PreviewVerificationResponse `json:"preview_verification"`
	}
	if err != nil || json.Unmarshal(storedFirst.StageState, &stages) != nil ||
		!stages.Verification.Matches(plan.PreviewApp, first.CommitSHA, first.ID) {
		t.Fatalf("the original release lost its exact verification: %+v %v", stages.Verification, err)
	}
	fresh, _ := startFirstPreviewMCP(t, backend, firstPreviewTestKey(t, store, acct))
	got, err := fresh.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_get_preview", Arguments: map[string]any{"pull_request_url": firstPreviewTestPR}})
	if err != nil || got.IsError {
		t.Fatalf("could not recover the second preview from its PR URL: %+v %v", got, err)
	}
	wire, err := json.Marshal(got.StructuredContent)
	if err != nil || !bytes.Contains(wire, []byte(next.ID)) || !bytes.Contains(wire, []byte(nextSHA)) {
		t.Fatalf("fresh MCP client missed the current release: %s", wire)
	}
	archiveResult, err := fresh.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_open_release",
		Arguments: map[string]any{"url": stages.Verification.ReviewURL}})
	if err != nil || archiveResult.IsError {
		t.Fatalf("could not reopen the original release: %+v %v", archiveResult, err)
	}
	oldWire, err := json.Marshal(archiveResult.StructuredContent)
	if err != nil || !bytes.Contains(oldWire, []byte(first.ID)) || !bytes.Contains(oldWire, []byte(first.CommitSHA)) {
		t.Fatalf("the original review link resolved to another release: %s", oldWire)
	}
	checkFirstPreviewCommitLookup(t, fresh, first.CommitSHA, first.ID, http.StatusOK)
	checkFirstPreviewCommitLookup(t, fresh, nextSHA, next.ID, expectedStatus)
	checkSecondRepositoryPR(t, fresh, webhook, g, tree.files, target, store, acct, client, event, parent, fixtureDir, nextBody)
	push, err := json.Marshal(githubd.PushEvent{Ref: "refs/heads/main", Before: first.CommitSHA, After: nextSHA,
		Repository: event.Repository, Installation: event.Installation})
	if err != nil {
		t.Fatal(err)
	}
	if err := webhook.HandleWebhookEvent(ctx, "push", push); err != nil && !githubd.IsIgnored(err) && !githubd.IsNoBinding(err) {
		t.Fatal(err)
	}
	production, err := store.ListDeploymentsForApp(ctx, parent.ID, 10, 0)
	if err != nil || len(production) != 0 {
		t.Fatalf("base-branch push created a production deployment: %v", err)
	}
	if _, err := store.GetGithubInstallBindingForApp(ctx, parent.ID, acct.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatal("preview opt-in created a production GitHub binding")
	}
}

func checkFirstPreviewCommitLookup(t *testing.T, session *mcp.ClientSession, sha, id string, status int) {
	t.Helper()
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "gregale_open_release", Arguments: map[string]any{
		"repo": "https://github.com/" + firstPreviewTestRepo, "commit_sha": sha,
	}})
	if err != nil || result.IsError {
		t.Fatalf("could not find %s by repository and commit: %v %+v", sha, err, result)
	}
	raw, err := json.Marshal(result.StructuredContent)
	var out api.PreviewReleaseLookup
	if err != nil || json.Unmarshal(raw, &out) != nil || out.Status != api.PreviewReleaseFound ||
		out.CommitSHA != sha || out.Preview == nil || out.Preview.DeploymentID != id || out.Preview.Verification == nil ||
		!out.Preview.Verification.Matches(out.Preview.PreviewApp, sha, id) || out.Preview.Verification.HTTPStatus != status {
		t.Fatalf("expected exact verified release %s %s, got %s", sha, id, raw)
	}
}

func checkSecondRepositoryPR(t *testing.T, fresh *mcp.ClientSession, webhook *githubd.Service, g *firstPreviewGitHubFixture,
	files fstest.MapFS, target *atomic.Pointer[firstPreviewGatewayTarget], store *state.MemStore, acct state.Account,
	client *api.Client, event githubd.PullRequestEvent, parent state.App, dir, previousBody string) {
	t.Helper()
	ctx := t.Context()
	body := strings.ReplaceAll(strings.ReplaceAll(previousBody, "next-fastapi", "another-private-pr"), "status_code=201", "status_code=202")
	if err := os.WriteFile(filepath.Join(dir, "api", "main.py"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	firstPreviewGit(t, dir, "add", "api/main.py")
	firstPreviewGit(t, dir, "commit", "--quiet", "--no-gpg-sign", "-m", "Preview a second pull request")
	sha := strings.TrimSpace(string(firstPreviewGit(t, dir, "rev-parse", "HEAD")))
	files["api/main.py"] = &fstest.MapFile{Data: firstPreviewGit(t, dir, "show", sha+":api/main.py")}
	g.head.Store(&sha)
	event.Action, event.Number = githubd.PullRequestActionOpened, 43
	event.PullRequest.HeadSHA, event.PullRequest.Head.SHA, event.PullRequest.Head.Ref = sha, sha, "second-feature"
	slug, err := api.PRPreviewSlug(parent.Slug, event.Number)
	if err != nil {
		t.Fatal(err)
	}
	deliver := func(ev githubd.PullRequestEvent, id string) error {
		raw, err := json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		return webhook.HandleWebhookDelivery(ctx, githubd.WebhookDelivery{EventType: "pull_request", DeliveryID: id, Payload: raw})
	}

	staleBase := event
	staleBase.PullRequest.Base.Ref = "other-branch"
	if err := deliver(staleBase, uuid.NewString()); err != nil && !githubd.IsIgnored(err) && !githubd.IsNoBinding(err) {
		t.Fatal(err)
	}
	if _, err := store.AppBySlug(ctx, slug); !errors.Is(err, state.ErrNotFound) {
		t.Fatal("an unapproved base branch provisioned a preview")
	}

	id := uuid.NewString()
	for range 2 {
		if err := deliver(event, id); err != nil {
			t.Fatal(err)
		}
	}
	app, err := store.AppBySlug(ctx, slug)
	if err != nil || app.PreviewPrNumber != 43 || app.PreviewOfSlug != parent.Slug || app.Visibility != api.AppVisibilityInternal {
		t.Fatalf("the new PR did not get its own private preview: %+v %v", app, err)
	}
	deploys, err := store.ListDeploymentsForApp(ctx, app.ID, 10, 0)
	if err != nil || len(deploys) != 1 || deploys[0].CommitSHA != sha || deploys[0].PreviewResponseContractSHA() == "" {
		t.Fatalf("the second pull request did not queue exactly one release with the approved check: %+v %v", deploys, err)
	}
	dep := deploys[0]
	finishFirstPreviewFixtureDeployment(t, store, dep.ID)
	source, _, found, err := readSourceRefArchiveFile(dep.SourcePath, dep.SourceRoot, []string{"main.py"}, 65536, "second PR FastAPI fixture", true)
	if err != nil || !found || string(source) != body {
		t.Fatalf("the preview staged the wrong commit: %v", err)
	}
	env := checkedFirstPreviewRuntimeEnv(t, store, acct, dep)
	target.Store(&firstPreviewGatewayTarget{deployment: dep, guest: serveFirstPreviewFixture(t, source, env...)})
	proof, err := client.VerifyPreview(ctx, slug, api.PreviewVerificationRequest{
		ParentApp: parent.Slug, CommitSHA: sha, DeploymentID: dep.ID, Path: "/ready",
	})
	expected := http.StatusOK
	if os.Getenv("GREGALE_TEST_FASTAPI_PYTHON") != "" {
		expected = http.StatusAccepted
	}
	if err != nil || !proof.Verified || !proof.Matches(slug, sha, dep.ID) || proof.HTTPStatus != expected {
		t.Fatalf("the second PR did not verify its exact FastAPI release: %+v %v", proof, err)
	}
	checkFirstPreviewCommitLookup(t, fresh, sha, dep.ID, expected)
}

// assertFirstGitUnfinished checks GET /v1/unfinished lists exactly the given
// first Git operations with their next actions, and that a release the
// preview covers is not listed twice (ADR-20261219224215).
func assertFirstGitUnfinished(t *testing.T, client *api.Client, want map[string]string, deployment string) {
	t.Helper()
	out, err := client.ListUnfinished(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, item := range out.Items {
		switch item.Kind {
		case api.UnfinishedKindFirstGitPreview:
			got[item.OperationID] = item.Next.Action
			if want[item.OperationID] == api.UnfinishedActionVerify && item.DeploymentID != deployment {
				t.Fatalf("unfinished preview names deployment %q, want %q", item.DeploymentID, deployment)
			}
		case api.UnfinishedKindRelease:
			if item.DeploymentID == deployment {
				t.Fatal("the preview's release was listed twice")
			}
		}
	}
	if len(got) != len(want) {
		t.Fatalf("unfinished previews = %v, want %v", got, want)
	}
	for op, action := range want {
		if got[op] != action {
			t.Fatalf("unfinished previews = %v, want %v", got, want)
		}
	}
}
