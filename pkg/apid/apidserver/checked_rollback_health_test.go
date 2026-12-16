package apidserver

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestCodeRollbackHealthAPI(t *testing.T) {
	t.Run("recheck", func(t *testing.T) { testCodeRollbackHealth(t, false) })
	t.Run("superseded", func(t *testing.T) { testCodeRollbackHealth(t, true) })
}

func codeRollbackHealthFixture(t *testing.T, paths []string) (testEnv, state.App, func() state.Deployment) {
	t.Helper()
	e := setup(t, api.PlanPro)
	ctx := t.Context()
	app, err := e.store.CreateApp(ctx, state.App{AccountID: e.acct.ID, Slug: "restore-api", Type: state.AppTypeApp, Visibility: api.AppVisibilityPublic, RAMMB: 128, MaxConcurrency: 4, Manifest: state.AppManifest{ReleaseProbePaths: paths}})
	if err != nil {
		t.Fatal(err)
	}
	deploy := func() state.Deployment {
		t.Helper()
		d, err := e.store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, Scope: api.DefaultEnvScope, Status: state.DeployPending, ImageDigest: appTaskTestDigest, TrafficPercent: 100})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.store.SetDeploymentRootfs(ctx, d.ID, "/release/"+d.ID, "apps/"+d.ID, 4096); err != nil {
			t.Fatal(err)
		}
		if err := e.store.MarkDeploymentLive(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
		return d
	}
	return e, app, deploy
}

