//go:build !no_pg

package apidserver

import (
	"bytes"
	"context"
	"crypto/rand"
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
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
	"github.com/onebox-faas/faas/pkg/reconcile"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/session"
	"github.com/onebox-faas/faas/pkg/state"
)

type previewProductionGitHub struct {
	stubGithubdClient
	pr                atomic.Pointer[githubdgrpc.CIPullRequest]
	draftFile         atomic.Pointer[string]
	failDraftReadOnce atomic.Bool
	comparisonDraft   bool
}

func (g *previewProductionGitHub) MintInstallationToken(_ context.Context, _ string, installation int64) (string, time.Time, error) {
	if !g.comparisonDraft || installation != 77 {
		return "", time.Time{}, errors.New("unexpected fixture installation")
	}
	return "comparison-fixture", time.Now().Add(time.Minute), nil
}

func (g *previewProductionGitHub) GetCIPullRequest(_ context.Context, _ string, installation int64, repo string, number int64) (githubdgrpc.CIPullRequest, error) {
	if installation != 77 || repo != "octo/fastapi" {
		return githubdgrpc.CIPullRequest{}, fmt.Errorf("unexpected GitHub pull request lookup")
	}
	if record := g.draftFile.Load(); number == 43 && record != nil {
		if g.failDraftReadOnce.Swap(false) {
			return githubdgrpc.CIPullRequest{}, errors.New("draft lookup interrupted")
		}
		return readFixtureDraft(*record)
	}
	if number != 42 {
		return githubdgrpc.CIPullRequest{}, fmt.Errorf("unexpected GitHub pull request lookup")
	}
	if pr := g.pr.Load(); pr != nil {
		return *pr, nil
	}
	return githubdgrpc.CIPullRequest{}, errors.New("GitHub fixture is unavailable")
}

func readFixtureDraft(path string) (githubdgrpc.CIPullRequest, error) {
	type ref struct {
		Ref  string `json:"ref"`
		SHA  string `json:"sha"`
		Repo struct {
			ID       int64  `json:"id"`
			FullName string `json:"full_name"`
		} `json:"repo"`
	}
	var draft struct {
		Number int64  `json:"number"`
		State  string `json:"state"`
		Draft  bool   `json:"draft"`
		Head   ref    `json:"head"`
		Base   ref    `json:"base"`
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return githubdgrpc.CIPullRequest{}, err
	}
	if err := json.Unmarshal(raw, &draft); err != nil {
		return githubdgrpc.CIPullRequest{}, err
	}
	return githubdgrpc.CIPullRequest{Number: draft.Number, State: draft.State, Draft: draft.Draft, HeadSHA: draft.Head.SHA,
		BaseBranch: draft.Base.Ref, BaseSHA: draft.Base.SHA, HeadRepositoryID: draft.Head.Repo.ID,
		HeadRepository: draft.Head.Repo.FullName, BaseRepositoryID: draft.Base.Repo.ID, BaseRepository: draft.Base.Repo.FullName}, nil
}

type previewProductionWebhookBindings struct {
	PgStore *state.PgStore
	install state.GitHubInstall
}

func (b previewProductionWebhookBindings) GetAppBinding(ctx context.Context, repo, branch string) (state.GitHubBinding, error) {
	return b.PgStore.GithubInstallBindingForRepoBranchInstallation(ctx, repo, branch, b.install.InstallationID)
}

func (b previewProductionWebhookBindings) ForAccount(_ context.Context, account string) (state.GitHubInstall, error) {
	if account != b.install.AccountID {
		return state.GitHubInstall{}, state.ErrNotFound
	}
	return b.install, nil
}

func TestPreviewProductionHandoffFastAPI(t *testing.T) {
	for _, scenario := range []struct {
		name       string
		cli, stale bool
	}{
		{"hosted_mcp", false, false},
		{"cli", true, false},
		{"hosted_mcp_stale", false, true},
		{"cli_stale", true, true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			testPreviewProductionHandoffFastAPI(t, scenario.cli, scenario.stale, previewPromotion)
		})
	}
	t.Run("attributed_failure", func(t *testing.T) {
		testPreviewProductionHandoffFastAPI(t, false, false, previewPromotionFailure)
	})
	t.Run("wait_superseded", func(t *testing.T) {
		testPreviewProductionHandoffFastAPI(t, false, false, previewPromotionWaitSuperseded)
	})
}

type previewProductionOperation int

const (
	previewPromotion previewProductionOperation = iota
	previewRollback
	previewDiagnosis
	previewRepair
	previewSubmitFix
	previewVerifyFix
	previewRegressionIncident
	previewRegressionRollback
	previewRegressionRepair
	previewRegressionSubmitFix
	previewRegressionVerifyFix
	previewRegressionVerifyFixSuperseded
	previewPromotionFailure
	previewPromotionWaitSuperseded
	previewProductionRegressionBoundary
	previewProductionLastPassingRollback
	previewProductionFirstFailingRepair
	previewProductionCheckReplay
	previewProductionReplayComparison
	previewProductionReplayComparisonRollback
	previewProductionReplayComparisonCanary
	previewProductionReplayComparisonCheck
	previewProductionReplayComparisonAbort
	previewProductionReplayComparisonHealth
	previewProductionReplayComparisonAdvance
	previewProductionReplayComparisonBrowserApproval
	previewProductionReplayActiveRollout
	previewProductionReplayRolloutOutcome
	previewProductionReplayFailedRolloutOutcome
	previewProductionReplayRolloutInvestigation
)

