//go:build !no_pg

package apidserver

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/oidc"
	"github.com/onebox-faas/faas/pkg/state"
)

const stagedRecoveryRepository = "octo/promotion"

type stagedRecoveryFixture struct {
	server          *server
	account         state.Account
	app             state.App
	base, candidate state.Deployment
	client          *api.Client
}

func stagedRecoveryRelease(t *testing.T, path, spec string) stagedRecoveryFixture {
	t.Helper()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	pool := pgtest.OpenMigrated(t)
	store := state.NewPgStore(pool)
	account, err := store.CreateAccount(ctx, "staged-recovery@example.test", api.PlanPro)
	must(err)
	must(store.MarkAccountEmailVerified(ctx, account.ID))
	key, hash, err := api.GenerateAPIKey()
	must(err)
	_, err = store.CreateAPIKey(ctx, account.ID, hash, "staged-recovery", api.ScopesAdminOnly)
	must(err)
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "staged-recovery", Type: state.AppTypeApp,
		Status: state.AppActive, Visibility: api.AppVisibilityPublic, RequireAuthn: true, RAMMB: 128})
	must(err)
	base, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage,
		Scope: api.DefaultEnvScope, RootfsKey: "fixture/base.ext4", TrafficPercent: 100, TrafficPercentExplicit: true})
	must(err)
	must(store.MarkDeploymentLive(ctx, base.ID))

	stage, err := json.Marshal(state.StageState{StagedResponsePath: path, StagedPredecessorID: base.ID, StagedBrowserCheckSpec: spec})
	must(err)
	commit := strings.Repeat("a", 40)
	candidate, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindGitHub,
		Scope: api.DefaultEnvScope, RootfsKey: "fixture/candidate.ext4", CommitSHA: commit,
		SourceURL: "github://" + stagedRecoveryRepository + "@" + commit, TrafficPercentExplicit: true, StageState: stage})
	must(err)
	raw, err := apihostingreceipt.Encode(apihostingreceipt.Receipt{SchemaVersion: apihostingreceipt.SchemaVersion,
		AppID: app.ID, DeploymentID: candidate.ID, Profile: frameworkprofile.Profile{Version: frameworkprofile.Version},
		Smoke: apihostingreceipt.SmokeResult{Status: apihostingreceipt.SmokeVerified, Path: path,
			DeploymentID: candidate.ID, StatusCode: http.StatusOK, Verification: apihostingreceipt.VerificationHTTPHealth,
			Authentication: apihostingreceipt.AuthenticationPlatformChallenge}})
	must(err)
	_, err = store.UpsertDeploymentHostingReceipt(ctx, candidate.ID, raw)
	must(err)
	must(store.MarkDeploymentLive(ctx, candidate.ID))
	_, err = pool.Exec(ctx, "INSERT INTO github_deployments (deployment_id, github_deployment_id) VALUES ($1, 502)", candidate.ID)
	must(err)

	s := newServerWithDeps(store, slog.New(slog.NewTextHandler(t.Output(), nil)), "gregale.dev", nil, "", nil, nil, nil, nil, time.Minute, "")
	native := httptest.NewServer(s.handler())
	t.Cleanup(native.Close)
	return stagedRecoveryFixture{server: s, account: account, app: app, base: base, candidate: candidate, client: api.NewClient(native.URL, key)}
}

