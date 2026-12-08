package apidserver

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/state"
)

type automaticPromotionGitHubFixture struct {
	GithubdClient
	head        string
	checkStatus string
}

func (f *automaticPromotionGitHubFixture) GetBranchHead(_ context.Context, _ string, _ int64, _, _ string) (string, bool, error) {
	return f.head, true, nil
}

func (f *automaticPromotionGitHubFixture) GetReleaseJob(_ context.Context, target githubdgrpc.ReleaseJobTarget) (githubdgrpc.ReleaseJob, error) {
	return githubdgrpc.ReleaseJob{Status: f.checkStatus, RunID: 2026, Attempt: 2}, nil
}

func TestAutomaticPromotionUsesOrganizationEligibility(t *testing.T) {
	e := setup(t, api.PlanFree)
	ctx := t.Context()
	org, err := e.store.CreateOrg(ctx, state.Org{Slug: "automation-team", Plan: api.PlanFree})
	if err != nil || !org.ResourceOwnershipEnabled {
		t.Fatalf("expected an organization resource owner: %+v (%v)", org, err)
	}
	app, err := e.store.CreateApp(ctx, state.App{AccountID: e.acct.ID, OrgID: org.ID,
		Slug: "automatic-team-api", Type: state.AppTypeApp, Status: state.AppActive, RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.UpdateAccountStatus(ctx, e.acct.ID, state.AccountPastDue); err != nil {
		t.Fatal(err)
	}
	staged, err := e.store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindGitHub,
		CommitSHA: strings.Repeat("a", 40), Scope: api.DefaultEnvScope, TrafficPercentExplicit: true,
		StageState: json.RawMessage(`{"staged_response_path":"/healthz"}`)})
	if err != nil {
		t.Fatal(err)
	}
	got := e.s.checkReleaseAutomationCandidate(ctx, e.store, state.ReleaseAutomationClaim{AppID: app.ID})
	if got.DeploymentID != staged.ID || got.Blocker != "staged_response_not_verified" {
		t.Fatalf("expected the active organization's candidate to reach staged verification: %+v", got)
	}
}