func testCodeRollbackHealth(t *testing.T, supersede bool) {
	paths := []string{"/ready", "/orders"}
	e, app, deploy := codeRollbackHealthFixture(t, paths)
	ctx := t.Context()
	target, current := deploy(), deploy()
	path := "/v1/apps/" + app.Slug + "/rollback"
	policy := api.DatabaseSwitchHealthPolicy{StabilizeSeconds: 5, ConsecutiveSuccesses: 2, TimeoutSeconds: 120}
	req := api.RollbackRequest{Verify: true, TargetDeploymentID: &target.ID, ExpectedCurrentDeploymentID: &current.ID, HealthPolicy: &policy}
	for _, bad := range []api.RollbackRequest{{Verify: true}, {Verify: true, RestoreDatabases: true, TargetDeploymentID: &target.ID, ExpectedCurrentDeploymentID: &current.ID}, {TargetDeploymentID: &target.ID, ExpectedCurrentDeploymentID: &current.ID, HealthPolicy: &policy}} {
		if got := e.do(t, http.MethodPost, path, bad, nil); got.Code != 400 {
			t.Fatalf("bad request %d %s", got.Code, got.Body)
		}
	}
	response := e.do(t, http.MethodPost, path, req, nil)
	var receipt api.DeploymentResponse
	if response.Code != 202 || json.Unmarshal(response.Body.Bytes(), &receipt) != nil || receipt.RollbackOperation == nil {
		t.Fatalf("rollback %d %s", response.Code, response.Body)
	}
	op := receipt.RollbackOperation
	if op.Verification == nil || op.Verification.Policy != policy || op.Verification.Current != nil || !slices.Equal(op.VerificationPaths, paths) {
		t.Fatalf("missing captured policy %+v", op)
	}
	if err := e.store.MarkDeploymentLive(ctx, target.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.s.checkedRollbackSweep(ctx); err != nil {
		t.Fatal(err)
	}
	read := func() api.RollbackOperation {
		t.Helper()
		resp := e.do(t, http.MethodGet, path+"s/"+op.ID, nil, nil)
		var got api.RollbackOperation
		if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &got) != nil || got.Status != "complete" || got.Verification == nil || got.Verification.Current == nil {
			t.Fatalf("receipt %d %s", resp.Code, resp.Body)
		}
		return got
	}
	routed := read()
	if routed.VerifiedProduction() || routed.Verification.Current.Status != "checking" {
		t.Fatalf("premature verification %+v", routed)
	}
	claims, err := e.store.ClaimRollbackHealth(ctx, 1)
	if err != nil || len(claims) != 1 {
		t.Fatalf("claim %v %v", claims, err)
	}
	failed := *claims[0].Operation.Verification.Current
	now := time.Now().UTC()
	failed.FinishedAt, failed.Code, failed.Status = &now, "health_http_error", "failed"
	if _, err = e.store.FinishRollbackHealth(ctx, claims[0], failed); err != nil {
		t.Fatal(err)
	}
	recheck := func(id string, want int) {
		t.Helper()
		resp := e.do(t, http.MethodPost, path+"s/"+op.ID+"/recheck", api.RollbackHealthRecheckRequest{ExpectedRunID: id}, nil)
		if resp.Code != want {
			t.Fatalf("recheck %d %s", resp.Code, resp.Body)
		}
	}
	recheck(uuid.NewString(), 409)
	visibility := func(v api.AppVisibility) {
		t.Helper()
		if _, err := e.store.UpdateApp(ctx, app.ID, state.UpdateAppParams{SetVisibility: true, Visibility: &v}); err != nil {
			t.Fatal(err)
		}
	}
	visibility(api.AppVisibilityInternal)
	recheck(failed.ID, 409)
	visibility(api.AppVisibilityPublic)
	recheck(failed.ID, 202)
	recheck(failed.ID, 409)
	if supersede {
		newest := deploy()
		e.s.runRollbackHealthPass(ctx, e.store)
		latest := read()
		if latest.Verification.Current.Status != "failed" || latest.Verification.Current.Code != "health_release_changed" {
			t.Fatalf("verified a superseded release %+v", latest.Verification.Current)
		}
		recheck(latest.Verification.Current.ID, 409)
		assertPromotionWeights(t, e, newest, target, 0)
		return
	}
	old := routeProbeChallengeDelay
	routeProbeChallengeDelay = 0
	t.Cleanup(func() { routeProbeChallengeDelay = old })
	var seen []string
	e.s.servingPromotionProbe = func(_ context.Context, slug, token, path string) (routeprobe.ServingResult, error) {
		if slug != app.Slug || token == "" {
			return routeprobe.ServingResult{}, context.Canceled
		}
		seen = append(seen, path)
		return routeprobe.ServingResult{DeploymentID: target.ID, HTTPStatus: 204}, nil
	}
	e.s.runRollbackHealthPass(ctx, e.store)
	one := read()
	if one.Verification.Current.Successes != 1 || one.VerifiedProduction() {
		t.Fatalf("first observation %+v", one.Verification.Current)
	}
	time.Sleep(api.DatabaseSwitchCheckInterval + 20*time.Millisecond)
	e.s.runRollbackHealthPass(ctx, e.store)
	final := read()
	if !final.VerifiedProduction() || final.AuditID != routed.AuditID || !final.CompletedAt.Equal(*routed.CompletedAt) || len(final.Verification.History) != 1 || final.Verification.History[0].Code != "health_http_error" || !slices.Equal(seen, []string{"/ready", "/orders", "/ready", "/orders"}) {
		t.Fatalf("final %+v, run %+v, paths %v", final, final.Verification.Current, seen)
	}
	recheck(final.Verification.Current.ID, 409)
	assertPromotionWeights(t, e, target, current, 0)
}

func TestCodeRollbackHealthRejectsWorker(t *testing.T) {
	e, app, target, current := checkedRollbackAPIFixture(t)
	req := api.RollbackRequest{Verify: true, TargetDeploymentID: &target.ID, ExpectedCurrentDeploymentID: &current.ID}
	resp := e.do(t, http.MethodPost, "/v1/apps/"+app.Slug+"/rollback", req, nil)
	if resp.Code != 400 {
		t.Fatalf("unsupported HTTP verification %d %s", resp.Code, resp.Body)
	}
	assertPromotionWeights(t, e, target, current, 100)
}