func TestStagedProductionRejectsUnverifiablePromotion(t *testing.T) {
	const path = "/catalog?view=summary"
	f := stagedRecoveryRelease(t, path, "")
	ctx := t.Context()
	zero := 0
	req := api.SourceRefDeployRequest{Repo: stagedRecoveryRepository, Ref: f.candidate.CommitSHA, SourceBranch: "main",
		StageVerificationPath: path, NoTriggers: true, ExpectedSource: &api.SourceReviewResponse{ReleaseReview: api.AppReleaseReview{
			AppID: f.app.ID, ConfigurationHash: strings.Repeat("1", 64), ServingDeploymentIDs: []string{f.base.ID},
		}}}
	if problem := reviewedSourceStage(req, &api.CreateDeploymentRequest{TrafficPercent: &zero}); problem == nil || problem.Code != api.CodeValidation {
		t.Fatalf("staging accepted a path the production verifier cannot use: %v", problem)
	}

	timeline, err := f.client.GetReleaseTimeline(ctx, f.candidate.ID)
	if err != nil || timeline.Evidence == nil || timeline.Evidence.NextAction == nil ||
		timeline.Evidence.NextAction.Kind != api.ReleaseActionOpenStagingCheck {
		t.Fatalf("legacy candidate was offered verified promotion: %+v, %v", timeline.Evidence, err)
	}
	attempt := strings.Repeat("a", 32)
	_, err = f.client.PatchDeploymentTrafficIfServing(api.ContextWithDeploymentPromotionAttempt(ctx, attempt), f.candidate.ID, 100, f.base.ID)
	var apiErr *api.APIError
	if !errors.As(err, &apiErr) || apiErr.Problem.Code != api.CodeValidation {
		t.Fatalf("verified promotion accepted a legacy query path: %v", err)
	}
	predecessor, err := f.client.GetDeployment(ctx, f.base.ID)
	if err != nil || predecessor.TrafficPercent != 100 {
		t.Fatalf("verified promotion moved production traffic: %d, %v", predecessor.TrafficPercent, err)
	}
}

func TestStagedBrowserReceiptRemainsReadableAfterPromotion(t *testing.T) {
	const spec = "tests/production.spec.ts"
	f := stagedRecoveryRelease(t, "/catalog", spec)
	ctx := t.Context()
	claims := oidc.Claims{Repository: stagedRecoveryRepository, SHA: f.candidate.CommitSHA, RunID: "10", RunAttempt: "2"}
	request := api.PreviewBrowserCheckRequest{DeploymentID: f.candidate.ID, GitHubDeploymentID: 502, Spec: spec}
	exchange := func(claims oidc.Claims, request api.PreviewBrowserCheckRequest) (api.PreviewBrowserCheckGrant, *api.Problem) {
		return f.server.exchangePreviewBrowserCheck(ctx, f.account, f.app.ID, claims, request)
	}
	grant, problem := exchange(claims, request)
	if problem != nil || grant.AccessURL == "" || grant.ProbePath != "/catalog" {
		t.Fatalf("staged grant: %+v, %v", grant, problem)
	}
	finish := request
	finish.Outcome, finish.ObservedDeployment = api.PreviewBrowserCheckPassed, f.candidate.ID
	passed, problem := exchange(claims, finish)
	if problem != nil || !passed.Check.PassedFor(f.candidate.CommitSHA, f.candidate.ID) {
		t.Fatalf("passing receipt: %+v, %v", passed, problem)
	}
	promoted, err := f.client.PatchDeploymentTrafficIfServing(ctx, f.candidate.ID, 100, f.base.ID)
	if err != nil || promoted.TrafficPercent != 100 {
		t.Fatalf("promotion: %d, %v", promoted.TrafficPercent, err)
	}

	rerun := claims
	rerun.RunAttempt = "3"
	reused, problem := exchange(rerun, request)
	if problem != nil || reused.AccessURL != "" || reused.ProbePath != "" || !reused.Check.PassedFor(f.candidate.CommitSHA, f.candidate.ID) ||
		reused.Check.WorkflowRunID != claims.RunID || !reused.Check.UpdatedAt.Equal(passed.Check.UpdatedAt) {
		t.Fatalf("rerun did not return only the original passing receipt: %+v, %v", reused, problem)
	}

	wrongRun := rerun
	wrongRun.RunID = "11"
	staleAttempt := rerun
	staleAttempt.RunAttempt = "1"
	wrongProvider := request
	wrongProvider.GitHubDeploymentID = 503
	for _, test := range []struct {
		name    string
		claims  oidc.Claims
		request api.PreviewBrowserCheckRequest
	}{
		{"other workflow", wrongRun, request},
		{"earlier attempt", staleAttempt, request},
		{"other GitHub deployment", rerun, wrongProvider},
		{"new result after cutover", rerun, finish},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, problem := exchange(test.claims, test.request)
			if problem == nil || problem.Status != http.StatusConflict || got.AccessURL != "" {
				t.Fatalf("exchange returned %+v, %v", got, problem)
			}
		})
	}
}
