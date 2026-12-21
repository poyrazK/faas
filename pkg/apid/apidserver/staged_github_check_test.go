package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/state"
)

type releaseJobFixture struct {
	GithubdClient
	get func(githubdgrpc.ReleaseJobTarget) (githubdgrpc.ReleaseJob, error)
}

func (f releaseJobFixture) GetReleaseJob(_ context.Context, target githubdgrpc.ReleaseJobTarget) (githubdgrpc.ReleaseJob, error) {
	return f.get(target)
}

func TestStagedGitHubJobGuardsPromotionAndExactResponse(t *testing.T) {
	e := setup(t, api.PlanPro)
	ctx := t.Context()
	const slug = "github-test-gated"
	app, err := e.store.CreateApp(ctx, state.App{AccountID: e.acct.ID, Slug: slug, Type: state.AppTypeApp, RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	check := state.StagedGitHubCheck{Selector: ".github/workflows/ci.yml:tests", Repository: "octo/shop", RepositoryID: 8, InstallationID: 7, Branch: "main"}
	if err := e.store.UpsertGithubInstallBinding(ctx, state.GitHubBinding{AppID: app.ID, AccountID: app.AccountID, BindingID: "fixture",
		InstallID: 7, OwnerID: 6, RepoID: 8, RepoFullName: check.Repository, ProductionBranch: check.Branch}); err != nil {
		t.Fatal(err)
	}
	commit := strings.Repeat("a", 40)
	create := func(percent int, sha string, stages *state.StageState) state.Deployment {
		t.Helper()
		var raw json.RawMessage
		if stages != nil {
			raw, err = json.Marshal(stages)
			if err != nil {
				t.Fatal(err)
			}
		}
		dep, err := e.store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, CommitSHA: sha,
			TrafficPercent: percent, TrafficPercentExplicit: true, RootfsKey: "fixture/rootfs.ext4", StageState: raw})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.store.MarkDeploymentLive(ctx, dep.ID); err != nil {
			t.Fatal(err)
		}
		return dep
	}
	base := create(100, strings.Repeat("b", 40), nil)
	candidate := create(0, commit, &state.StageState{StagedResponsePath: "/healthz", StagedPredecessorID: base.ID, StagedGitHubCheck: &check})
	raw, err := apihostingreceipt.Encode(apihostingreceipt.Receipt{
		SchemaVersion: apihostingreceipt.SchemaVersion, AppID: app.ID, DeploymentID: candidate.ID,
		Profile: frameworkprofile.Profile{Version: frameworkprofile.Version},
		Smoke: apihostingreceipt.SmokeResult{Status: apihostingreceipt.SmokeVerified, Path: "/healthz", DeploymentID: candidate.ID, StatusCode: 200,
			Verification: apihostingreceipt.VerificationHTTPHealth, Authentication: apihostingreceipt.AuthenticationPlatformChallenge},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.UpsertDeploymentHostingReceipt(ctx, candidate.ID, raw); err != nil {
		t.Fatal(err)
	}
	result := githubdgrpc.ReleaseJob{Status: api.GitHubReleaseCheckFailed, RunID: 23, Attempt: 1}
	e.s.githubd = releaseJobFixture{GithubdClient: e.s.githubd, get: func(target githubdgrpc.ReleaseJobTarget) (githubdgrpc.ReleaseJob, error) {
		if target != (githubdgrpc.ReleaseJobTarget{AccountID: app.AccountID, InstallationID: 7, RepositoryID: 8, Repository: "octo/shop",
			Branch: "main", CommitSHA: commit, Selector: check.Selector}) {
			t.Fatalf("looked up the wrong candidate job: %+v", target)
		}
		return result, nil
	}}
	const attempt = "1234567890abcdef1234567890abcdef"
	promote := func(expect int) {
		t.Helper()
		rec := e.do(t, http.MethodPatch, "/v1/deployments/"+candidate.ID+"/traffic",
			api.UpdateDeploymentTrafficRequest{TrafficPercent: 100, ExpectedServingDeploymentID: &base.ID},
			map[string]string{api.DeploymentPromotionAttemptHeader: attempt})
		if rec.Code != expect || expect != http.StatusOK && !strings.Contains(rec.Body.String(), "staged_github_check_required") {
			t.Fatalf("promotion returned %d %s", rec.Code, rec.Body)
		}
	}
	timeline := func() *api.ReleaseEvidence {
		t.Helper()
		rec := e.do(t, http.MethodGet, "/v1/deployments/"+candidate.ID+"/timeline", nil, nil)
		var timeline api.ReleaseTimeline
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &timeline) != nil || timeline.Evidence == nil ||
			timeline.Evidence.Staging == nil || timeline.Evidence.Staging.GitHubCheck == nil {
			t.Fatalf("release timeline returned %d %s", rec.Code, rec.Body)
		}
		return timeline.Evidence
	}
	if _, err := e.store.UpdateDeploymentTraffic(ctx, candidate.ID, 100, base.ID); !errors.Is(err, state.ErrStagedGitHubCheckRequired) {
		t.Fatalf("unattested store write was not blocked: %v", err)
	}
	for _, status := range []string{api.GitHubReleaseCheckFailed, api.GitHubReleaseCheckPending, api.GitHubReleaseCheckUnavailable} {
		result.Status = status
		promote(http.StatusConflict)
		evidence := timeline()
		if g := evidence.Staging.GitHubCheck; g.Status != status || g.CommitSHA != commit || !strings.HasSuffix(g.RunURL, "/23/attempts/1") ||
			soleReleaseEvidenceTarget(evidence.CurrentTraffic) != base.ID || evidence.NextAction == nil || evidence.NextAction.Kind != api.ReleaseActionOpenStagingCheck ||
			evidence.Promotion != nil {
			t.Fatalf("blocked release lost its check, next action or current serving release: %+v (%+v)", evidence, g)
		}
	}
	result.Status, result.Attempt = api.GitHubReleaseCheckPassed, 2
	passed := timeline()
	if passed.NextAction == nil || passed.NextAction.Kind != api.ReleaseActionReviewPromotion || passed.Staging.GitHubCheck.Attempt != 2 {
		t.Fatalf("the passing rerun did not unlock review: %+v", passed)
	}
	// A stale green view must not authorize a write.
	result.Status = api.GitHubReleaseCheckPending
	promote(http.StatusConflict)
	result.Status = api.GitHubReleaseCheckPassed
	promote(http.StatusOK)
	e.s.servingPromotionProbe = func(_ context.Context, appSlug, _, path string) (routeprobe.ServingResult, error) {
		if appSlug != slug || path != "/healthz" {
			t.Fatalf("unexpected production verification target %s%s", appSlug, path)
		}
		current, err := e.store.LiveDeploymentForScope(ctx, app.ID, api.DefaultEnvScope)
		if err != nil || current.ID != candidate.ID || current.TrafficPercent != 100 {
			t.Fatalf("promotion selected the wrong release: %+v (%v)", current, err)
		}
		return routeprobe.ServingResult{URL: "https://" + slug + ".gregale.app" + path, HTTPStatus: 200, DeploymentID: current.ID}, nil
	}
	rec := e.do(t, http.MethodPost, "/v1/apps/"+slug+"/deployment-promotions/"+attempt+"/verify", api.PromotionServingVerificationRequest{}, nil)
	var verified api.PromotionServingVerification
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &verified) != nil || verified.ObservedDeploymentID != candidate.ID ||
		verified.Status != api.PromotionServingVerified || verified.HTTPStatus != 200 {
		t.Fatalf("exact production verification returned %d %s", rec.Code, rec.Body)
	}
}