func testPreviewProductionHandoffFastAPI(t *testing.T, useCLI, stale bool, operation previewProductionOperation) {
	rollback := operation == previewRollback
	incidentVerifyFix := operation == previewRegressionVerifyFix || operation == previewRegressionVerifyFixSuperseded
	incidentSubmitFix := operation == previewRegressionSubmitFix || incidentVerifyFix
	incidentRepair := operation == previewRegressionRepair || incidentSubmitFix
	incidentRollback := operation == previewRegressionRollback || incidentRepair
	firstFailingRepair := operation == previewProductionFirstFailingRepair
	lastPassingRollback := operation == previewProductionLastPassingRollback || firstFailingRepair
	comparisonRollback := operation == previewProductionReplayComparisonRollback
	comparisonCheck := operation == previewProductionReplayComparisonCheck
	comparisonAbort := operation == previewProductionReplayComparisonAbort
	comparisonHealth := operation == previewProductionReplayComparisonHealth
	comparisonBrowser := operation == previewProductionReplayComparisonBrowserApproval
	comparisonAdvance := operation == previewProductionReplayComparisonAdvance || comparisonBrowser
	activeRollout := operation == previewProductionReplayActiveRollout
	investigation := operation == previewProductionReplayRolloutInvestigation
	failedOutcome := operation == previewProductionReplayFailedRolloutOutcome || investigation
	rolloutOutcome := operation == previewProductionReplayRolloutOutcome || failedOutcome
	comparisonCanary := operation == previewProductionReplayComparisonCanary || comparisonCheck || comparisonAbort || comparisonHealth || comparisonAdvance || activeRollout || rolloutOutcome
	replayComparison := operation == previewProductionReplayComparison || comparisonRollback || comparisonCanary
	productionReplay := operation == previewProductionCheckReplay || replayComparison
	productionBoundary := operation == previewProductionRegressionBoundary || lastPassingRollback || productionReplay
	diagnosis := operation == previewDiagnosis || productionBoundary
	reviewedFailure := operation == previewPromotionFailure
	verifyFix := operation == previewVerifyFix
	submitFix := operation == previewSubmitFix || verifyFix
	repair := operation == previewRepair || submitFix
	repairSource := repair || incidentRepair || firstFailingRepair || replayComparison
	fastAPI := os.Getenv("GREGALE_TEST_PREVIEW_PRODUCTION_FASTAPI")
	if fastAPI == "" {
		t.Skip("set GREGALE_TEST_PREVIEW_PRODUCTION_FASTAPI to run the isolated FastAPI acceptance")
	}
	cli := os.Getenv("GREGALE_TEST_PREVIEW_PRODUCTION_CLI")
	if (useCLI || repairSource) && cli == "" {
		t.Skip("set GREGALE_TEST_PREVIEW_PRODUCTION_CLI to exercise promotion in a fresh CLI process")
	}
	const prURL = "https://github.com/octo/fastapi/pull/42"
	ctx := t.Context()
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
			t.Fatalf("Git %v: %s (%v)", args, out, err)
		}
	}
	git("init", "-q", "-b", "main")
	if repairSource {
		git("remote", "add", "origin", "https://github.com/octo/fastapi.git")
		if replayComparison {
			writeProductionReplaySource(t, filepath.Join(repo, productionRepairWorkload), "release-1", false)
		} else {
			writeProductionRepairSource(t, repo, false)
		}
		git("add", productionRepairWorkload)
	}
	git("commit", "--allow-empty", "-qm", "Production baseline")
	baseSHA := browserRepairGitHead(ctx, t, repo, "HEAD")
	git("switch", "-qc", "feature")
	must(os.WriteFile(repo+"/catalog.txt", []byte("Private FastAPI catalog"), 0600))
	git("add", "catalog.txt")
	if repairSource && !firstFailingRepair && !replayComparison {
		writeProductionRepairSource(t, repo, true)
		git("add", productionRepairWorkload)
	}
	git("commit", "-qm", "Add catalog")
	git("commit", "--allow-empty", "-qm", "Review catalog")
	head := browserRepairGitHead(ctx, t, repo, "HEAD")

	pool := pgtest.OpenMigrated(t)
	store := state.NewPgStore(pool)
	fixturePlan := api.PlanPro
	if replayComparison {
		// Both comparison pairs and both preview checks can hold their leases
		// concurrently during this test.
		fixturePlan = api.PlanScale
	}
	account, err := store.CreateAccount(ctx, "preview-handoff@example.test", fixturePlan)
	must(err)
	key, keyHash, err := api.GenerateAPIKey()
	must(err)
	_, err = store.CreateAPIKey(ctx, account.ID, keyHash, "production-handoff-fixture", api.ScopesAdminOnly)
	must(err)
	github := &previewProductionGitHub{comparisonDraft: replayComparison}
	pr := githubdgrpc.CIPullRequest{Number: 42, State: "open", HeadSHA: head, BaseSHA: baseSHA, BaseBranch: "main",
		HeadRepository: "octo/fastapi", BaseRepository: "octo/fastapi", HeadRepositoryID: 123, BaseRepositoryID: 123}
	github.pr.Store(&pr)
	sessions, err := session.NewEphemeralManager(sessionCookieLifetime)
	must(err)
	server := newServerWithDeps(store, slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelError})),
		"gregale.dev", noopNotifier{}, "", noopMailer{}, github, sessions, nil, time.Minute, "")
	if rollback || incidentRollback || productionBoundary {
		server.WithRollbackArtifactVerifier(previewProductionArtifactFixture{})
	}
	if productionReplay {
		enableProductionReplayFixture(server)
	}
	handler := server.handler()
	request := func(method, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		var payload []byte
		if body != nil {
			payload, err = json.Marshal(body)
			must(err)
		}
		r := httptest.NewRequest(method, path, bytes.NewReader(payload)).WithContext(ctx)
		r.Header.Set("Authorization", "Bearer "+key)
		for name, value := range headers {
			r.Header.Set(name, value)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, r)
		return response
	}
	parent, err := store.CreateApp(ctx, state.App{Slug: "fastapi-handoff", AccountID: account.ID, Type: state.AppTypeApp,
		Status: state.AppActive, Visibility: api.AppVisibilityPublic, RAMMB: 128})
	must(err)
	root, err := store.CreateApp(ctx, state.App{Slug: "pr-42-fastapi-handoff", AccountID: account.ID, Type: state.AppTypeApp, Status: state.AppActive, RAMMB: 128,
		PreviewOfSlug: parent.Slug, PreviewPrNumber: 42, PreviewPrState: state.PreviewPrStateOpen, RequireAuthn: true})
	must(err)
	if comparisonCheck {
		must(store.UpsertGitHubInstall(ctx, state.GitHubInstall{
			AccountID: account.ID, InstallationID: 77, AuditGithubLogin: "fixture", SealedToken: []byte("fixture"),
			TokenExpiresAt: time.Now().Add(time.Hour),
		}))
	}
	must(store.UpsertGithubInstallBinding(ctx, state.GitHubBinding{AppID: parent.ID, AccountID: account.ID, BindingID: "fixture",
		InstallID: 77, RepoFullName: pr.BaseRepository, OwnerID: 12, RepoID: 123, ProductionBranch: "main"}))
	set := state.PRPreviewSet{InstallationID: 77, RepoFullName: pr.BaseRepository, PRNumber: 42, CommitSHA: head,
		RootAppID: root.ID, MemberAppIDs: []string{root.ID}}
	must(store.PutPRPreviewSet(ctx, set))
	deploy := func(d state.Deployment) state.Deployment {
		t.Helper()
		d.RootfsKey = "fixture/rootfs.ext4"
		d.ImageDigest = "sha256:" + strings.Repeat("a", 64)
		d.TrafficPercentExplicit = true
		d, err := store.CreateDeployment(ctx, d)
		must(err)
		must(store.MarkDeploymentLive(ctx, d.ID))
		return d
	}
	preview := deploy(state.Deployment{AppID: root.ID, Kind: state.DeploymentKindPreview, CommitSHA: head, TrafficPercent: 100})
	base := deploy(state.Deployment{AppID: parent.ID, Kind: state.DeploymentKindImage, CommitSHA: baseSHA, TrafficPercent: 100})
	if rollback || incidentRollback {
		rootfs := "fixture/" + base.ID + ".ext4"
		must(store.SetDeploymentRootfs(ctx, base.ID, rootfs, rootfs, 4096))
	}

	fetch := func(ctx context.Context, release, credential string) (int, string, string, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fastAPI+"/"+release+"/catalog", nil)
		if err != nil {
			return 0, "", "", err
		}
		req.Header.Set("X-Fixture-Authorization", credential)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, "", "", err
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header.Get(api.DeploymentIDHeader), string(body), err
	}
	code, _, _, err := fetch(ctx, preview.ID, "")
	must(err)
	if code != http.StatusUnauthorized {
		t.Fatalf("anonymous preview response was HTTP %d", code)
	}
	var draftProbe atomic.Pointer[productionDraftProbe]
	var stagedRepairProbe atomic.Pointer[productionDraftProbe]
	var replayProbe atomic.Pointer[productionReplayProbe]
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var check api.DeploymentResponseCheckRequest
		deployment := r.URL.Query().Get("deployment_id")
		if err := json.NewDecoder(r.Body).Decode(&check); err != nil {
			w.WriteHeader(400)
			return
		}
		if draft := draftProbe.Load(); draft != nil && check.AppID == draft.AppID {
			draft.serve(t, w, r, deployment, check.Path)
			return
		}
		if repair := stagedRepairProbe.Load(); repair != nil && check.AppID == repair.AppID {
			repair.serve(t, w, r, deployment, check.Path)
			return
		}
		if replay := replayProbe.Load(); replay != nil && replay.serve(t, w, r, check, deployment) {
			return
		}
		if check.AppID != root.ID || check.Path != "/catalog" || deployment != preview.ID {
			t.Errorf("preview probe was not pinned: %s %+v", r.URL, check)
			w.WriteHeader(400)
			return
		}
		status, observed, body, err := fetch(r.Context(), deployment, "private-preview")
		if err != nil || observed != deployment || !strings.Contains(body, "Catalog ready") {
			t.Errorf("unexpected private FastAPI response: %d %q %q (%v)", status, observed, body, err)
			w.WriteHeader(502)
			return
		}
		_ = json.NewEncoder(w).Encode(api.DeploymentResponseCheckResult{AppID: root.ID, DeploymentID: observed, Scope: api.DefaultEnvScope,
			InstanceID: uuid.NewString(), HTTPStatus: status, Body: body})
	}))
	t.Cleanup(gateway.Close)
	server.WithGatewaydControlURL(gateway.URL)
	wantCode := func(rec *httptest.ResponseRecorder, code int) {
		t.Helper()
		if rec.Code != code {
			t.Fatalf("HTTP %d, want %d: %s", rec.Code, code, rec.Body)
		}
	}
	rootPath := "/v1/preview/" + root.Slug
	wantCode(request(http.MethodPost, rootPath+"/verify", api.PreviewVerificationRequest{
		CommitSHA: head, DeploymentID: preview.ID, Path: "/catalog",
	}, nil), 200)
	read := func(want string) api.PreviewProductionHandoff {
		t.Helper()
		rec := request(http.MethodGet, rootPath+"/production", nil, nil)
		wantCode(rec, 200)
		var got api.PreviewProductionHandoff
		must(json.Unmarshal(rec.Body.Bytes(), &got))
		if rec.Header().Get("Cache-Control") != "no-store" || got.Status != want || got.PreviewDeploymentID != preview.ID ||
			got.PreviewVerifiedAt == nil || got.PreviewCommitSHA != head {
			t.Fatalf("production handoff: %s", rec.Body)
		}
		return got
	}
	read("awaiting_merge")
	git("switch", "-q", "main")
	git("merge", "--squash", "feature")
	git("commit", "-qm", "Squash merge the catalog")
	merge := browserRepairGitHead(ctx, t, repo, "HEAD")
	if merge == head || browserRepairGitHead(ctx, t, repo, merge+"^") != baseSHA {
		t.Fatal("expected a squash merge with a different SHA")
	}
	closed := pr
	closed.State = "closed"
	github.pr.Store(&closed)
	must(store.ClosePRPreviewSet(ctx, set.InstallationID, set.RepoFullName, set.PRNumber))
	_, err = store.ClosePRPreview(ctx, root.ID, time.Now().Add(state.PRPreviewClosedGrace))
	must(err)
	read("merge_unconfirmed")
	merged := closed
	merged.MergeCommitSHA = merge
	github.pr.Store(&merged)
	if got := read("waiting_for_candidate"); got.MergeCommitSHA != merge || got.Candidate != nil {
		t.Fatalf("waiting handoff: %+v", got)
	}

	stageCandidate := func(commit, branch, predecessor, checkPath string) state.Deployment {
		t.Helper()
		raw, err := json.Marshal(state.StageState{StagedResponsePath: checkPath, StagedPredecessorID: predecessor})
		must(err)
		sourceRoot := ""
		if repairSource {
			sourceRoot = productionRepairWorkload
		}
		candidate := deploy(state.Deployment{AppID: parent.ID, Kind: state.DeploymentKindGitHub, CommitSHA: commit, SourceRoot: sourceRoot,
			SourceURL: "github://" + set.RepoFullName + "@" + commit, GitHubInstallationID: 77, GitHubSourceRef: branch, StageState: raw})
		status, observed, _, err := fetch(ctx, candidate.ID, "production")
		must(err)
		if status != http.StatusOK || observed != candidate.ID {
			t.Fatalf("staged FastAPI response = HTTP %d from %s, want %s", status, observed, candidate.ID)
		}
		receipt, err := apihostingreceipt.Encode(apihostingreceipt.Receipt{
			SchemaVersion: apihostingreceipt.SchemaVersion, AppID: parent.ID, DeploymentID: candidate.ID,
			Profile: frameworkprofile.Profile{Version: frameworkprofile.Version},
			Smoke: apihostingreceipt.SmokeResult{Status: apihostingreceipt.SmokeVerified, Path: checkPath, DeploymentID: candidate.ID,
				StatusCode: status, Verification: apihostingreceipt.VerificationHTTPHealth, Authentication: apihostingreceipt.AuthenticationPlatformChallenge},
		})
		must(err)
		_, err = store.UpsertDeploymentHostingReceipt(ctx, candidate.ID, receipt)
		must(err)
		return candidate
	}
	stage := func(commit, branch, predecessor string) state.Deployment {
		return stageCandidate(commit, branch, predecessor, "/catalog")
	}
	stage(merge, "unrelated", base.ID)
	if got := read("waiting_for_candidate"); got.Candidate != nil {
		t.Fatalf("matched a non-production branch: %+v", got.Candidate)
	}
	wrong := merged
	wrong.HeadSHA = baseSHA
	github.pr.Store(&wrong)
	if got := read("head_changed"); got.Candidate != nil {
		t.Fatalf("matched an unrelated PR head: %+v", got)
	}
	github.pr.Store(&merged)
	var comment string
	bindings := previewProductionWebhookBindings{PgStore: store, install: state.GitHubInstall{AccountID: account.ID,
		InstallationID: set.InstallationID, DefaultBranch: "main"}}
	webhook := githubd.Service{Bindings: bindings, Installs: bindings, Log: server.log, Reconcile: &reconcile.Service{
		Store: store, Limits: api.MustLimitsFor,
	}, WritePreviewCommentForInstallation: func(_ context.Context, installation int64, repo string, number int, marker, body string) error {
		if installation != set.InstallationID || repo != set.RepoFullName || number != set.PRNumber ||
			marker != "<!-- gregale-preview:"+root.Slug+" -->" {
			return fmt.Errorf("production link targeted the wrong PR")
		}
		comment = body
		return nil
	}}
	delivery := githubd.PullRequestEvent{Action: githubd.PullRequestActionClosed, Number: set.PRNumber,
		Repository:   githubd.PushRepository{ID: 123, FullName: set.RepoFullName, DefaultBranch: "main"},
		Installation: githubd.InstallationPayload{ID: set.InstallationID},
		PullRequest: githubd.PullRequestPayload{State: "closed", Merged: true, MergeCommitSHA: merge, HeadSHA: head,
			Head: githubd.PullRequestHeadRef{SHA: head, Ref: "feature", Repo: githubd.PullRequestHeadRepo{FullName: set.RepoFullName}},
			Base: githubd.PullRequestBaseRef{Ref: "main"}}}
	body, err := json.Marshal(delivery)
	must(err)
	must(webhook.HandleWebhookEvent(ctx, "pull_request", body))
	recorded := read("waiting_for_candidate")
	if recorded.ReviewURL == "" || !strings.Contains(comment, "[Follow this pull request into production]("+recorded.ReviewURL+")") {
		t.Fatalf("merge did not link the durable production review: %+v, comment %q", recorded, comment)
	}
	must(webhook.HandleWebhookEvent(ctx, "pull_request", body))
	if replay := read("waiting_for_candidate"); replay.ReviewURL != recorded.ReviewURL {
		t.Fatalf("duplicate merge changed the review identity: %+v", replay)
	}

	candidate := stage(merge, "main", base.ID)
	candidateView := read("tracking_candidate").Candidate
	if candidateView == nil || candidateView.DeploymentID != candidate.ID || candidateView.Evidence == nil ||
		candidateView.Evidence.NextAction == nil || candidateView.Evidence.NextAction.Kind != api.ReleaseActionReviewPromotion ||
		candidateView.Evidence.NextAction.TargetDeploymentID != candidate.ID ||
		candidateView.Evidence.NextAction.ExpectedCurrentDeploymentID != base.ID ||
		!strings.HasSuffix(candidateView.Evidence.NextAction.URL, "/"+candidate.ID) {
		t.Fatalf("candidate was not ready for guarded review: %+v", candidateView)
	}
	productionRuntime := ""
	if repair {
		t.Setenv("CATALOG_PRODUCTION_TEST", "1")
		t.Setenv("FIXTURE_DEPLOYMENT_ID", candidate.ID)
		productionRuntime = startPreviewRepairRuntime(ctx, t, filepath.Join(repo, productionRepairWorkload))
	}
	var usePredecessorResponse, useReplacedRollbackResponse atomic.Bool
	var productionProbes, rollbackDecoyStatus atomic.Int32
	var boundaryFailures sync.Map
	var boundaryRuntimes sync.Map
	replayArtifacts := make(map[string]productionReplayTestArtifact, 2)
	startBoundaryRuntime := func(d state.Deployment) {
		dir := t.TempDir()
		git("worktree", "add", "-q", "--detach", dir, d.CommitSHA)
		runtime := startPreviewRepairRuntime(ctx, t, filepath.Join(dir, productionRepairWorkload),
			"CATALOG_PRODUCTION_TEST=1", "FIXTURE_DEPLOYMENT_ID="+d.ID)
		boundaryRuntimes.Store(d.ID, runtime)
	}
	if firstFailingRepair {
		startBoundaryRuntime(candidate)
	}
	server.servingPromotionProbe = func(ctx context.Context, slug, _, path string) (routeprobe.ServingResult, error) {
		release, err := server.soleProductionDeployment(ctx, parent.ID)
		if fix := stagedRepairProbe.Load(); err == nil && slug == parent.Slug && fix != nil && release == fix.DeploymentID {
			return fix.observeProduction(ctx, slug, path)
		}
		if err != nil {
			return routeprobe.ServingResult{}, fmt.Errorf("read production deployment: %w", err)
		}
		if slug != parent.Slug || path != "/catalog" {
			return routeprobe.ServingResult{}, fmt.Errorf("unexpected production route %s%s", slug, path)
		}
		productionProbes.Add(1)
		rollbackDecoy := useReplacedRollbackResponse.Swap(false)
		if rollbackDecoy {
			release = candidate.ID
		} else if usePredecessorResponse.Swap(false) {
			release = base.ID
		}
		if productionRuntime != "" && release == candidate.ID {
			return observeProductionRepairRuntime(ctx, store, parent, productionRuntime, release, path)
		}
		if runtime, ok := boundaryRuntimes.Load(release); ok {
			return observeProductionRepairRuntime(ctx, store, parent, runtime.(string), release, path)
		}
		credential := "production"
		failCandidate := (rollback || operation == previewDiagnosis || reviewedFailure) && release == candidate.ID
		_, failBoundaryProbe := boundaryFailures.Load(release)
		if (failCandidate || failBoundaryProbe) && !rollbackDecoy {
			credential = "production-failure"
		}
		status, observed, body, err := fetch(ctx, release, credential)
		if rollbackDecoy && err == nil && observed == candidate.ID {
			rollbackDecoyStatus.Store(int32(status))
		}
		if err == nil && !strings.Contains(body, "Catalog ready") {
			err = fmt.Errorf("unexpected FastAPI body: %s", body)
		}
		result := routeprobe.ServingResult{URL: "https://" + slug + ".gregale.app" + path, DeploymentID: observed, HTTPStatus: status}
		if (diagnosis || reviewedFailure) && err == nil && status == http.StatusInternalServerError {
			result.RequestID, err = recordProductionFailureFixture(ctx, store, parent, result, path, body)
		}
		return result, err
	}
	var interruptPromotion, promotionDisconnected atomic.Bool
	var interruptRollback, interruptAbort, interruptAdvance, canaryDisconnected atomic.Bool
	var lostRollback atomic.Pointer[string]
	var watchedTimeline atomic.Pointer[string]
	readWatchedTimeline := make(chan struct{}, 1)
	customer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if path := watchedTimeline.Load(); path != nil && r.Method == http.MethodGet && r.URL.Path == *path {
			handler.ServeHTTP(w, r)
			select {
			case readWatchedTimeline <- struct{}{}:
			default:
			}
			return
		}
		rollbackLookup := r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/rollbacks/")
		if rollbackLookup && lostRollback.Load() != nil {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		dropPromotion := r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/traffic") && interruptPromotion.Swap(false)
		watchRollback := rollbackLookup && interruptRollback.Load()
		dropAbort := r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/rollouts/recover") && interruptAbort.Swap(false)
		dropAdvance := r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/canary/advance") && interruptAdvance.Swap(false)
		if canaryDisconnected.Load() && r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/replay-comparisons/") && strings.HasSuffix(r.URL.Path, "/draft") {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if promotionDisconnected.Load() && strings.Contains(r.URL.Path, "/deployment-promotions/") {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if dropPromotion || watchRollback || dropAbort || dropAdvance {
			reply := httptest.NewRecorder()
			handler.ServeHTTP(reply, r)
			var operation api.RollbackOperation
			dropRollback := watchRollback && reply.Code == http.StatusOK && json.Unmarshal(reply.Body.Bytes(), &operation) == nil &&
				operation.Status == "complete" && interruptRollback.Swap(false)
			if dropRollback {
				lostRollback.Store(&operation.ID)
			}
			if dropPromotion && reply.Code == http.StatusOK {
				promotionDisconnected.Store(true)
			}
			if (dropAbort || dropAdvance) && reply.Code == http.StatusOK {
				canaryDisconnected.Store(true)
			}
			if dropRollback || (dropPromotion || dropAbort || dropAdvance) && reply.Code == http.StatusOK {
				conn, _, err := http.NewResponseController(w).Hijack()
				if err == nil {
					_ = conn.Close()
				} else {
					w.WriteHeader(http.StatusServiceUnavailable)
				}
				return
			}
			for key, values := range reply.Header() {
				w.Header()[key] = values
			}
			w.WriteHeader(reply.Code)
			_, _ = w.Write(reply.Body.Bytes())
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(customer.Close)
	token, hash, err := api.GenerateAPIKey()
	must(err)
	scopes := []string{api.ScopeAgent, api.ScopeAppsRead, api.ScopeDeployWrite}
	if submitFix || incidentSubmitFix || firstFailingRepair || replayComparison {
		scopes = append(scopes, api.ScopeGithubManage)
	}
	_, err = store.CreateAPIKey(ctx, account.ID, hash, "handoff-agent", scopes)
	must(err)
	// The bridge is recreated with the same endpoint and encrypted plan
	// store after disconnection. Its old sessions and in-memory plans are gone.
	var bridgeHandler atomic.Pointer[http.Handler]
	mcpServer := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		(*bridgeHandler.Load()).ServeHTTP(w, r)
	}))
	t.Cleanup(mcpServer.Close)
	mcpURL := "https://" + mcpServer.Listener.Addr().String() + "/mcp"
	keyPath := filepath.Join(t.TempDir(), "bridge.key")
	statePath := filepath.Join(t.TempDir(), "state", "bridge.json")
	secret := make([]byte, 32)
	_, err = rand.Read(secret)
	must(err)
	must(os.WriteFile(keyPath, secret, 0600))
	var journal *mcpmanagement.StateStore
	openBridge := func() {
		t.Helper()
		journal, err = mcpmanagement.OpenStateStore(statePath, keyPath)
		must(err)
		handler, err := mcpmanagement.NewHTTPHandler(mcpmanagement.HTTPOptions{
			APIBase: customer.URL, ResourceURL: mcpURL, RedirectURIs: []string{"http://127.0.0.1/callback"},
			Hosted: true, AllowWrites: true, AgentKeys: true, AgentKeyToolsetSelection: true,
			Toolsets: []string{mcpmanagement.ToolsetCore, mcpmanagement.ToolsetDiagnose}, StateStore: journal,
		})
		must(err)
		bridgeHandler.Store(&handler)
	}
	openBridge()
	t.Cleanup(func() { _ = journal.Close() })
	mcpServer.StartTLS()
	toolsets := "core,diagnose"
	connect := func() *mcp.ClientSession {
		t.Helper()
		httpClient := *mcpServer.Client()
		httpClient.Transport = previewInspectionBearer{base: httpClient.Transport, token: token, toolsets: toolsets}
		connection, err := mcp.NewClient(&mcp.Implementation{Name: "production-handoff-test", Version: "1"}, nil).
			Connect(ctx, &mcp.StreamableClientTransport{Endpoint: mcpURL, HTTPClient: &httpClient, DisableStandaloneSSE: true},
				&mcp.ClientSessionOptions{ProtocolVersion: api.MCPProtocolVersion})
		must(err)
		t.Cleanup(func() { _ = connection.Close() })
		return connection
	}
	conn := connect()
	disconnect := func() {
		must(conn.Close())
		must(journal.Close())
	}
	restartBridge := func() {
		openBridge()
		conn = connect()
	}
	reconnect := func() {
		disconnect()
		restartBridge()
	}
	callRaw := func(tool string, args map[string]any) *mcp.CallToolResult {
		t.Helper()
		result, err := conn.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		must(err)
		return result
	}
	call := func(tool string, args map[string]any, out any) {
		t.Helper()
		result := callRaw(tool, args)
		if result.IsError {
			message, err := json.Marshal(result.Content)
			must(err)
			t.Fatalf("hosted MCP %s: %s", tool, message)
		}
		wire, err := json.Marshal(result.StructuredContent)
		must(err)
		must(json.Unmarshal(wire, out))
	}

	stateHome := t.TempDir()
	runCLI := func(args ...string) ([]byte, string, error) {
		t.Helper()
		cmd := exec.CommandContext(ctx, cli, append([]string{"--non-interactive", "--json"}, args...)...)
		cmd.Dir = t.TempDir()
		cmd.Env = append(os.Environ(), "GREGALE_API_URL="+customer.URL, "GREGALE_TOKEN="+token, "XDG_STATE_HOME="+stateHome)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		data, err := cmd.Output()
		return data, stderr.String(), err
	}
	client := api.NewClient(customer.URL, token)
	rollbackFixture := func() rollbackPreviewFixture {
		return rollbackPreviewFixture{
			server: server, store: store, app: parent, predecessor: base.ID, candidate: candidate.ID,
			admin: api.NewClient(customer.URL, key), agent: client, runCLI: runCLI, reconnect: reconnect,
			call: call, callRaw: callRaw,
			stageNewer:            func() state.Deployment { return stage(head, "main", candidate.ID) },
			interruptAfterCutover: func() { interruptRollback.Store(true) },
			recoverOperation: func() string {
				if id := lostRollback.Swap(nil); id != nil {
					return *id
				}
				return ""
			},
			useDefaultCore: func() { toolsets = ""; reconnect() },
			useDecoy:       func() { useReplacedRollbackResponse.Store(true) },
			decoyStatus:    func() int { return int(rollbackDecoyStatus.Load()) },
			probes:         func() int32 { return productionProbes.Load() },
			runVerifier: func() {
				runFreshRollbackVerifier(ctx, server, store)
			},
			releaseLease: func(operationID string) {
				_, err := pool.Exec(ctx, "update deployment_rollback_operations set production_verify_after = clock_timestamp() where app_id = $1 and id = $2", parent.ID, operationID)
				must(err)
			},
			countRollbacks: func() int {
				var count int
				must(pool.QueryRow(ctx, "select count(*) from deployment_rollback_operations where app_id = $1", parent.ID).Scan(&count))
				return count
			},
		}
	}
	submitAndTrackFix := func(input productionDraftTestInput) {
		draft := testProductionDraftSubmission(ctx, t, input, store, account.ID, deploy, &draftProbe, github)
		if verifyFix || incidentVerifyFix {
			testMergedProductionRepair(ctx, t, input, draft, productionRepairReleaseFixture{
				store: store, accountID: account.ID, stage: stageCandidate, callRaw: callRaw,
				supersede: operation == previewRegressionVerifyFixSuperseded,
				interrupt: func() { interruptPromotion.Store(true) },
				restore:   func() bool { return promotionDisconnected.Swap(false) },
				runVerifier: func() {
					// A fresh verifier has no process-local job state or client connection.
					runFreshPromotionVerifier(ctx, server, store)
				},
				releaseLease: func(attempt string) {
					_, err := pool.Exec(ctx, "update deployment_promotion_receipts set incident_repair_verify_after = clock_timestamp() where app_id = $1 and attempt_id = $2", parent.ID, attempt)
					must(err)
				},
				probe: &stagedRepairProbe, useDefaultCore: func() {
					toolsets = ""
					reconnect()
					catalog, err := conn.ListTools(ctx, nil)
					must(err)
					found := false
					for _, tool := range catalog.Tools {
						found = found || tool.Name == "gregale_get_incident_repair"
						if tool.Name == "gregale_get_incident_bundle" {
							t.Fatal("default connection includes the diagnose catalog")
						}
					}
					if !found {
						t.Fatal("default connection cannot look up repairs by incident ID")
					}
				}, removePreview: func() {
					must(newPreviewJanitor(store, noopNotifier{}, nil, server.log, true).
						withClock(func() time.Time { return time.Now().Add(state.PRPreviewClosedGrace + time.Minute) }).sweepOnce(ctx))
				},
			}, useCLI)
		}
	}
	if operation == previewRegressionIncident || incidentRollback {
		fixture := productionRegressionFixture{
			server: server, store: store, pool: pool, app: parent, baseline: base.ID, candidate: candidate.ID,
			probe: &stagedRepairProbe, admin: api.NewClient(customer.URL, key), agent: client,
			runCLI: runCLI, call: call, reconnect: reconnect,
			stageNewer: func() state.Deployment { return stage(head, "main", candidate.ID) },
		}
		if incidentRollback {
			fixture.onIncident = func(id string) { testApprovedPreviewRollback(ctx, t, rollbackFixture(), useCLI, stale, "", id) }
		}
		if incidentRepair {
			fixture.workload = filepath.Join(repo, productionRepairWorkload)
			fixture.onIncident = func(id string) {
				testApprovedPreviewRollback(ctx, t, rollbackFixture(), false, false, "", id)
				var submit func(productionDraftTestInput)
				if incidentSubmitFix {
					must(os.WriteFile(filepath.Join(repo, "newer.txt"), []byte("Unrelated production change"), 0600))
					git("add", "newer.txt")
					submit = submitAndTrackFix
				} else {
					writeProductionRepairSource(t, repo, false)
					git("add", productionRepairWorkload)
				}
				git("commit", "-qm", "Advance the local source beyond the failing revision")
				testProductionRepairFromIncident(ctx, t, productionRepairFixture{
					app: parent, predecessor: base.ID, candidate: candidate.ID, commit: merge, source: repo,
					admin: api.NewClient(customer.URL, key), agent: client, runCLI: runCLI, reconnect: reconnect, call: call, submit: submit,
				}, id)
			}
		}
		testProductionRegressionIncident(t, fixture)
		return
	}
	if repair {
		var submit func(productionDraftTestInput)
		if submitFix {
			submit = submitAndTrackFix
		}
		testProductionRepairFromReceipt(ctx, t, productionRepairFixture{
			app: parent, predecessor: base.ID, candidate: candidate.ID, commit: merge, source: repo,
			admin: api.NewClient(customer.URL, key), agent: client, runCLI: runCLI, reconnect: reconnect, call: call,
			submit: submit,
			stageNewer: func() state.Deployment {
				if submitFix {
					must(os.WriteFile(filepath.Join(repo, "newer.txt"), []byte("Unrelated production change"), 0600))
				} else {
					writeProductionRepairSource(t, repo, false)
				}
				git("add", ".")
				git("commit", "-qm", "Newer production release")
				return stage(browserRepairGitHead(ctx, t, repo, "HEAD"), "main", candidate.ID)
			},
		})
		return
	}
	if productionBoundary {
		var onConfirmed func([4]string, string)
		if lastPassingRollback {
			onConfirmed = func(deployments [4]string, attempt string) {
				f := rollbackFixture()
				f.predecessor, f.candidate, f.lastPassing = deployments[1], deployments[3], true
				f.stageNewer = func() state.Deployment { return stage(head, "main", f.candidate) }
				testApprovedPreviewRollback(ctx, t, f, useCLI, stale, attempt, "")
				if firstFailingRepair {
					testFirstFailingProductionRepair(ctx, t, productionRepairFixture{
						app: parent, source: repo, admin: f.admin, agent: client,
						runCLI: runCLI, reconnect: reconnect, call: call, submit: submitAndTrackFix,
					}, deployments, attempt)
				}
			}
		}
		if productionReplay {
			onConfirmed = func(deployments [4]string, attempt string) {
				f := productionDiagnosisFixture{
					store: store, app: parent, admin: api.NewClient(customer.URL, key), agent: client,
					runCLI: runCLI, reconnect: reconnect, call: call, callRaw: callRaw,
				}
				removeCheck := func(id string) {
					_, err := pool.Exec(ctx, "update deployment_promotion_receipts set serving_verification = serving_verification - 'production' where app_id=$1 and deployment_id=$2", parent.ID, id)
					must(err)
				}
				if replayComparison {
					var onComparisonFailure func(string, string, state.Deployment)
					if comparisonRollback {
						onComparisonFailure = func(comparison, promotion string, failed state.Deployment) {
							f := rollbackFixture()
							f.comparison, f.candidate, f.predecessor = comparison, failed.ID, deployments[3]
							f.stageNewer = func() state.Deployment {
								must(os.WriteFile(filepath.Join(repo, "newer.txt"), []byte("New production release"), 0600))
								git("add", "newer.txt")
								git("commit", "-qm", "Advance after the repair failed")
								return stage(browserRepairGitHead(ctx, t, repo, "HEAD"), "main", failed.ID)
							}
							artifact := replayArtifacts[f.predecessor]
							runtime := startPreviewRepairRuntime(ctx, t, artifact.workload, "FIXTURE_DEPLOYMENT_ID="+f.predecessor)
							status, _, err := fetchProductionReplayRuntime(ctx, runtime, "/catalog", f.predecessor, artifact.marker)
							must(err)
							if status != http.StatusOK {
								t.Fatalf("rollback fixture did not restore healthy predecessor inputs: HTTP %d", status)
							}
							boundaryRuntimes.Store(f.predecessor, runtime)
							testApprovedPreviewRollback(ctx, t, f, useCLI, stale, promotion, "")
						}
					}
					var canary *comparisonCanaryFixture
					if comparisonCanary {
						predecessor := deployments[3]
						artifact := replayArtifacts[predecessor]
						runtime := startPreviewRepairRuntime(ctx, t, artifact.workload, "FIXTURE_DEPLOYMENT_ID="+predecessor)
						boundaryRuntimes.Store(predecessor, runtime)
						must(store.StampSafeReleaseWorkerLease(ctx, 10*time.Minute))
						canary = &comparisonCanaryFixture{fail: stale && !comparisonAbort, predecessorRuntime: runtime,
							setProbe: func(p comparisonFastAPIProbes) { server.WithRouteProbes(p) },
						}
						if comparisonAbort {
							canary.manualAbort = &comparisonAbortFixture{
								pool: pool, stale: stale,
								useDecoy:    func() { useReplacedRollbackResponse.Store(true) },
								decoyStatus: func() int { return int(rollbackDecoyStatus.Load()) },
								interrupt:   func() { interruptAbort.Store(true) },
								restore:     func() bool { return canaryDisconnected.Swap(false) },
								stageNewer: func(predecessor string) state.Deployment {
									git("commit", "--allow-empty", "-qm", "Newer production release")
									return stage(browserRepairGitHead(ctx, t, repo, "HEAD"), "main", predecessor)
								},
							}
						}
						if comparisonAdvance {
							canary.reviewedAdvance = &comparisonAdvanceFixture{
								interrupt: func() { interruptAdvance.Store(true) },
								restore:   func() bool { return canaryDisconnected.Swap(false) },
							}
							if comparisonBrowser {
								canary.reviewedAdvance.browser = newComparisonApprovalBrowser(ctx, t, server, handler, account.ID)
								canary.reviewedAdvance.disconnect = disconnect
								canary.reviewedAdvance.restart = restartBridge
							}
						}
						if comparisonHealth {
							canary.healthStageNewer = func(predecessor string) state.Deployment {
								git("commit", "--allow-empty", "-qm", "Release after the observed comparison")
								return stage(browserRepairGitHead(ctx, t, repo, "HEAD"), "main", predecessor)
							}
						}
						if activeRollout {
							canary.activeRollout = &comparisonActiveRolloutFixture{
								browser: newComparisonApprovalBrowser(ctx, t, server, handler, account.ID),
								newerPreview: func() string {
									newerApp, err := store.CreateApp(ctx, state.App{Slug: "pr-44-fastapi-handoff", AccountID: account.ID, Type: state.AppTypeApp,
										Status: state.AppActive, RAMMB: 128, PreviewOfSlug: parent.Slug, PreviewPrNumber: 44, PreviewPrState: state.PreviewPrStateOpen, RequireAuthn: true})
									must(err)
									next := deploy(state.Deployment{AppID: newerApp.ID, Kind: state.DeploymentKindPreview, CommitSHA: head, TrafficPercent: 100})
									authorized, observed, _, err := fetch(ctx, next.ID, "private-preview")
									must(err)
									unauthorized, _, _, err := fetch(ctx, next.ID, "")
									must(err)
									if authorized != http.StatusOK || observed != next.ID || unauthorized != http.StatusUnauthorized {
										t.Fatalf("new preview did not serve its exact private GET: %d %s, anonymous %d", authorized, observed, unauthorized)
									}
									return next.ID
								},
								watchPath: &watchedTimeline, timelineReads: readWatchedTimeline,
							}
						}
						if comparisonCheck {
							canary.checks = githubd.NewPGCheckUpdateStore(pool)
							canary.publisherPool = pool
						}
						if rolloutOutcome {
							canary.lastOutcome = &comparisonRolloutOutcomeFixture{
								browser:          newComparisonApprovalBrowser(ctx, t, server, handler, account.ID),
								failAfterCutover: failedOutcome,
								pool:             pool, predecessorRuntime: canary.predecessorRuntime,
								stageHistory: func() state.Deployment {
									return deploy(state.Deployment{AppID: parent.ID, Kind: state.DeploymentKindImage, TrafficPercent: 0})
								},

								replace: func(serving string) string {
									next := deploy(state.Deployment{AppID: parent.ID, Kind: state.DeploymentKindImage, TrafficPercent: 0})
									d, err := store.UpdateDeploymentTraffic(ctx, next.ID, 100, serving)
									must(err)
									return d.ID
								},
							}
							if investigation {
								canary.lastOutcome.investigation = &rolloutInvestigationFixture{
									server: server, disconnect: disconnect, reconnect: restartBridge,
								}
							} else {
								canary.lastOutcome.webhooks = newComparisonRolloutWebhookFixture(ctx, t, f, server.log, disconnect, restartBridge)
							}
						}
					}
					testProductionReplayComparison(ctx, t, f, server, deployments, attempt, repo, &replayProbe, replayArtifacts, removeCheck, deploy,
						productionRepairReleaseFixture{
							accountID: account.ID, stage: stageCandidate, probe: &stagedRepairProbe,
							onComparisonFailure: onComparisonFailure, canary: canary,
							interrupt:   func() { interruptPromotion.Store(true) },
							restore:     func() bool { return promotionDisconnected.Swap(false) },
							runVerifier: func() { runFreshPromotionVerifier(ctx, server, store) },
							releaseLease: func(attempt string) {
								_, err := pool.Exec(ctx, "update deployment_promotion_receipts set incident_repair_verify_after = clock_timestamp() where app_id = $1 and attempt_id = $2", parent.ID, attempt)
								must(err)
							},
							removePreview: func() {
								must(newPreviewJanitor(store, noopNotifier{}, nil, server.log, true).
									withClock(func() time.Time { return time.Now().Add(state.PRPreviewClosedGrace + time.Minute) }).sweepOnce(ctx))
							},
						})
				} else {
					testProductionCheckReplay(ctx, t, f, server, deployments, attempt, &replayProbe, replayArtifacts[deployments[2]], removeCheck)
				}
			}
		}
		release := 1
		testProductionRegressionBoundary(t, productionDiagnosisFixture{
			app: parent, predecessor: base.ID, candidate: candidate.ID,
			admin: api.NewClient(customer.URL, key), agent: client, runCLI: runCLI, reconnect: reconnect, call: call, callRaw: callRaw,
		}, func(predecessor string) string {
			release++
			commit := merge
			marker := fmt.Sprintf("release-%d", release)
			if replayComparison {
				writeProductionReplaySource(t, filepath.Join(repo, productionRepairWorkload), marker, release >= 3)
				git("add", productionRepairWorkload)
				git("commit", "-qm", fmt.Sprintf("Replay repair release %d", release))
				commit = browserRepairGitHead(ctx, t, repo, "HEAD")
			} else if firstFailingRepair {
				if release == 3 {
					writeProductionRepairSource(t, repo, true)
					git("add", productionRepairWorkload)
				}
				if release == 4 {
					must(os.WriteFile(filepath.Join(repo, "release-notes.txt"), []byte("Catalog release follow-up\n"), 0600))
					git("add", "release-notes.txt")
				}
				git("commit", "--allow-empty", "-qm", fmt.Sprintf("Production release %d", release))
				commit = browserRepairGitHead(ctx, t, repo, "HEAD")
			}
			d := stage(commit, "main", predecessor)
			if productionReplay && release == 3 || replayComparison && release == 2 || (comparisonRollback || comparisonCanary) && release == 4 {
				var replayArtifact productionReplayTestArtifact
				if replayComparison {
					replayArtifact = archiveProductionReplaySource(t, repo, d.ID, marker, release >= 3)
				} else {
					replayArtifact = writeProductionReplayTestArtifact(t, d.ID, release == 3)
				}
				replayArtifacts[d.ID] = replayArtifact
				must(store.SetDeploymentRootfs(ctx, d.ID, replayArtifact.key, replayArtifact.key, 4096))
				if release != 4 {
					runtime := startPreviewRepairRuntime(ctx, t, replayArtifact.workload,
						"FIXTURE_DEPLOYMENT_ID="+d.ID, "GREGALE_API_SANDBOX_SEED={\"catalog_failure\":true}")
					boundaryRuntimes.Store(d.ID, runtime)
				}
			} else if predecessor == candidate.ID {
				rootfs := "fixture/" + d.ID + ".ext4"
				must(store.SetDeploymentRootfs(ctx, d.ID, rootfs, rootfs, 4096))
			}
			if firstFailingRepair {
				startBoundaryRuntime(d)
			}
			return d.ID
		}, func(failed string) { boundaryFailures.Store(failed, true) }, func(attempt string) {
			_, err := pool.Exec(ctx, "delete from deployment_promotion_receipts where app_id = $1 and attempt_id = $2", parent.ID, attempt)
			must(err)
		}, onConfirmed)
		return
	}
	if diagnosis {
		testPreviewProductionFailureDiagnosis(t, productionDiagnosisFixture{
			store: store, app: parent, predecessor: base.ID, candidate: candidate.ID,
			admin: api.NewClient(customer.URL, key), agent: client, runCLI: runCLI, reconnect: reconnect,
			call: call, callRaw: callRaw,
			stageNewer: func() state.Deployment { return stage(head, "main", candidate.ID) },
			recordDecoy: func(deployment string) {
				status, observed, body, err := fetch(ctx, deployment, "production-failure")
				must(err)
				if status != http.StatusInternalServerError || observed != deployment {
					t.Fatalf("decoy did not produce its own HTTP 500: %d %s", status, observed)
				}
				_, err = recordProductionFailureFixture(ctx, store, parent, routeprobe.ServingResult{DeploymentID: observed, HTTPStatus: status}, "/catalog", body)
				must(err)
			},
			removeEvidence: func(deployment string) {
				_, err := pool.Exec(ctx, "delete from request_telemetry where app_id = $1 and deployment_id = $2", parent.ID, deployment)
				must(err)
			},
		})
		return
	}
	if rollback {
		testPreviewProductionReceiptRollback(t, rollbackFixture(), useCLI, stale)
		return
	}
	review, err := client.GetAppReleaseReview(ctx, parent.Slug)
	must(err)
	var planID, approvalID string
	if useCLI {
		_, stderr, err := runCLI("release", "traffic", "promote", "--from-pr", prURL, "--app", parent.Slug, "--yes")
		if err == nil || !strings.Contains(stderr, api.CodeApprovalRequired) {
			t.Fatalf("CLI promotion did not request approval: %s (%v)", stderr, err)
		}
		for _, line := range strings.Split(stderr, "\n") {
			if id, ok := strings.CutPrefix(line, "PR promotion plan "); ok && api.ValidDeploymentAttemptID(id) {
				planID = id
			}
		}
		approvals, err := client.ListAgentApprovals(ctx)
		must(err)
		for _, approval := range approvals.Items {
			if approval.Method == http.MethodPatch && approval.Path == "/v1/deployments/"+candidate.ID+"/traffic" && approval.Status == api.AgentApprovalPending {
				approvalID = approval.ID
			}
		}
	} else {
		var plan struct {
			ID          string `json:"plan_id"`
			Target      string `json:"target_deployment_id"`
			Predecessor string `json:"expected_current_deployment_id"`
			Verify      bool   `json:"verify_production"`
		}
		call("gregale_plan_promotion", map[string]any{"app": parent.Slug, "pull_request_url": prURL,
			"reason": "Review the exact squash-merge release"}, &plan)
		if plan.Target != candidate.ID || plan.Predecessor != base.ID || !plan.Verify {
			t.Fatalf("promotion plan unpinned: %+v", plan)
		}
		planID = plan.ID
		pending, err := conn.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_promote_deployment", Arguments: map[string]any{"plan_id": planID}})
		must(err)
		raw, err := json.Marshal(pending.StructuredContent)
		must(err)
		var blocked struct {
			Code     string                       `json:"code"`
			Approval api.AgentApprovalPendingInfo `json:"approval"`
		}
		must(json.Unmarshal(raw, &blocked))
		if !pending.IsError || blocked.Code != api.CodeApprovalRequired || blocked.Approval.ReviewURL == "" {
			t.Fatalf("the guarded production promotion did not ask for approval: %s", raw)
		}
		approvalID = blocked.Approval.ID
		reconnect()
	}
	if planID == "" || approvalID == "" {
		t.Fatal("the promotion plan or bound approval is missing")
	}
	approval, err := store.AgentApproval(ctx, approvalID)
	must(err)
	if approval.Path != "/v1/deployments/"+candidate.ID+"/traffic" || approval.Method != http.MethodPatch ||
		approval.Status != api.AgentApprovalPending || len(approval.BodySHA256) == 0 {
		t.Fatalf("the approval did not identify the exact promotion: %+v", approval)
	}
	serving, err := server.soleProductionDeployment(ctx, parent.ID)
	must(err)
	if serving != base.ID {
		t.Fatal("traffic changed before the production approval")
	}
	if stale {
		newer := stage(head, "main", base.ID)
		must(store.DecideAgentApproval(ctx, approval.ID, true, account.ID, "Reviewed the original staged release"))
		if useCLI {
			_, stderr, err := runCLI("release", "traffic", "promote", "--resume", planID)
			if err == nil || !strings.Contains(stderr, api.CodeReleaseReviewChanged) {
				t.Fatalf("stale CLI promotion was not refused: %s (%v)", stderr, err)
			}
		} else {
			refused, err := conn.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_promote_deployment", Arguments: map[string]any{"plan_id": planID}})
			must(err)
			raw, err := json.Marshal(refused.StructuredContent)
			must(err)
			if !refused.IsError || !strings.Contains(string(raw), "plan_stale") {
				t.Fatalf("stale MCP promotion was not refused: %s", raw)
			}
		}
		// Exercise the atomic fence separately from the clients' stale preflight.
		attempt, err := api.NewDeploymentPromotionAttemptID()
		must(err)
		response := request(http.MethodPatch, "/v1/deployments/"+candidate.ID+"/traffic",
			api.UpdateDeploymentTrafficRequest{TrafficPercent: 100, ExpectedServingDeploymentID: &base.ID, ExpectedReview: &review},
			map[string]string{api.DeploymentPromotionAttemptHeader: attempt})
		wantCode(response, http.StatusConflict)
		if !strings.Contains(response.Body.String(), api.CodeReleaseReviewChanged) {
			t.Fatalf("expected the server-side review fence: %s", response.Body)
		}
		serving, err := server.soleProductionDeployment(ctx, parent.ID)
		must(err)
		if serving != base.ID {
			t.Fatalf("the stale promotion changed traffic to %s", serving)
		}
		t.Logf("Approval for %s became stale when %s staged. Release %s retained all traffic.", candidate.ID, newer.ID, base.ID)
		return
	}

	must(store.DecideAgentApproval(ctx, approval.ID, true, account.ID, "Reviewed the squash merge and staging check"))
	var promoted struct {
		Verification     api.PromotionServingVerification `json:"serving_verification"`
		DeploymentStatus struct {
			Tool string `json:"tool"`
		} `json:"deployment_status"`
	}
	if useCLI {
		interruptPromotion.Store(true)
		if raw, stderr, err := runCLI("release", "traffic", "promote", "--resume", planID); err == nil || !promotionDisconnected.Swap(false) {
			t.Fatalf("CLI did not lose the promotion response after commit: %s %s (%v)", raw, stderr, err)
		}
	} else {
		call("gregale_promote_deployment", map[string]any{"plan_id": planID}, &promoted)
		if promoted.Verification.Status != api.PromotionServingPending || promoted.DeploymentStatus.Tool != "gregale_get_deployment" {
			t.Fatalf("hosted MCP did not return a pending check and deployment reference: %+v", promoted)
		}
	}

	if !reviewedFailure {
		toolsets = "" // The default hosted catalog can recover the original CLI release.
	}
	reconnect()
	type reviewedDeployment struct {
		ID            string              `json:"id"`
		Evidence      api.ReleaseEvidence `json:"release_evidence"`
		ReleaseAction struct {
			Tool string `json:"tool"`
		} `json:"release_action"`
		DiagnoseFailure struct {
			Tool string `json:"tool"`
		} `json:"diagnose_failure"`
	}
	var deployment reviewedDeployment
	var attemptID string
	if useCLI {
		attemptID = planID
	}
	readProof := func() api.PromotionServingVerification {
		t.Helper()
		deployment = reviewedDeployment{}
		call("gregale_get_deployment", map[string]any{"deployment_id": candidate.ID}, &deployment)
		promotion := deployment.Evidence.Promotion
		if deployment.ID != candidate.ID || promotion == nil || !api.ValidDeploymentAttemptID(promotion.AttemptID) ||
			(attemptID != "" && promotion.AttemptID != attemptID) ||
			promotion.Verification == nil || promotion.Verification.Production == nil {
			t.Fatalf("fresh MCP session lost the promotion evidence: %+v", deployment)
		}
		attemptID = promotion.AttemptID
		return *promotion.Verification.Production
	}
	if pending := readProof(); pending.Status != api.PromotionServingPending || pending.HTTPStatus != 0 ||
		pending.ObservedDeploymentID != "" || pending.ExpectedDeploymentID != candidate.ID || productionProbes.Load() != 0 ||
		deployment.Evidence.NextAction != nil {
		t.Fatalf("accepted promotion did not retain a pending check without client probing: %+v", deployment)
	}
	waitInMCP := func(want string, timedOut bool) api.ProductionVerificationWaitResult {
		t.Helper()
		var result struct {
			api.ProductionVerificationWaitResult
			Pending  bool `json:"pending"`
			Terminal bool `json:"terminal"`
		}
		call("gregale_wait_deployment", map[string]any{"app": parent.Slug, "deployment_id": candidate.ID,
			"until": "production_verified", "promotion_attempt_id": attemptID, "wait_seconds": 1}, &result)
		if result.DeploymentID != candidate.ID || result.PromotionAttemptID != attemptID || result.Status != want ||
			result.TimedOut != timedOut || result.Pending != timedOut || result.Terminal == timedOut {
			t.Fatalf("MCP wait did not report the expected production state %s: %+v", want, result)
		}
		return result.ProductionVerificationWaitResult
	}
	if useCLI {
		raw, stderr, err := runCLI("release", "wait", candidate.ID, "--for", "ProductionVerified", "--timeout", "1s")
		var result api.ProductionVerificationWaitResult
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 3 || json.Unmarshal(raw, &result) != nil ||
			result.Status != api.PromotionServingPending || !result.TimedOut || result.DeploymentID != candidate.ID ||
			result.PromotionAttemptID != attemptID || productionProbes.Load() != 0 {
			t.Fatalf("CLI incorrectly resolved a pending verification: %s %s (%v)", raw, stderr, err)
		}
		attemptID = result.PromotionAttemptID
		reconnect()
	}
	usePredecessorResponse.Store(true)
	runFreshPromotionVerifier(ctx, server, store)
	if pending := readProof(); pending.Status != api.PromotionServingPending || pending.HTTPStatus != 0 ||
		pending.ObservedDeploymentID != "" || usePredecessorResponse.Load() || productionProbes.Load() != 1 {
		t.Fatalf("HTTP 200 from the predecessor must leave the check pending: %+v", pending)
	}
	if useCLI {
		waitInMCP(api.PromotionServingPending, true)
		if productionProbes.Load() != 1 {
			t.Fatal("waiting in a fresh MCP session started an application GET")
		}
	}
	if operation == previewPromotionWaitSuperseded {
		newer := stage(head, "main", candidate.ID)
		_, err := api.NewClient(customer.URL, key).PatchDeploymentTrafficIfServing(ctx, newer.ID, 100, candidate.ID)
		must(err)
		superseded := waitInMCP(api.PromotionServingSuperseded, false)
		if superseded.CurrentTraffic == nil || soleReleaseEvidenceTarget(superseded.CurrentTraffic) != newer.ID ||
			productionProbes.Load() != 1 {
			t.Fatalf("wait did not stop when %s took traffic: %+v", newer.ID, superseded)
		}
		t.Logf("Wait for %s reported superseded when %s took production traffic before the check completed.", candidate.ID, newer.ID)
		return
	}
	_, err = pool.Exec(ctx, "update deployment_promotion_receipts set production_verify_after = clock_timestamp() where app_id = $1 and attempt_id = $2", parent.ID, attemptID)
	must(err)
	runFreshPromotionVerifier(ctx, server, store)
	proof := readProof()
	postVerifyStatus, postVerifyHTTP := api.PromotionServingVerified, http.StatusOK
	if reviewedFailure {
		postVerifyStatus, postVerifyHTTP = api.PromotionServingFailed, http.StatusInternalServerError
		if !api.ValidPromotionServingRequestID(proof.RequestID) || deployment.ReleaseAction.Tool != "gregale_plan_rollback" ||
			deployment.DiagnoseFailure.Tool != "gregale_get_incident_bundle" {
			t.Fatalf("attributed failure lost diagnostic and guarded rollback actions: %+v", deployment)
		}
	}
	if proof.Status != postVerifyStatus || proof.HTTPStatus != postVerifyHTTP || proof.ObservedDeploymentID != candidate.ID ||
		proof.ExpectedDeploymentID != candidate.ID || proof.ProductionVerificationPath() != "/catalog" {
		t.Fatalf("background verifier did not record the exact production check: %+v", proof)
	}
	waited := waitInMCP(postVerifyStatus, false)
	if waited.ServingVerification == nil || *waited.ServingVerification != proof || productionProbes.Load() != 2 {
		t.Fatalf("MCP did not return the retained exact release proof: %+v", waited)
	}
	if useCLI {
		raw, stderr, err := runCLI("release", "wait", candidate.ID, "--for", "ProductionVerified", "--attempt", attemptID, "--timeout", "5s")
		var result api.ProductionVerificationWaitResult
		if err != nil || json.Unmarshal(raw, &result) != nil || result.Status != api.PromotionServingVerified ||
			result.TimedOut || result.PromotionAttemptID != attemptID || result.ServingVerification == nil ||
			*result.ServingVerification != proof || productionProbes.Load() != 2 {
			t.Fatalf("CLI and MCP wait did not agree: %s %s (%v)", raw, stderr, err)
		}
		t.Logf("CLI wait timed out for %s. Fresh MCP resumed attempt %s and returned the retained HTTP 200 from the exact release.", candidate.ID, attemptID)
	}
	if cli != "" {
		raw, stderr, err := runCLI("release", "timeline", candidate.ID)
		if err != nil {
			t.Fatalf("CLI timeline: %s %s (%v)", raw, stderr, err)
		}
		var timeline api.ReleaseTimeline
		must(json.Unmarshal(raw, &timeline))
		if timeline.Evidence == nil || timeline.Evidence.Promotion == nil || timeline.Evidence.Promotion.Verification == nil ||
			timeline.Evidence.Promotion.Verification.Production == nil || *timeline.Evidence.Promotion.Verification.Production != proof {
			t.Fatalf("CLI timeline and hosted MCP disagreed: %s", raw)
		}
	}
	if reviewedFailure {
		t.Logf("The reviewed FastAPI release %s returned HTTP 500 with diagnostic request %s and guarded rollback review.", candidate.ID, proof.RequestID)
		return
	}
	for range 2 {
		if useCLI {
			data, stderr, err := runCLI("release", "traffic", "promote", "--resume", planID)
			if err != nil {
				t.Fatalf("could not resume the CLI promotion: %s (%v)", stderr, err)
			}
			must(json.Unmarshal(data, &promoted))
		} else {
			call("gregale_promote_deployment", map[string]any{"plan_id": planID}, &promoted)
		}
		if promoted.Verification != proof || productionProbes.Load() != 2 {
			t.Fatalf("resuming promotion changed the retained proof or ran another GET: %+v", promoted.Verification)
		}
	}
	var accepted int
	must(pool.QueryRow(ctx, "select count(*) from deployment_promotion_receipts where deployment_id = $1", candidate.ID).Scan(&accepted))
	consumed, err := store.AgentApproval(ctx, approval.ID)
	must(err)
	if accepted != 1 || consumed.Status != api.AgentApprovalConsumed || consumed.DecidedBy != account.ID {
		t.Fatalf("the promotion did not consume one approval and switch traffic once: accepted %d, approval %+v", accepted, consumed)
	}
	t.Logf("The predecessor's HTTP 200 left plan %s pending. A fresh verifier and MCP session recovered exact proof from %s. Replays retained one promotion and one proof.", planID, candidate.ID)
	must(newPreviewJanitor(store, noopNotifier{}, nil, server.log, true).
		withClock(func() time.Time { return time.Now().Add(state.PRPreviewClosedGrace + time.Minute) }).sweepOnce(ctx))
	if _, err := store.PRPreviewEnvironmentByRoot(ctx, root.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("preview cleanup left the original evidence row online: %v", err)
	}
	github.pr.Store(nil)
	retry := stage(merge, "main", candidate.ID)
	newer := stage(head, "main", candidate.ID)
	wantCode(request(http.MethodPatch, "/v1/deployments/"+newer.ID+"/traffic",
		api.UpdateDeploymentTrafficRequest{TrafficPercent: 100, ExpectedServingDeploymentID: &candidate.ID}, nil), http.StatusOK)

	assertProduction := func(got api.PreviewProductionHandoff) {
		t.Helper()
		c := got.Candidate
		if !got.PreviewRetired || got.ReviewURL != recorded.ReviewURL || c == nil || c.DeploymentID != candidate.ID || c.Evidence == nil ||
			c.Evidence.Promotion == nil || c.Evidence.Promotion.PredecessorDeploymentID != base.ID || c.Evidence.Promotion.Verification == nil ||
			soleReleaseEvidenceTarget(c.Evidence.CurrentTraffic) != newer.ID {
			t.Fatalf("wrong production evidence: %+v", got)
		}
		proof := c.Evidence.Promotion.Verification.Production
		if proof == nil || proof.Status != api.PromotionServingVerified || proof.ObservedDeploymentID != candidate.ID ||
			proof.ExpectedDeploymentID != candidate.ID || proof.HTTPStatus != 200 || got.MergeCommitSHA != merge ||
			got.PreviewDeploymentID != preview.ID || got.PreviewVerifiedAt == nil {
			t.Fatalf("wrong release served: %+v, handoff %+v", proof, got)
		}
	}
	assertProduction(read("tracking_candidate"))

	wantCode(request(http.MethodGet, rootPath+"/production?repository=octo/unrelated", nil, nil), http.StatusNotFound)
	if cli := os.Getenv("GREGALE_TEST_PREVIEW_PRODUCTION_CLI"); cli != "" {
		cmd := exec.CommandContext(ctx, cli, "--non-interactive", "--json", "preview", "show", prURL, "--app", parent.Slug, "--production")
		cmd.Dir = t.TempDir()
		cmd.Env = append(os.Environ(), "GREGALE_API_URL="+customer.URL, "GREGALE_TOKEN="+token)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("preview show: %s (%v)", out, err)
		}
		var view struct {
			Production api.PreviewProductionHandoff `json:"production"`
		}
		must(json.Unmarshal(out, &view))
		assertProduction(view.Production)
	}
	var view struct {
		Production api.PreviewProductionHandoff `json:"production"`
	}
	must(conn.Close())
	conn = connect()
	call("gregale_get_preview", map[string]any{"pull_request_url": prURL, "production": true}, &view)
	assertProduction(view.Production)
	link, err := url.Parse(recorded.ReviewURL)
	must(err)
	sessionID := uuid.NewString()
	_, err = store.CreateSession(ctx, sessionID, account.ID, "192.0.2.11", "production-review-fixture")
	must(err)
	cookie, err := sessions.IssueWithSessionAndBindingHashAndStepUp(sessionID, account.ID, "", time.Now(), false)
	must(err)
	page := request(http.MethodGet, link.Path, nil, map[string]string{"Authorization": "", "Cookie": sessionCookie + "=" + cookie})
	wantCode(page, http.StatusOK)
	for _, want := range []string{candidate.ID, newer.ID, "HTTP 200", "preview has been torn down"} {
		if !strings.Contains(page.Body.String(), want) {
			t.Fatalf("the PR comment link lost %q after cleanup: %s", want, page.Body)
		}
	}
	t.Logf("Private preview %s was verified at %s. Git squash merge %s led to production release %s, authorized by approval %s.", preview.ID, head, merge, candidate.ID, approval.ID)
	t.Logf("After teardown, fresh CLI and hosted MCP sessions and the PR comment link retained HTTP 200 proof for %s. The same-merge retry was %s and %s now serves production.", candidate.ID, retry.ID, newer.ID)
}
