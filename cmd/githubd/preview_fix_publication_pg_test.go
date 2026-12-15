//go:build !no_pg

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/verifycontract"
)

func TestPreviewFixPublicationUpdatesExistingCheck(t *testing.T) {
	t.Run("retry same check", func(t *testing.T) { testPreviewFixPublication(t, false, false, false, previewPublicationFixtures(t)) })
	t.Run("head moves before publication", func(t *testing.T) { testPreviewFixPublication(t, true, false, false, previewPublicationFixtures(t)) })
}

func TestPreviewBuildFixPublicationUpdatesExistingCheck(t *testing.T) {
	t.Run("retry same check", func(t *testing.T) {
		testPreviewFixPublication(t, false, false, false, previewBuildPublicationFixtures(t))
	})
	t.Run("head moves before publication", func(t *testing.T) {
		testPreviewFixPublication(t, true, false, false, previewBuildPublicationFixtures(t))
	})
}

func TestApprovedPreviewFixPublishesInBackground(t *testing.T) {
	t.Run("HTTP check retries automatically", func(t *testing.T) {
		testPreviewFixPublication(t, false, true, false, previewPublicationFixtures(t))
	})
	t.Run("build check retries automatically", func(t *testing.T) {
		testPreviewFixPublication(t, false, true, false, previewBuildPublicationFixtures(t))
	})
	t.Run("head moves before the GitHub write", func(t *testing.T) {
		testPreviewFixPublication(t, true, true, false, previewBuildPublicationFixtures(t))
	})
}

func TestMultiWorkloadPreviewFixPublishesOnFailedCheck(t *testing.T) {
	testPreviewFixPublication(t, false, true, true, previewBuildPublicationFixtures(t))
}

func TestPreviewBuildRepairGitHubCheckLink(t *testing.T) {
	if os.Getenv("GREGALE_TEST_PREVIEW_BUILD_CHECK_LINK") == "" {
		t.Skip("set GREGALE_TEST_PREVIEW_BUILD_CHECK_LINK to export the link for the TypeScript fixture")
	}
	testPreviewFixPublication(t, false, false, os.Getenv("GREGALE_TEST_PREVIEW_FIX_MULTI") == "1", previewBuildPublicationFixtures(t)[:1])
}