func TestAutomaticStagedPromotionResumesVerificationAndPausesOnRollback(t *testing.T) {
	e := setup(t, api.PlanPro)
	ctx := t.Context()
	app, err := e.store.CreateApp(ctx, state.App{AccountID: e.acct.ID, Slug: "automatic-fastapi", Type: state.AppTypeApp, Status: state.AppActive, RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	check := state.StagedGitHubCheck{Selector: ".github/workflows/ci.yml:tests", Repository: "octo/shop", RepositoryID: 8, InstallationID: 7, Branch: "main"}
	if err := e.store.UpsertGithubInstallBinding(ctx, state.GitHubBinding{AppID: app.ID, AccountID: app.AccountID, BindingID: "automatic", InstallID: 7, OwnerID: 6,
		RepoID: 8, RepoFullName: check.Repository, ProductionBranch: check.Branch}); err != nil {
		t.Fatal(err)
	}

	create := func(percent int, commit, predecessor string) state.Deployment {
		t.Helper()
		input := state.Deployment{AppID: app.ID, Kind: state.DeploymentKindGitHub, CommitSHA: commit, SourceURL: "github://octo/shop@" + commit,
			GitHubSourceRef: "main", GitHubInstallationID: 7, Scope: api.DefaultEnvScope, TrafficPercent: percent, TrafficPercentExplicit: true,
			ImageDigest: "sha256:" + strings.Repeat("1", 64), RootfsKey: "fixture/rootfs.ext4"}
		if predecessor != "" {
			input.StageState, err = json.Marshal(state.StageState{StagedResponsePath: "/healthz", StagedPredecessorID: predecessor, StagedGitHubCheck: &check})
			if err != nil {
				t.Fatal(err)
			}
		}
		d, err := e.store.CreateDeployment(ctx, input)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.store.MarkDeploymentLive(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
		if predecessor != "" {
			raw, err := apihostingreceipt.Encode(apihostingreceipt.Receipt{
				SchemaVersion: apihostingreceipt.SchemaVersion, AppID: app.ID, DeploymentID: d.ID,
				Profile: frameworkprofile.Profile{Version: frameworkprofile.Version},
				Smoke: apihostingreceipt.SmokeResult{Status: apihostingreceipt.SmokeVerified, Path: "/healthz", DeploymentID: d.ID, StatusCode: 200,
					Verification: apihostingreceipt.VerificationHTTPHealth, Authentication: apihostingreceipt.AuthenticationPlatformChallenge},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.store.UpsertDeploymentHostingReceipt(ctx, d.ID, raw); err != nil {
				t.Fatal(err)
			}
		}
		return d
	}
	commit := strings.Repeat("a", 40)
	base := create(100, strings.Repeat("0", 40), "")
	path := "/v1/apps/" + app.Slug + "/release-automation"
	readPolicy := func() api.ReleaseAutomation {
		t.Helper()
		w := e.do(t, http.MethodGet, path, nil, nil)
		var policy api.ReleaseAutomation
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &policy) != nil {
			t.Fatalf("release automation returned %d %s", w.Code, w.Body)
		}
		return policy
	}
	if got := readPolicy(); got.Mode != api.ReleaseAutomationDisabled {
		t.Fatalf("implicit opt-in: %+v", got)
	}
	enabled, generation := true, int64(0)
	w := e.do(t, http.MethodPut, path, api.SetReleaseAutomationRequest{Enabled: &enabled, ExpectedGeneration: &generation}, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", w.Code, w.Body)
	}
	candidate := create(0, commit, base.ID)
	gh := &automaticPromotionGitHubFixture{GithubdClient: e.s.githubd, head: commit, checkStatus: api.GitHubReleaseCheckFailed}
	e.s.githubd = gh
	assertServing := func(want string) {
		t.Helper()
		d, err := e.store.LiveDeploymentForScope(ctx, app.ID, api.DefaultEnvScope)
		if err != nil || d.ID != want || d.TrafficPercent != 100 {
			t.Fatalf("want %s at 100%%, got %+v (%v)", want, d, err)
		}
	}
	runCheck := func() api.ReleaseAutomation {
		t.Helper()
		claims, err := e.store.ClaimReleaseAutomation(ctx, time.Now().Add(time.Minute), 1)
		if err != nil || len(claims) != 1 {
			t.Fatalf("claim: %v (%v)", claims, err)
		}
		checkCtx, disconnect := context.WithCancel(ctx)
		result := e.s.checkReleaseAutomationCandidate(checkCtx, e.store, claims[0])
		disconnect()
		if err := e.store.CompleteReleaseAutomationCheck(ctx, claims[0], result, time.Now().Add(-time.Second)); err != nil {
			t.Fatal(err)
		}
		return result
	}
	if got := runCheck(); got.Blocker != "staged_github_check_required" {
		t.Fatalf("failed check: %+v", got)
	}
	assertServing(base.ID)
	gh.checkStatus = api.GitHubReleaseCheckPassed
	now := time.Now()
	started := now.Add(-time.Minute)
	freeze, err := e.store.CreateReleaseFreeze(ctx, state.ReleaseFreeze{AccountID: app.AccountID, AppID: app.ID,
		Kind: state.ReleaseFreezeWindow, StartsAt: &started, Reason: "freeze production test", CreatedBy: "fixture"}, 10, now)
	if err != nil {
		t.Fatal(err)
	}
	if got := runCheck(); got.Blocker != api.CodeReleaseFrozen {
		t.Fatalf("active production freeze did not hold the candidate: %+v", got)
	}
	assertServing(base.ID)
	if _, err := e.store.LiftReleaseFreeze(ctx, freeze.Owner(), freeze.ID, "fixture", time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := runCheck(); got.Phase != "verifying" || got.DeploymentID != candidate.ID {
		t.Fatalf("passing rerun: %+v", got)
	}
	assertServing(candidate.ID)
	receipt, err := e.store.LatestDefaultDeploymentPromotion(ctx, app.ID, candidate.ID)
	if err != nil || !receipt.Automatic || receipt.ServingVerification != nil {
		t.Fatalf("durable cutover receipt: %+v (%v)", receipt, err)
	}
	e.s.servingPromotionProbe = func(_ context.Context, slug, _, path string) (routeprobe.ServingResult, error) {
		assertServing(candidate.ID)
		if slug != app.Slug || path != "/healthz" {
			t.Fatalf("wrong verification target %s%s", slug, path)
		}
		return routeprobe.ServingResult{DeploymentID: candidate.ID, HTTPStatus: 200, URL: "https://" + slug + ".gregale.app" + path}, nil
	}
	// The first check's context is canceled and its process has no private
	// continuation. A fresh pass finds work via the durable acceptance receipt.
	e.s.verifyAutomaticPromotions(ctx, e.store)
	w = e.do(t, http.MethodGet, "/v1/deployments/"+candidate.ID+"/timeline", nil, nil)
	var timeline api.ReleaseTimeline
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &timeline) != nil ||
		timeline.Evidence == nil || timeline.Evidence.Automation == nil || timeline.Evidence.Automation.Phase != "verified" ||
		timeline.Evidence.Promotion == nil || timeline.Evidence.Promotion.Verification == nil || timeline.Evidence.Promotion.Verification.Production == nil {
		t.Fatalf("release could not recover the automatic verification: %d %s", w.Code, w.Body)
	}
	proof := timeline.Evidence.Promotion.Verification.Production
	if proof.ObservedDeploymentID != candidate.ID || proof.HTTPStatus != 200 {
		t.Fatalf("wrong proof: %+v", proof)
	}

	other := create(0, strings.Repeat("b", 40), candidate.ID)
	gh.head = strings.Repeat("c", 40)
	if got := runCheck(); got.Phase != "superseded" || got.DeploymentID != other.ID {
		t.Fatalf("stale branch: %+v", got)
	}
	assertServing(candidate.ID)
	w = e.do(t, http.MethodPost, "/v1/apps/"+app.Slug+"/rollback", api.RollbackRequest{TargetDeploymentID: &base.ID, ExpectedCurrentDeploymentID: &candidate.ID, Reason: "restore prior production"}, nil)
	var rollback api.DeploymentResponse
	if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &rollback) != nil || rollback.RollbackOperation == nil {
		t.Fatalf("rollback: %d %s", w.Code, w.Body)
	}
	paused := readPolicy()
	if paused.Mode != api.ReleaseAutomationPaused || paused.Blocker != "rollback" {
		t.Fatalf("rollback failed to pause policy: %+v", paused)
	}
	if claims, err := e.store.ClaimReleaseAutomation(ctx, time.Now().Add(time.Minute), 1); err != nil || len(claims) != 0 {
		t.Fatalf("paused work was claimable: %v (%v)", claims, err)
	}
	w = e.do(t, http.MethodPut, path, api.SetReleaseAutomationRequest{Enabled: &enabled, ExpectedGeneration: &paused.Generation}, nil)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "release_automation_rollback_pending") {
		t.Fatalf("resumed during rollback: %d %s", w.Code, w.Body)
	}
	if err := e.store.MarkDeploymentLive(ctx, base.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.s.checkedRollbackSweep(ctx); err != nil {
		t.Fatal(err)
	}
	assertServing(base.ID)
	gh.head = other.CommitSHA
	if claims, err := e.store.ClaimReleaseAutomation(ctx, time.Now().Add(time.Minute), 1); err != nil || len(claims) != 0 {
		t.Fatalf("restored production could be replaced while paused: %v (%v)", claims, err)
	}
	w = e.do(t, http.MethodPut, path, api.SetReleaseAutomationRequest{Enabled: &enabled, ExpectedGeneration: &paused.Generation}, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("explicit resume: %d %s", w.Code, w.Body)
	}
	if got := runCheck(); got.Phase != "waiting_for_release" {
		t.Fatalf("resume queued an older staged release: %+v", got)
	}
	assertServing(base.ID)
}
