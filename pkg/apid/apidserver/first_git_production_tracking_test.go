//go:build !no_pg

package apidserver

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidsource"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/reconcile"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/state"
)

type firstGitTrackingGitHub struct{ firstPreviewGitHubFixture }

func (g *firstGitTrackingGitHub) GetInstallationRepository(_ context.Context, _ string, installation int64, repo string) (githubdgrpc.InstallationRepository, bool, error) {
	return githubdgrpc.InstallationRepository{ID: 91, OwnerID: 19, FullName: firstPreviewTestRepo}, installation == 77 && repo == firstPreviewTestRepo, nil
}

type firstGitTrackingWebhookStore struct{ store *state.PgStore }

func (s firstGitTrackingWebhookStore) GetAppBinding(ctx context.Context, repo, branch string) (state.GitHubBinding, error) {
	return s.store.GithubInstallBindingForRepoBranchInstallation(ctx, repo, branch, 77)
}
func (s firstGitTrackingWebhookStore) ListForAccount(ctx context.Context, account string) (map[string]state.GitHubBinding, error) {
	return s.store.ListGithubInstallBindingsForAccount(ctx, account)
}
func (s firstGitTrackingWebhookStore) ForAccount(ctx context.Context, account string) (state.GitHubInstall, error) {
	return s.store.GitHubInstallForAccountInstallation(ctx, account, 77)
}

type firstGitTrackingTree struct{ source fs.FS }

func (t firstGitTrackingTree) FS() fs.FS { return t.source }

func (firstGitTrackingTree) Close() error { return nil }

type firstGitTrackingSources map[string][]byte

func (sources firstGitTrackingSources) Fetch(_ context.Context, _ string, _ int64, _ string, sha string) (githubd.SourceTree, error) {
	source, ok := sources[sha]
	if !ok {
		return nil, fmt.Errorf("unreviewed fixture commit %s", sha)
	}
	return firstGitTrackingTree{fstest.MapFS{
		"api/main.py":          {Data: source},
		"api/requirements.txt": {Data: []byte("fastapi\nuvicorn\n")},
	}}, nil
}

type firstGitTrackingEnqueue func(context.Context, githubd.BuildSpec) (state.Build, error)

func (f firstGitTrackingEnqueue) Enqueue(ctx context.Context, spec githubd.BuildSpec) (state.Build, error) {
	return f(ctx, spec)
}

