package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestDeploymentResponseWithBuildSurfacesCacheDecision(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	acct, err := store.CreateAccount(ctx, "deployment-cache@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "deployment-cache", RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	buildID := "build-cache-deployment"
	dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindTarball, BuildID: buildID})
	if err != nil {
		t.Fatal(err)
	}
	build, err := store.CreateBuildWithID(ctx, buildID, dep.ID, state.DeploymentKindTarball, 1, "")
	if err != nil {
		t.Fatal(err)
	}
	if build, err = store.ClaimQueuedBuild(ctx, build.ID); err != nil {
		t.Fatal(err)
	}
	key := "abcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcd"
	if err := store.SetBuildCacheOutcome(ctx, build, "hit", key); err != nil {
		t.Fatal(err)
	}
	srv := apidserver.NewServer(store, apidserver.TestLogger(), "gregale.dev", apidserver.NoopNotifier{})
	resp := srv.DeploymentResponseWithBuild(ctx, dep, app)
	if resp.BuildCacheStatus != "hit" || resp.CacheKeySHA256 != key {
		t.Fatalf("deployment cache fields = (%q, %q), want hit + key", resp.BuildCacheStatus, resp.CacheKeySHA256)
	}
	if c := resp.BuildCache; c == nil || c.Reason != api.CacheReasonExactMatch || c.DependenciesRestored != nil {
		t.Fatalf("whole image hit: %+v", c)
	}
}

func TestDeploymentCacheDetailAndSummary(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	appID := apidserver.MustSeedApp(t, e, "cache-detail")
	store := *e.Store()
	ctx := t.Context()
	d, err := store.CreateDeployment(ctx, state.Deployment{AppID: appID, Kind: state.DeploymentKindTarball})
	if err != nil {
		t.Fatal(err)
	}
	b, err := store.CreateBuild(ctx, d.ID, d.Kind, 12, "")
	if err != nil {
		t.Fatal(err)
	}
	claim, err := store.ClaimQueuedBuild(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetBuildCacheOutcome(ctx, claim, "miss", ""); err != nil {
		t.Fatal(err)
	}
	decision := api.DeploymentBuildCache{Status: "miss", Reason: api.CacheReasonEntryMissing, DependenciesRestored: new(false)}
	if err := store.RecordBuildCacheEvidence(ctx, claim, decision); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendDeploymentStage(ctx, d.ID, state.StageSourceDownload, state.StageImageBuild, claim.StartedAt, ""); err != nil {
		t.Fatal(err)
	}
	var publicStages json.RawMessage
	var detail api.DeploymentResponse
	var summary api.DeploymentSummaryResponse
	for path, out := range map[string]any{
		"/v1/deployments/" + d.ID + "/stages":                    &publicStages,
		"/v1/deployments/" + d.ID:                                &detail,
		"/v1/apps/cache-detail/deployments/" + d.ID + "/summary": &summary,
	} {
		rec := e.Do(t, http.MethodGet, path, nil, nil)
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), out) != nil {
			t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body)
		}
	}
	for _, raw := range []json.RawMessage{publicStages, detail.StageState, summary.Deployment.StageState} {
		var stages map[string]json.RawMessage
		if json.Unmarshal(raw, &stages) != nil || stages["current"] == nil || stages["history"] == nil || stages["build_cache"] != nil {
			t.Fatalf("unexpected public stages: %s", raw)
		}
	}
	for _, resp := range []api.DeploymentResponse{detail, summary.Deployment} {
		c := resp.BuildCache
		if resp.BuildCacheStatus != "miss" || c == nil || c.Status != "miss" || c.Reason != decision.Reason ||
			c.DependenciesRestored == nil || *c.DependenciesRestored || c.PreviousDeployment != "" {
			t.Fatalf("missing or incorrect cache explanation: %+v", c)
		}
	}
}

func TestGetAppSurfacesBuildCacheHitRate(t *testing.T) {
	h, key, store, acct := buildTestServer(t)
	buildID := seedBuildForStatus(t, store, acct)
	claim, err := store.ClaimQueuedBuild(t.Context(), buildID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetBuildCacheOutcome(t.Context(), claim, "hit", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateBuildStatus(context.Background(), buildID, state.BuildSucceeded, "", false, true); err != nil {
		t.Fatal(err)
	}
	rec := buildGet(t, h, key, "/v1/apps/build-test-app")
	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp api.AppResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if resp.BuildCacheHitRatePct != 100 {
		t.Fatalf("build_cache_hit_rate_pct = %v, want 100", resp.BuildCacheHitRatePct)
	}
}