func testPreviewFixPublication(t *testing.T, moveBeforeWrite, automatic, multi bool, fixtures []api.DeploymentResponse) {
	ctx := t.Context()
	pool := pgtest.OpenMigrated(t)
	store := state.NewPgStore(pool)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(db.MigrateUp(ctx, pool))
	account, err := store.CreateAccount(ctx, "fix-publication@example.test", api.PlanPro)
	must(err)
	const repo = "octo/shop"
	const pr, install = 42, 42
	must(store.UpsertGitHubInstall(ctx, state.GitHubInstall{AccountID: account.ID, InstallationID: install,
		AuditGithubLogin: "editor", SealedToken: []byte("fixture"), TokenExpiresAt: time.Now().Add(time.Hour)}))
	parentSlug := "check-api"
	buildRepair := fixtures[0].BuildID != ""
	if buildRepair {
		parentSlug = "build-api"
	}
	if multi {
		parentSlug = "build-web"
	}
	parent, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: parentSlug, Type: state.AppTypeApp, RAMMB: 128, Status: state.AppActive})
	must(err)
	must(store.UpsertGithubInstallBinding(ctx, state.GitHubBinding{AccountID: account.ID, AppID: parent.ID,
		BindingID: "fix-publication", InstallID: install, RepoFullName: repo, ProductionBranch: "main"}))
	slug, err := api.PRPreviewSlug(parent.Slug, pr)
	must(err)
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: slug, Type: state.AppTypeApp, RAMMB: 128,
		PreviewOfSlug: parent.Slug, PreviewPrNumber: pr, PreviewPrState: state.PreviewPrStateOpen, Status: state.AppActive})
	must(err)
	created := make([]state.Deployment, 0, len(fixtures))
	for i, fixture := range fixtures {
		status := []state.DeploymentStatus{state.DeployFailed, state.DeployLive, state.DeployPending}[i]
		var stages map[string]json.RawMessage
		must(json.Unmarshal(fixture.StageState, &stages))
		delete(stages, "preview_fix_failed_deployment_id")
		delete(stages, "preview_fix_publication")
		stageState, err := json.Marshal(stages)
		must(err)
		_, err = pool.Exec(ctx, `insert into deployments (id, app_id, image_digest, kind, status, commit_sha, pr_number, revision, stage_state)
			values ($1, $2, 'sha256:preview-fixture', 'preview', $3, $4, $5, $6, $7)`,
			fixture.ID, app.ID, status, fixture.CommitSHA, pr, i+1, stageState)
		must(err)
		d, err := store.DeploymentByID(ctx, fixture.ID)
		must(err)
		if buildRepair {
			var version string
			if fixture.BuildPlan != nil {
				version = fixture.BuildPlan.Version
			}
			profile, err := json.Marshal(frameworkprofile.Profile{Version: frameworkprofile.Version, Framework: "node", FrameworkVer: version})
			must(err)
			buildStatus := []state.BuildStatus{state.BuildFailed, state.BuildSucceeded, state.BuildQueued}[i]
			_, err = pool.Exec(ctx, `insert into builds (id, deployment_id, kind, source_bytes, status) values ($1, $2, 'railpack', 1, $3)`,
				fixture.BuildID, d.ID, buildStatus)
			must(err)
			_, err = pool.Exec(ctx, `update deployments set build_id = $2, source_url = $3, source_root = $4,
				inferred_profile = $5, error = nullif($6, ''), error_code = nullif($7, '') where id = $1`,
				d.ID, fixture.BuildID, fixture.SourceURL, fixture.SourceRoot, profile, fixture.Error, fixture.ErrorCode)
			must(err)
			created = append(created, d)
			continue
		}
		receipt, err := apihostingreceipt.Decode(fixture.APIHostingReceipt)
		must(err)
		receipt.DeploymentID, receipt.AppID, receipt.Smoke.DeploymentID = d.ID, app.ID, d.ID
		raw, err := apihostingreceipt.Encode(receipt)
		must(err)
		_, err = store.UpsertDeploymentHostingReceipt(ctx, d.ID, raw)
		must(err)
		created = append(created, d)
	}
	before := created[0]
	set := state.PRPreviewSet{InstallationID: install, RepoFullName: repo, PRNumber: pr, CommitSHA: before.CommitSHA, RootAppID: app.ID, MemberAppIDs: []string{app.ID}}
	if multi {
		apiParent, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "fixture-api", Type: state.AppTypeApp,
			RAMMB: 128, Status: state.AppActive})
		must(err)
		apiPreview, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "pr-42-fixture-api", Type: state.AppTypeApp,
			PreviewOfSlug: apiParent.Slug, PreviewPrNumber: pr, PreviewPrState: state.PreviewPrStateOpen, RAMMB: 128, Status: state.AppActive})
		must(err)
		set.RootAppID = apiPreview.ID
		set.MemberAppIDs = []string{apiPreview.ID, app.ID}
		for i, d := range created {
			status := []state.DeploymentStatus{state.DeployLive, state.DeployFailed, state.DeployPending}[i]
			_, err := pool.Exec(ctx, `insert into deployments (id, app_id, image_digest, kind, status, commit_sha, pr_number, revision)
				values ($1, $2, 'sha256:fixture-api', 'preview', $3, $4, $5, $6)`,
				uuid.NewString(), apiPreview.ID, status, d.CommitSHA, pr, i+1)
			must(err)
		}
	}
	must(store.PutPRPreviewSet(ctx, set))

	var mu sync.Mutex
	remoteHead := before.CommitSHA
	remoteRuns := map[int64]productionCheckRun{}
	var checkCalls []string
	transientFailure := true
	nextDeployment := 800
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer fixture-token" || !strings.HasPrefix(r.URL.Path, "/repos/"+repo+"/") {
			t.Errorf("unexpected GitHub target %s", r.URL.Path)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		path := strings.TrimPrefix(r.URL.Path, "/repos/"+repo)
		switch {
		case r.Method == http.MethodGet && path == "/pulls/42":
			_ = json.NewEncoder(w).Encode(map[string]any{"number": pr, "state": "open", "head": map[string]any{
				"sha": remoteHead, "repo": map[string]string{"full_name": repo}}})
		case r.Method == http.MethodGet && path == "/deployments":
			_, _ = w.Write([]byte("[]"))
		case r.Method == http.MethodPost && path == "/deployments":
			nextDeployment++
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]int{"id": nextDeployment})
		case r.Method == http.MethodPost && strings.HasSuffix(path, "/statuses"):
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodPost && path == "/check-runs":
			var run productionCheckRun
			if err := json.NewDecoder(r.Body).Decode(&run); err != nil {
				t.Error(err)
			}
			run.ID = int64(701 + len(remoteRuns))
			remoteRuns[run.ID] = run
			checkCalls = append(checkCalls, "POST "+path)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(run)
		case r.Method == http.MethodPatch && strings.HasPrefix(path, "/check-runs/"):
			checkCalls = append(checkCalls, "PATCH "+path)
			if transientFailure {
				transientFailure = false
				http.Error(w, "fixture temporary provider failure", http.StatusBadGateway)
				return
			}
			id, _ := strconv.ParseInt(strings.TrimPrefix(path, "/check-runs/"), 10, 64)
			run, exists := remoteRuns[id]
			if !exists || json.NewDecoder(r.Body).Decode(&run) != nil {
				t.Error("PATCH did not address an existing GitHub check")
			}
			remoteRuns[id] = run
			_ = json.NewEncoder(w).Encode(run)
		case path == "/issues/42/comments":
			w.WriteHeader(http.StatusForbidden)
		default:
			t.Errorf("unexpected GitHub call %s %s", r.Method, path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(remote.Close)
	base, err := url.Parse(remote.URL)
	must(err)
	checkStore := githubd.NewPGWebhookDeliveryStore(pool)
	checks := &githubd.ChecksAPI{Tokens: githubd.NewTokenCache(productionCheckToken{}, time.Minute),
		HTTP: productionCheckHTTP{client: remote.Client(), server: base}, CheckRuns: checkStore, Deployments: checkStore}
	fixCheckID := int64(701)
	if buildRepair {
		must(syncDeploymentCheck(ctx, pool, checks, before.ID))
		mu.Lock()
		failedCheck := remoteRuns[701]
		checkCalls = nil
		mu.Unlock()
		link := api.PreviewDeploymentReviewURL(githubd.PlatformDomain(), slug, before.ID)
		if failedCheck.HeadSHA != before.CommitSHA || !strings.Contains(failedCheck.Output.Summary, "npm run build` exited 2") ||
			!strings.Contains(failedCheck.Output.Summary, "[Start repair]("+link+")") {
			t.Fatalf("failed check did not link to the exact build: %+v", failedCheck)
		}
		if len(fixtures) == 1 {
			must(os.WriteFile(os.Getenv("GREGALE_TEST_PREVIEW_BUILD_CHECK_LINK"), []byte(link), 0600))
			return
		}
		fixCheckID++
	}
	fix, newer := created[1], created[2]
	set.CommitSHA = fix.CommitSHA
	mu.Lock()
	remoteHead = fix.CommitSHA
	mu.Unlock()
	must(store.PutPRPreviewSet(ctx, set))
	approved := state.PRPreviewFixTrack{AppID: app.ID, FailedDeploymentID: before.ID, FixCommitSHA: fix.CommitSHA}
	if automatic {
		plain, err := store.TrackPRPreviewFix(ctx, approved)
		must(err)
		if plain.FixDeploymentID != fix.ID || plain.PublicationStatus != "" {
			t.Fatalf("tracking a fix changed publication status: %+v", plain)
		}
		approved.PublicationStatus = api.PreviewFixPublicationWaiting
		track, err := store.TrackPRPreviewFix(ctx, approved)
		must(err)
		if track.FixDeploymentID != fix.ID || track.PublicationStatus != api.PreviewFixPublicationWaiting {
			t.Fatalf("approval did not keep the pinned deployment: %+v", track)
		}
		must(store.ReconcileApprovedPRPreviewFixPublications(ctx, 24))
		track, err = store.PRPreviewFixTrack(ctx, app.ID, before.ID, fix.CommitSHA)
		must(err)
		if track.PublicationStatus != api.PreviewFixPublicationWaiting {
			t.Fatalf("publication did not wait for the existing check: %+v", track)
		}
		// Move the retry lease instead of sleeping for the next worker pass.
		_, err = pool.Exec(ctx, "update pr_preview_fix_tracks set publication_next_attempt_at = now() where app_id = $1", app.ID)
		must(err)
	}
	must(syncDeploymentCheck(ctx, pool, checks, fix.ID))
	_, err = pool.Exec(ctx, "update github_check_updates set status = 'succeeded'")
	must(err)
	req := apihostingreceipt.PreviewFixRequest{FailedDeploymentID: before.ID, FixCommitSHA: fix.CommitSHA, FixDeploymentID: fix.ID}
	outbox := githubd.NewPGCheckUpdateStore(pool)
	checkURL := fmt.Sprintf("https://github.com/octo/shop/runs/%d", fixCheckID)
	verdict := "HTTP 503 → 200"
	if buildRepair {
		verdict = "Build fix verified (npm run build exited 2 → build completed)"
	}
	readReceipt := func(want string) state.Deployment {
		t.Helper()
		d, err := store.DeploymentByID(ctx, fix.ID)
		must(err)
		receipt := apihostingreceipt.ReadPreviewFixPublication(d.StageState, before.ID)
		if receipt == nil || receipt.Status != want {
			t.Fatalf("publication receipt = %+v, want %s", receipt, want)
		}
		if want == apihostingreceipt.PreviewFixPublicationPublished {
			if receipt.GitHubCheckURL != checkURL || receipt.PublishedAt == nil {
				t.Fatalf("invalid acknowledgment: %+v", receipt)
			}
		} else if receipt.GitHubCheckURL != "" || receipt.PublishedAt != nil {
			t.Fatalf("unconfirmed receipt contained an acknowledgment: %+v", receipt)
		}
		return d
	}
	claim := func() githubd.CheckUpdate {
		t.Helper()
		work, err := outbox.Claim(ctx)
		must(err)
		if work.DeploymentID != fix.ID {
			t.Fatalf("published work selected %s, want %s", work.DeploymentID, fix.ID)
		}
		return work
	}
	submit := func() {
		t.Helper()
		if !automatic {
			must(store.RecordPRPreviewFixPublication(ctx, account.ID, set, req))
			return
		}
		must(store.ReconcileApprovedPRPreviewFixPublications(ctx, 24))
		track, err := store.TrackPRPreviewFix(ctx, approved)
		must(err)
		if track.PublicationStatus != state.PRPreviewFixPublicationRecorded {
			t.Fatalf("publication did not hand off to the check worker: %+v", track)
		}
	}
	submit()
	firstAttempt := readReceipt(apihostingreceipt.PreviewFixPublicationQueued)
	work := claim()
	submit()
	if _, err := outbox.Claim(ctx); !errors.Is(err, githubd.ErrNoCheckUpdate) {
		t.Fatalf("duplicate submission created work: %v", err)
	}
	if moveBeforeWrite {
		mu.Lock()
		remoteHead = newer.CommitSHA
		mu.Unlock()
		must(syncDeploymentCheck(ctx, pool, checks, work.DeploymentID))
		must(outbox.Complete(ctx, work))
		readReceipt(apihostingreceipt.PreviewFixPublicationSuperseded)
		if err := store.RecordPRPreviewFixPublication(ctx, account.ID, set, req); !errors.Is(err, state.ErrConflict) {
			t.Fatalf("retry after GitHub head changed = %v", err)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(checkCalls) != 1 || strings.Contains(remoteRuns[fixCheckID].Output.Summary, verdict) {
			t.Fatalf("a moved head published the comparison: %v", checkCalls)
		}
		return
	}
	writeErr := syncDeploymentCheck(ctx, pool, checks, work.DeploymentID)
	if writeErr == nil {
		t.Fatal("transient provider failure was acknowledged")
	}
	retryAt := time.Now().Add(time.Minute)
	if automatic {
		retryAt = time.Now()
	}
	must(outbox.Fail(ctx, work, writeErr.Error(), retryAt, false))
	readReceipt(apihostingreceipt.PreviewFixPublicationRetry)
	if !automatic {
		submit()
		retried := readReceipt(apihostingreceipt.PreviewFixPublicationQueued)
		if firstAttempt.PreviewFixPublicationAttemptID() == retried.PreviewFixPublicationAttemptID() {
			t.Fatal("retry reused the old attempt identity")
		}
		must(store.FinishPRPreviewFixPublication(ctx, fix.ID, before.ID, firstAttempt.PreviewFixPublicationAttemptID(),
			apihostingreceipt.PreviewFixPublicationPublished, checkURL))
		readReceipt(apihostingreceipt.PreviewFixPublicationQueued)
	}
	work = claim()
	must(syncDeploymentCheck(ctx, pool, checks, work.DeploymentID))
	must(outbox.Complete(ctx, work))
	readReceipt(apihostingreceipt.PreviewFixPublicationPublished)
	submit()
	if _, err := outbox.Claim(ctx); !errors.Is(err, githubd.ErrNoCheckUpdate) {
		t.Fatalf("confirmed publication queued more work: %v", err)
	}
	mu.Lock()
	published := remoteRuns[fixCheckID]
	retryCalls := strings.Join(checkCalls, ",")
	remoteHead = newer.CommitSHA
	mu.Unlock()
	expected := apihostingreceipt.PreviewFixReviewURL(githubd.PlatformDomain(), slug, before.ID, fix.ID)
	commits := fmt.Sprintf("`%.12s` → `%.12s`", before.CommitSHA, fix.CommitSHA)
	expectedCalls := fmt.Sprintf("POST /check-runs,PATCH /check-runs/%d,PATCH /check-runs/%d", fixCheckID, fixCheckID)
	if retryCalls != expectedCalls ||
		!strings.Contains(published.Output.Summary, verdict) || !strings.Contains(published.Output.Summary, expected) ||
		!strings.Contains(published.Output.Summary, commits) ||
		strings.Contains(published.Output.Summary, "/ready") || published.HeadSHA != fix.CommitSHA {
		t.Fatalf("wrong publication or retry: %s, %s", retryCalls, published.Output.Summary)
	}
	if multi && (published.Conclusion != "failure" || !strings.Contains(published.Output.Summary, "fixture-api") ||
		!strings.Contains(published.Output.Summary, parentSlug)) {
		t.Fatalf("a verified workload replaced the failed aggregate result: %+v", published)
	}
	// GitHub can move ahead of the recorded webhook state.
	must(syncDeploymentCheck(ctx, pool, checks, fix.ID))
	set.CommitSHA = newer.CommitSHA
	must(store.PutPRPreviewSet(ctx, set))
	must(store.UpdateDeploymentStatus(ctx, fix.ID, state.DeploySuperseded, ""))
	_, err = pool.Exec(ctx, "update deployments set status = 'live' where id = $1", newer.ID)
	must(err)
	must(syncDeploymentCheck(ctx, pool, checks, fix.ID))
	must(syncDeploymentCheck(ctx, pool, checks, newer.ID))
	readReceipt(apihostingreceipt.PreviewFixPublicationPublished)
	changed := apihostingreceipt.PreviewFixRequest{FailedDeploymentID: before.ID, FixCommitSHA: newer.CommitSHA, FixDeploymentID: newer.ID}
	if err := store.RecordPRPreviewFixPublication(ctx, account.ID, set, changed); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("changed check publication = %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	current := remoteRuns[fixCheckID+1]
	if len(checkCalls) != 4 || remoteRuns[fixCheckID] != published || current.HeadSHA != newer.CommitSHA ||
		(!buildRepair && !strings.Contains(current.Output.Summary, "HTTP 200")) || strings.Contains(current.Output.Summary, verdict) ||
		strings.Contains(current.Output.Summary, expected) {
		t.Fatalf("new head changed the published check: %v %+v", checkCalls, remoteRuns)
	}
	t.Logf("The existing GitHub check was patched twice and kept the exact comparison after the PR advanced")
}

func previewBuildPublicationFixtures(t *testing.T) []api.DeploymentResponse {
	t.Helper()
	if path := os.Getenv("GREGALE_TEST_PREVIEW_BUILD_PUBLICATION_RECEIPTS"); path != "" {
		raw, err := os.ReadFile(path)
		var fixtures []api.DeploymentResponse
		if err != nil || json.Unmarshal(raw, &fixtures) != nil || (len(fixtures) != 1 && len(fixtures) != 3) {
			t.Fatalf("could not load the TypeScript build receipts: %v", err)
		}
		return fixtures
	}
	out := make([]api.DeploymentResponse, 3)
	for i := range out {
		head := strings.Repeat(fmt.Sprintf("%x", i+10), 40)
		out[i] = api.DeploymentResponse{ID: uuid.NewString(), BuildID: uuid.NewString(), CommitSHA: head,
			SourceURL: "https://codeload.github.com/octo/shop/tar.gz/" + head, SourceRoot: "services/api",
			StageState: json.RawMessage(`{"current":"image_build","history":[]}`)}
	}
	out[0].ErrorCode = api.CodeBuildFailed
	out[0].Error = `process "/bin/sh -c npm run build" did not complete successfully: exit code: 2`
	out[1].StageState = json.RawMessage(`{"current":"","history":[{"name":"image_build","status":"completed"}]}`)
	return out
}

func previewPublicationFixtures(t *testing.T) []api.DeploymentResponse {
	t.Helper()
	if path := os.Getenv("GREGALE_TEST_PREVIEW_PUBLICATION_RECEIPTS"); path != "" {
		raw, err := os.ReadFile(path)
		var fixtures []api.DeploymentResponse
		if err != nil || json.Unmarshal(raw, &fixtures) != nil || len(fixtures) != 3 {
			t.Fatalf("could not load the three FastAPI receipts: %v", err)
		}
		t.Log("Loaded three exact-release receipts from the private FastAPI run")
		return fixtures
	}
	out := make([]api.DeploymentResponse, 0, 3)
	for i, code := range []int{503, 200, 200} {
		id, appID := uuid.NewString(), uuid.NewString()
		head := strings.Repeat(fmt.Sprintf("%x", i+10), 40)
		path, digest := "/ready", strings.Repeat("d", 64)
		if i == 2 {
			path, digest = "/alternate-ready", strings.Repeat("e", 64)
		}
		outcome, smoke := verifycontract.StatusPassed, apihostingreceipt.SmokeVerified
		if i == 0 {
			outcome, smoke = verifycontract.StatusFailed, apihostingreceipt.SmokeFailed
		}
		raw, err := apihostingreceipt.Encode(apihostingreceipt.Receipt{
			SchemaVersion: apihostingreceipt.SchemaVersion, AppID: appID, DeploymentID: id,
			Source: apihostingreceipt.Source{Kind: "preview", CommitSHA: head}, Profile: frameworkprofile.Profile{Version: "1"},
			Smoke: apihostingreceipt.SmokeResult{Status: smoke, DeploymentID: id, Authentication: apihostingreceipt.AuthenticationPlatformChallenge,
				PreviewResponseCheck: &apihostingreceipt.PreviewResponseCheck{Name: "ready", Path: path, CheckedAt: time.Now()},
				VerificationContract: &verifycontract.Report{Environment: verifycontract.EnvironmentNonProduction, Status: outcome, ContractSHA256: digest,
					Checks: []verifycontract.CheckResult{{Name: "ready", Kind: verifycontract.KindHTTP, Required: true, Status: outcome, HTTPStatus: code}}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		stages, _ := json.Marshal(state.StageState{PreviewResponseContractSHA: digest})
		out = append(out, api.DeploymentResponse{ID: id, AppID: appID, CommitSHA: head, StageState: stages, APIHostingReceipt: raw})
	}
	return out
}