func TestFirstGitProductionTrackingFastAPI(t *testing.T) {
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	pool := pgtest.OpenMigrated(t)
	must(db.MigrateUp(ctx, pool))
	store := state.NewPgStore(pool)
	created, err := store.CreateAccountWithPersonalOrg(ctx, state.CreateAccountWithPersonalOrgParams{
		Email: "first-production-tracking@example.test", Plan: api.PlanPro,
	})
	must(err)
	acct := created.Account
	must(store.MarkAccountEmailVerified(ctx, acct.ID))
	must(store.UpsertGitHubInstall(ctx, state.GitHubInstall{AccountID: acct.ID, InstallationID: 77,
		DefaultBranch: "main", SealedToken: []byte("fixture"), AuditGithubLogin: "fixture", TokenExpiresAt: time.Now().Add(time.Hour)}))

	shaA, _, dir := firstPreviewFixtureArchive(t, false)
	sourceB := []byte(strings.ReplaceAll(firstPreviewFixture, "approved-fastapi", "tracked-fastapi"))
	must(os.WriteFile(filepath.Join(dir, "api", "main.py"), sourceB, 0600))
	firstPreviewGit(t, dir, "commit", "-qam", "Second release")
	shaB := strings.TrimSpace(string(firstPreviewGit(t, dir, "rev-parse", "HEAD")))
	sourceC := []byte("def broken(\n")
	must(os.WriteFile(filepath.Join(dir, "api", "main.py"), sourceC, 0600))
	firstPreviewGit(t, dir, "commit", "-qam", "Failing release")
	shaC := strings.TrimSpace(string(firstPreviewGit(t, dir, "rev-parse", "HEAD")))

	fixture := &firstGitTrackingGitHub{}
	fixture.reposByInstall = map[int64][]Repo{77: {{ID: 91, FullName: firstPreviewTestRepo, DefaultBranch: "main", Private: true}}}
	fixture.head.Store(&shaA)
	key := hostHMACKey
	hostHMACKey = func() []byte { return []byte("first-production-tracking-test-only") }
	t.Cleanup(func() { hostHMACKey = key })
	expiration := time.Now().Add(-api.FirstGitPreviewReceiptTTL - time.Minute)
	plan := firstGitPreviewPlan{AccountID: acct.ID, AttemptID: strings.Repeat("b", 32), Repo: firstPreviewTestRepo, RepoID: 91, InstallID: 77,
		Base: "main", Receipt: api.FirstGitPreview{App: "continuous-fastapi", CommitSHA: shaA, SourceRoot: "api", CheckPath: "/ready", ReviewExpires: &expiration}}
	plan.Receipt.PreviewApp = api.RepositoryPreviewSlugPrefix + strings.Repeat("a", 20)
	op := plan.sign(hostHMACKeyBytes())
	app, err := store.CreateAppIfUnderQuota(ctx, state.App{ID: plan.parentID().String(), AccountID: acct.ID, Slug: plan.Receipt.App,
		Type: state.AppTypeApp, Status: state.AppActive, RootDir: "api", RAMMB: 128, Visibility: api.AppVisibilityInternal}, api.MustLimitsFor(acct.Plan))
	must(err)

	previewApp := previewAppFromParent(app, plan.Receipt.PreviewApp, 0, time.Now().Add(time.Hour))
	previewApp.ID = plan.previewID().String()
	previewApp.PreviewPrivate = true
	previewApp, err = store.CreateAppIfUnderQuota(ctx, previewApp, api.MustLimitsFor(acct.Plan))
	must(err)
	preview, err := store.CreateDeployment(state.ContextWithDeploymentSubmission(ctx, plan.AttemptID), state.Deployment{
		AppID: previewApp.ID, Kind: state.DeploymentKindPreview, Scope: api.DefaultEnvScope, CommitSHA: shaA, Status: state.DeployPending,
	})
	must(err)
	stage, err := json.Marshal(state.StageState{FirstGitProductionPreviewID: preview.ID})
	must(err)
	a, err := store.CreateDeployment(state.ContextWithDeploymentSubmission(ctx, plan.AttemptID), state.Deployment{
		AppID: app.ID, Kind: state.DeploymentKindGitHub, Scope: api.DefaultEnvScope, CommitSHA: shaA, Status: state.DeployPending,
		TrafficPercentExplicit: true, StageState: stage,
	})
	must(err)
	ready := func(id string) {
		must(store.SetDeploymentRootfs(ctx, id, "/test/"+id, "fixture/"+id, 4096))
		must(store.MarkDeploymentLive(ctx, id))
		beginPushFixtureReadiness(t, ctx, store, id)
		_, err := store.CloseDeploymentStage(ctx, id, state.StageReadiness, time.Now())
		must(err)
	}
	ready(preview.ID)
	ready(a.ID)

	var guests sync.Map
	guestA := serveFirstPreviewFixture(t, []byte(firstPreviewFixture))
	guests.Store(a.ID, guestA)
	response, err := http.Get(guestA + "/ready")
	must(err)
	_ = response.Body.Close()
	must(store.RecordRepositoryPreviewVerification(ctx, acct.ID, app.ID, previewApp.ID, api.PreviewVerificationResponse{
		RootSlug: previewApp.Slug, DeploymentID: preview.ID, CommitSHA: shaA, CheckedPath: "/ready",
		CheckedAt: time.Now().UTC(), HTTPStatus: response.StatusCode, Verified: response.StatusCode == http.StatusOK,
	}))
	_, err = store.RecordFirstGitProductionVerification(ctx, acct.ID, app.ID, preview.ID, api.PreviewVerificationResponse{
		RootSlug: app.Slug, DeploymentID: a.ID, CommitSHA: shaA, CheckedPath: "/ready",
		CheckedAt: time.Now().UTC(), HTTPStatus: response.StatusCode, Verified: response.StatusCode == http.StatusOK,
	})
	must(err)

	logger := slog.New(slog.DiscardHandler)
	s := newServerWithDeps(store, logger, "gregale.dev", noopNotifier{}, "", noopMailer{}, fixture, nil, nil, time.Minute, "")
	domain := strings.Trim(hostidentity.Configured().Apps, ".")
	host := app.Slug + "." + domain
	var productionRequests atomic.Int64
	var noAttestation atomic.Bool
	gateway := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		productionRequests.Add(1)
		serving, readErr := s.soleProductionDeployment(r.Context(), app.ID)
		guest, found := guests.Load(serving)
		if readErr != nil || !found || r.Host != host || r.Header.Get("Authorization") != "" || r.URL.Path != "/ready" {
			t.Error("unexpected canonical production request", readErr)
			http.Error(w, "route unavailable", http.StatusBadGateway)
			return
		}
		req, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, guest.(string)+r.URL.Path, nil)
		upstream, readErr := http.DefaultClient.Do(req)
		if readErr != nil {
			t.Error(readErr)
			http.Error(w, "fixture unavailable", http.StatusBadGateway)
			return
		}
		defer func() { _ = upstream.Body.Close() }()
		token := r.Header.Get(routeprobe.ServingTokenHeader)
		w.Header().Set(api.DeploymentIDHeader, serving)
		if !noAttestation.Load() {
			w.Header().Set(apihostingreceipt.ServedResponseHeader, apihostingreceipt.CandidateResponseProof(serving, token))
		}
		w.WriteHeader(upstream.StatusCode)
		_, _ = io.Copy(w, upstream.Body)
	}))
	t.Cleanup(gateway.Close)
	httpClient := gateway.Client()
	httpClient.Transport = firstPreviewServingTransport{base: httpClient.Transport, gateway: gateway.URL}
	s.servingPromotionProbe = (routeprobe.Client{AppsDomain: domain, HTTP: httpClient}).ProbeServing
	backend := httptest.NewServer(s.handler())
	t.Cleanup(backend.Close)
	newKey := func(scopes ...string) string {
		token, hash, err := api.GenerateAPIKey()
		must(err)
		_, err = store.CreateAPIKey(ctx, acct.ID, hash, "tracking fixture", scopes)
		must(err)
		return token
	}
	unprivileged := newKey(api.ScopeAgent, api.ScopeAppsRead, api.ScopeDeployWrite)
	token := newKey(api.ScopeAgent, api.ScopeAppsRead, api.ScopeDeployWrite, api.ScopeGithubManage)
	client := api.NewClient(backend.URL, token)
	review, err := client.ContinueFirstGitProductionActivation(ctx, op)
	must(err)
	if review.Activation == nil || review.Activation.ReviewToken == "" {
		t.Fatalf("missing activation review: %+v", review)
	}
	_, err = client.ActivateFirstGitProduction(ctx, op, review.Activation.ReviewToken)
	must(err)
	activated, err := client.ContinueFirstGitProductionActivation(ctx, op)
	must(err)
	if !activated.Verified || activated.DeploymentID != a.ID {
		t.Fatalf("first FastAPI release didn't activate: %+v", activated)
	}
	privateAfterActivation, err := store.AppByID(ctx, previewApp.ID)
	must(err)
	if !privateAfterActivation.PreviewPrivate || privateAfterActivation.Visibility != api.AppVisibilityInternal {
		t.Fatalf("production activation changed preview visibility to %s", privateAfterActivation.Visibility)
	}
	if _, err := api.NewClient(backend.URL, unprivileged).FirstGitProductionTracking(ctx, api.FirstGitTrackingRequest{OperationID: op}); err == nil {
		t.Fatal("deploy scope alone managed the GitHub binding")
	}

	session, remote := startFirstPreviewMCP(t, backend.URL, token)
	track := func(client *mcp.ClientSession, fields map[string]any) api.FirstGitProductionTracking {
		t.Helper()
		fields["operation_id"] = op
		call, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_track_first_git_production", Arguments: fields})
		must(err)
		if call.IsError {
			t.Fatalf("tracking call failed: %+v", call.Content)
		}
		raw, err := json.Marshal(call.StructuredContent)
		must(err)
		var out api.FirstGitProductionTracking
		must(json.Unmarshal(raw, &out))
		return out
	}
	trackingReview := track(session, map[string]any{})
	if trackingReview.Status != "review_required" || trackingReview.ActivationDeploymentID != a.ID ||
		trackingReview.HeadSHA != shaA || trackingReview.Branch != "main" || trackingReview.ReviewToken == "" {
		t.Fatalf("review didn't pin source and activation: %+v", trackingReview)
	}
	fixture.head.Store(&shaB)
	if _, err := client.FirstGitProductionTracking(ctx, api.FirstGitTrackingRequest{OperationID: op, ReviewToken: trackingReview.ReviewToken}); err == nil {
		t.Fatal("a branch tip change accepted the stale review")
	}
	fixture.head.Store(&shaA)

	inbox := githubd.NewPGWebhookDeliveryStore(pool)
	secret := []byte("tracking-fixture-webhook-secret")
	handler := (&githubd.Server{Log: logger, WebhookSecret: secret, Deliveries: inbox}).WebhookLoopbackHandler()
	deliver := func(id, before, after, status string) {
		t.Helper()
		body := fmt.Sprintf(`{"ref":"refs/heads/main","before":%q,"after":%q,"repository":{"id":91,"full_name":%q},"installation":{"id":77}}`, before, after, firstPreviewTestRepo)
		mac := hmac.New(sha256.New, secret)
		_, _ = io.WriteString(mac, body)
		req := httptest.NewRequest(http.MethodPost, "/webhooks/github", strings.NewReader(body))
		req.Header.Set("X-GitHub-Delivery", id)
		req.Header.Set("X-GitHub-Event", "push")
		req.Header.Set("X-Hub-Signature-256", fmt.Sprintf("sha256=%x", mac.Sum(nil)))
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != http.StatusAccepted || w.Body.String() != fmt.Sprintf(`{"status":%q}`, status) {
			t.Fatalf("delivery %s: %d %s", id, w.Code, w.Body)
		}
	}
	deliver("before-approval", shaA, shaA, "accepted")
	enabled := track(session, map[string]any{"apply": true, "review_token": trackingReview.ReviewToken})
	if enabled.Status != "tracking" || !state.IsFirstGitTrackingBinding(enabled.BindingID) || enabled.EnabledAt == nil {
		t.Fatalf("tracking didn't return a saved native binding: %+v", enabled)
	}
	// The owner can approve private previews after production is public and
	// tracking the same repository with its production-only binding.
	previewApproval := plan
	reviewExpires := time.Now().Add(api.FirstGitPreviewReviewTTL)
	previewApproval.Receipt.ReviewExpires = &reviewExpires
	approved, err := client.EnableFirstGitRepositoryPreviews(ctx, previewApproval.sign(hostHMACKeyBytes()))
	must(err)
	if !approved.RepositoryPreviews || !approved.Verified || approved.DeploymentID != preview.ID {
		t.Fatalf("preview approval after production tracking lost the verified private release: %+v", approved)
	}
	enrolled, err := store.FirstGitPreviewRepositories(ctx, 77, firstPreviewTestRepo)
	if err != nil || len(enrolled) != 1 || enrolled[0].ParentID != app.ID {
		t.Fatalf("approved private previews are unavailable: %v %+v", err, enrolled)
	}
	_ = session.Close()
	remote.Close()
	fresh, _ := startFirstPreviewMCP(t, backend.URL, token)
	if same := track(fresh, map[string]any{}); same.BindingID != enabled.BindingID || same.EnabledAt == nil || !same.EnabledAt.Equal(*enabled.EnabledAt) {
		t.Fatal("a fresh MCP session did not recover the original approval")
	}

	webhookStore := firstGitTrackingWebhookStore{store: store}
	worker := githubd.NewService(logger)
	worker.Bindings, worker.Installs = webhookStore, webhookStore
	worker.WorkDir = t.TempDir()
	worker.Reconcile = reconcile.NewService(store, nil, logger)
	worker.PullRequests = fixture
	worker.Source = firstGitTrackingSources{shaA: []byte(firstPreviewFixture), shaB: sourceB, shaC: sourceC}
	builds := map[string]state.Build{}
	worker.Enqueuer = firstGitTrackingEnqueue(func(ctx context.Context, spec githubd.BuildSpec) (state.Build, error) {
		kind := state.DeploymentKindGitHub
		if spec.PRNumber != 0 {
			kind = state.DeploymentKindPreview
			if !spec.App.PreviewPrivate || spec.App.Visibility != api.AppVisibilityInternal {
				t.Fatalf("approved PR preview inherited public visibility: %s", spec.App.Visibility)
			}
		}
		accepted, err := apidsource.Enqueue(ctx, store, noopNotifier{}, apidsource.EnqueueParams{
			AppID: spec.App.ID, Kind: kind, PRNumber: int(spec.PRNumber), SourcePath: spec.SourcePath, SourceRoot: spec.App.RootDir,
			SourceBytes: spec.SourceBytes, SourceURL: spec.SourceURL, CommitSHA: spec.CommitSHA, DeliveryID: spec.DeliveryID,
			GitHubSourceRef: spec.GitHubSourceRef, GitHubInstallationID: spec.GitHubInstallationID,
			Scope: spec.Scope, Source: "github", Log: logger, LogSpool: t.TempDir(),
		})
		if err != nil {
			return state.Build{}, err
		}
		b, err := store.BuildByDeployment(ctx, accepted.DeploymentID)
		builds[spec.CommitSHA] = b
		return b, err
	})
	past, err := inbox.Claim(ctx)
	must(err)
	if err := worker.HandleWebhookDelivery(ctx, past); err != nil && !githubd.IsNoBinding(err) {
		t.Fatalf("backlogged push failed unexpectedly: %v", err)
	}
	must(inbox.Complete(ctx, past.DeliveryID))
	if len(builds) != 0 {
		t.Fatal("tracking accepted a webhook received before approval")
	}
	process := func(id, before, after string, replay bool) state.Build {
		t.Helper()
		fixture.head.Store(&after)
		deliver(id, before, after, "accepted")
		deliver(id, before, after, "duplicate")
		delivery, err := inbox.Claim(ctx)
		must(err)
		must(worker.HandleWebhookDelivery(ctx, delivery))
		build := builds[after]
		if build.DeploymentID == "" {
			t.Fatalf("native push did not enqueue %s", after)
		}
		if replay {
			must(worker.HandleWebhookDelivery(ctx, delivery))
			if builds[after].ID != build.ID || builds[after].DeploymentID != build.DeploymentID {
				t.Fatal("webhook processing retry created another release")
			}
		}
		must(inbox.RecordDeliveryTarget(ctx, id, acct.ID, true, ""))
		must(inbox.Complete(ctx, id))
		return build
	}
	b := process("tracked-b", shaA, shaB, true)
	var count int
	must(pool.QueryRow(ctx, "select count(*) from deployments where app_id = $1 and commit_sha = $2", app.ID, shaB).Scan(&count))
	if count != 1 {
		t.Fatalf("expected one deployment after replaying B, got %d", count)
	}
	guestB := serveFirstPreviewFixture(t, firstPreviewGit(t, dir, "show", shaB+":api/main.py"))
	guests.Store(b.DeploymentID, guestB)
	_, err = store.ClaimQueuedBuild(ctx, b.ID)
	must(err)
	must(store.UpdateBuildStatus(ctx, b.ID, state.BuildSucceeded, "", false, true))
	ready(b.DeploymentID)
	expiredPlan := plan
	expiredAt := time.Now().Add(-25 * time.Hour)
	expiredPlan.Receipt.ReviewExpires = &expiredAt
	op = expiredPlan.sign(hostHMACKeyBytes())
	_ = fresh.Close()
	fresh, _ = startFirstPreviewMCP(t, backend.URL, token)
	followed := track(fresh, map[string]any{"commit_sha": shaB})
	if followed.Release == nil || followed.Release.DeploymentID != b.DeploymentID || followed.PublicProof == nil ||
		!followed.PublicProof.VerifiesExpectedDeployment() || followed.PublicProof.ObservedDeploymentID != b.DeploymentID ||
		followed.PublicProof.HTTPStatus != http.StatusOK || followed.PublicProof.URL != "https://"+host+"/ready" {
		t.Fatalf("fresh MCP client could not prove B's exact public response: %+v", followed)
	}
	readToken := newKey(api.ScopeAgent, api.ScopeAppsRead)
	reader, _ := startFirstPreviewMCP(t, backend.URL, readToken)
	verifyToken := newKey(api.ScopeAgent, api.ScopeAppsRead, api.ScopeDeployWrite)
	verifier, _ := startFirstPreviewMCP(t, backend.URL, verifyToken)
	readRelease := func(session *mcp.ClientSession, name, sha, deployment string) api.GitHubPushRelease {
		t.Helper()
		args := map[string]any{"app": app.Slug, "commit_sha": sha}
		if deployment != "" {
			args["deployment_id"] = deployment
		}
		call, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		must(err)
		if call.IsError {
			t.Fatalf("%s failed: %+v", name, call.Content)
		}
		raw, err := json.Marshal(call.StructuredContent)
		must(err)
		var release api.GitHubPushRelease
		must(json.Unmarshal(raw, &release))
		return release
	}
	const readTool, verifyTool = "gregale_get_github_push_release", "gregale_verify_github_push_release"
	requests := productionRequests.Load()
	plain := readRelease(reader, readTool, shaB, "")
	if plain.DeploymentID != b.DeploymentID || !plain.ProductionCheckAvailable || plain.ProductionProof != nil ||
		plain.CurrentProduction == nil || plain.CurrentProduction.CommitSHA != shaB || productionRequests.Load() != requests {
		t.Fatalf("ordinary push read should identify production without probing it: %+v", plain)
	}
	if _, err := api.NewClient(backend.URL, readToken).VerifyGitHubPushRelease(ctx, app.Slug, shaB, "main", a.ID, api.GitHubPushRunSelection{}); err == nil ||
		productionRequests.Load() != requests {
		t.Fatal("a mismatched deployment was accepted for verification")
	}
	noAttestation.Store(true)
	unattributed := readRelease(verifier, verifyTool, shaB, b.DeploymentID)
	noAttestation.Store(false)
	if unattributed.ProductionProof == nil || unattributed.ProductionProof.Status != api.PromotionServingPending ||
		unattributed.ProductionProof.HTTPStatus != http.StatusOK || unattributed.ProductionResponseVerified() {
		t.Fatalf("unattributed HTTP 200 must remain pending: %+v", unattributed.ProductionProof)
	}
	c := process("tracked-c", shaB, shaC, false)
	if python := os.Getenv("GREGALE_TEST_FASTAPI_PYTHON"); python != "" {
		parse := exec.CommandContext(ctx, python, "-c", "import ast, sys; ast.parse(sys.stdin.read())")
		parse.Stdin = strings.NewReader(string(sourceC))
		if output, err := parse.CombinedOutput(); err == nil || !strings.Contains(string(output), "SyntaxError") {
			t.Fatalf("fixture C did not fail its real Python source check: %v %s", err, output)
		}
	}
	_, err = store.ClaimQueuedBuild(ctx, c.ID)
	must(err)
	must(store.UpdateBuildStatus(ctx, c.ID, state.BuildFailed, state.FailureUserError, false, true))
	_, err = store.SetDeploymentFailed(ctx, c.DeploymentID, api.CodeDeployFailed, "Python syntax error")
	must(err)
	failed := track(fresh, map[string]any{"commit_sha": shaC})
	if failed.Release == nil || failed.Release.Status != "failed" || failed.PublicProof != nil {
		t.Fatalf("failed C didn't report its exact build: %+v", failed)
	}
	requests = productionRequests.Load()
	failedPush := readRelease(reader, readTool, shaC, "")
	if failedPush.DeploymentID != c.DeploymentID || failedPush.Status != "failed" || failedPush.CurrentProduction == nil ||
		failedPush.CurrentProduction.DeploymentID != b.DeploymentID || failedPush.CurrentProduction.CommitSHA != shaB ||
		failedPush.ProductionProof != nil || failedPush.ProductionCheckAvailable || productionRequests.Load() != requests {
		t.Fatalf("failed push should identify B as still serving: %+v", failedPush)
	}
	_ = verifier.Close()
	verifier, _ = startFirstPreviewMCP(t, backend.URL, verifyToken)
	verified := readRelease(verifier, verifyTool, shaB, b.DeploymentID)
	if !verified.ProductionResponseVerified() || verified.ProductionProof.ObservedDeploymentID != b.DeploymentID ||
		verified.ProductionProof.HTTPStatus != http.StatusOK || verified.ProductionProof.URL != "https://"+host+"/ready" {
		t.Fatalf("fresh MCP client could not verify B with deploy access alone: %+v", verified)
	}
	after := track(fresh, map[string]any{"commit_sha": shaB, "deployment_id": b.DeploymentID})
	if after.PublicProof == nil || !after.PublicProof.VerifiesExpectedDeployment() || after.PublicProof.ObservedDeploymentID != b.DeploymentID ||
		after.PublicProof.HTTPStatus != http.StatusOK {
		t.Fatalf("B stopped answering after the failed build: %+v", after)
	}
	t.Logf("Fresh hosted MCP verified that production returned HTTP %d from exact tracked deployment %s after the next build failed.",
		after.PublicProof.HTTPStatus, b.DeploymentID)

	fixture.head.Store(&shaB)
	event := githubd.PullRequestEvent{
		Action: githubd.PullRequestActionSynchronize, Number: 42,
		Repository:   githubd.PushRepository{ID: 91, FullName: firstPreviewTestRepo, DefaultBranch: "main"},
		Installation: githubd.InstallationPayload{ID: 77},
		PullRequest: githubd.PullRequestPayload{State: "open", HeadSHA: shaB,
			Head: githubd.PullRequestHeadRef{SHA: shaB, Ref: "feature", Repo: githubd.PullRequestHeadRepo{FullName: firstPreviewTestRepo}},
			Base: githubd.PullRequestBaseRef{Ref: "main"}},
	}
	payload, err := json.Marshal(event)
	must(err)
	must(worker.HandleWebhookDelivery(ctx, githubd.WebhookDelivery{EventType: "pull_request", DeliveryID: uuid.NewString(), Payload: payload}))
	private, err := store.AppBySlug(ctx, "pr-42-"+app.Slug)
	must(err)
	if private.Visibility != api.AppVisibilityInternal || private.PreviewOfSlug != app.Slug {
		t.Fatalf("expected a private preview for the public production parent, got %s %s", private.Visibility, private.PreviewOfSlug)
	}
	previews, err := store.ListDeploymentsForApp(ctx, private.ID, 10, 0)
	must(err)
	if len(previews) != 1 || previews[0].CommitSHA != shaB || previews[0].Kind != state.DeploymentKindPreview {
		t.Fatalf("post-activation PR did not create the exact private release: %+v", previews)
	}
}
