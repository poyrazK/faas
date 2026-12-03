package apidserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestAdvanceCanaryDerivesStageAndRejectsStaleWorker(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	ctx := context.Background()
	app, err := (*e.Store()).CreateApp(ctx, state.App{AccountID: (*e.Acct()).ID, Slug: "canary-advance"})
	if err != nil {
		t.Fatal(err)
	}
	prior, err := (*e.Store()).CreateDeployment(ctx, state.Deployment{AppID: app.ID, ImageDigest: "sha256:prior"})
	if err != nil {
		t.Fatal(err)
	}
	if err := (*e.Store()).MarkDeploymentLive(ctx, prior.ID); err != nil {
		t.Fatal(err)
	}
	canary, err := (*e.Store()).CreateDeployment(ctx, state.Deployment{
		AppID:            app.ID,
		ImageDigest:      "sha256:canary",
		CanaryPreset:     "balanced",
		CanaryStep:       0,
		CanaryTotalSteps: 4,
		RolloutState:     "pending",
		TrafficPercent:   1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := (*e.Store()).MarkDeploymentLive(ctx, canary.ID); err != nil {
		t.Fatal(err)
	}

	path := "/v1/deployments/" + canary.ID + "/canary/advance"
	cases := []struct {
		recovery api.CanaryCacheRecovery
		status   int
		code     string
	}{
		{api.CanaryCacheRecovery{HoldID: "missing", Action: "regular_refresh"}, http.StatusBadRequest, api.CodeValidation},
		{api.CanaryCacheRecovery{HoldID: "9d23b14c-b853-4435-ab55-39587e833fac", Action: "skip"}, http.StatusBadRequest, api.CodeValidation},
		{api.CanaryCacheRecovery{HoldID: "9d23b14c-b853-4435-ab55-39587e833fac", Action: "regular_refresh"}, http.StatusConflict, api.CodeCanaryCacheHoldChanged},
	}
	for _, tc := range cases {
		rec := e.Do(t, http.MethodPost, path, api.AdvanceCanaryRequest{ExpectedStep: 0, CacheRecovery: &tc.recovery}, nil)
		var p api.Problem
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || rec.Code != tc.status || p.Code != tc.code {
			t.Fatalf("recovery choice %+v: status %d, body %s", tc.recovery, rec.Code, rec.Body.String())
		}
	}
	rec := e.Do(t, http.MethodPost, path, api.AdvanceCanaryRequest{ExpectedStep: 0}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("advance status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var out api.CanaryAdvanceResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Deployment.CanaryStep != 1 || out.Deployment.TrafficPercent != 10 || out.Deployment.RolloutState != "rolling_out" {
		t.Fatalf("advance response = %+v, want step=1 traffic=10 rolling_out", out.Deployment)
	}
	if out.AuditID == "" {
		t.Fatal("advance response audit_id is empty")
	}
	if got, err := (*e.Store()).DeploymentByID(ctx, prior.ID); err != nil || got.TrafficPercent != 90 {
		t.Fatalf("prior after advance = %+v, %v; want traffic=90", got, err)
	}

	stale := e.Do(t, http.MethodPost, "/v1/deployments/"+canary.ID+"/canary/advance",
		api.AdvanceCanaryRequest{ExpectedStep: 0}, nil)
	if stale.Code != http.StatusConflict {
		t.Fatalf("stale status = %d, body=%s", stale.Code, stale.Body.String())
	}
	var problem api.Problem
	if err := json.Unmarshal(stale.Body.Bytes(), &problem); err != nil {
		t.Fatal(err)
	}
	if problem.Code != api.CodeCanaryStepConflict {
		t.Fatalf("stale problem code = %q, want %q", problem.Code, api.CodeCanaryStepConflict)
	}
	if _, _, err := (*e.Store()).AdvanceCanary(ctx, canary.ID, state.CanaryAdvanceParams{
		ExpectedStep: 0, TrafficPercent: 10,
	}); !errors.Is(err, state.ErrCanaryStepConflict) {
		t.Fatalf("direct stale transition error = %v, want ErrCanaryStepConflict", err)
	}
}

func TestInternalSafeDeployCrossAccountAndPublicIsolation(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	ctx := context.Background()
	other, err := (*e.Store()).CreateAccount(ctx, "canary-other@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := (*e.Store()).CreateApp(ctx, state.App{AccountID: other.ID, Slug: "other-account-canary"})
	if err != nil {
		t.Fatal(err)
	}
	prior, err := (*e.Store()).CreateDeployment(ctx, state.Deployment{AppID: app.ID, ImageDigest: "sha256:prior"})
	if err != nil {
		t.Fatal(err)
	}
	if err := (*e.Store()).MarkDeploymentLive(ctx, prior.ID); err != nil {
		t.Fatal(err)
	}
	canary, err := (*e.Store()).CreateDeployment(ctx, state.Deployment{
		AppID: app.ID, ImageDigest: "sha256:canary", CanaryPreset: "balanced",
		CanaryStep: 0, CanaryTotalSteps: 4, RolloutState: "pending", TrafficPercent: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := (*e.Store()).MarkDeploymentLive(ctx, canary.ID); err != nil {
		t.Fatal(err)
	}
	publicPath := "/v1/deployments/" + canary.ID + "/canary/advance"
	if rec := e.Do(t, http.MethodPost, publicPath, api.AdvanceCanaryRequest{ExpectedStep: 0}, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-account customer bearer status = %d, want 404", rec.Code)
	}
	internalPath := "/v1/internal/safe-deploy/deployments/" + canary.ID + "/canary/advance"
	if rec := e.Do(t, http.MethodPost, internalPath, api.AdvanceCanaryRequest{ExpectedStep: 0}, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("internal route on public mux status = %d, want 404", rec.Code)
	}

	canaryToken := "canary-service-secret-0000000000000001"
	actionToken := "action-service-secret-0000000000000001"
	for _, tt := range []struct{ addr, canary, action string }{
		{addr: "0.0.0.0:9101", canary: canaryToken, action: actionToken},
		{addr: "127.0.0.1:9101", canary: "short", action: actionToken},
		{addr: "127.0.0.1:9101", canary: canaryToken, action: canaryToken},
	} {
		if err := (*e.S()).MountInternalSafeDeploy(http.NewServeMux(), tt.addr, tt.canary, tt.action); err == nil {
			t.Fatalf("accepted invalid operator listener/service credentials: %+v", tt)
		}
	}
	mux := http.NewServeMux()
	if err := (*e.S()).MountInternalSafeDeploy(mux, "127.0.0.1:9101", canaryToken, actionToken); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(mux)
	defer server.Close()
	checkDenied := func(token, remote string, want int) {
		t.Helper()
		body, _ := json.Marshal(api.AdvanceCanaryRequest{ExpectedStep: 0})
		req := httptest.NewRequest(http.MethodPost, internalPath, bytes.NewReader(body))
		req.RemoteAddr = remote
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("token/remote %q/%q: status=%d, want %d", token, remote, rec.Code, want)
		}
	}
	checkDenied((*e.Key()), "127.0.0.1:1234", http.StatusUnauthorized)
	checkDenied(actionToken, "127.0.0.1:1234", http.StatusUnauthorized)
	checkDenied(canaryToken, "192.0.2.10:1234", http.StatusForbidden)
	body, _ := json.Marshal(api.AdvanceCanaryRequest{ExpectedStep: 0})
	req := httptest.NewRequest(http.MethodPost, internalPath, bytes.NewReader(body))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer "+canaryToken)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	apidserver.AssertProblem(t, rec, http.StatusServiceUnavailable, api.CodeSafeReleaseUnavailable)
	unchanged, err := (*e.Store()).DeploymentByID(ctx, canary.ID)
	if err != nil || unchanged.CanaryStep != 0 || unchanged.TrafficPercent != 1 {
		t.Fatalf("worker advance without lease mutated canary = %+v, err=%v", unchanged, err)
	}
	audit, err := (*e.Store()).ListDeploymentAudit(ctx, canary.ID, 10)
	if err != nil || len(audit) != 0 {
		t.Fatalf("worker advance without lease audit = %d rows, err=%v", len(audit), err)
	}
	if err := (*e.Store()).StampSafeReleaseWorkerLease(ctx, time.Minute); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodPost, internalPath, bytes.NewReader(body))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer "+canaryToken)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	apidserver.AssertProblem(t, rec, http.StatusConflict, api.CodeConflict)
	unchanged, err = (*e.Store()).DeploymentByID(ctx, canary.ID)
	if err != nil || unchanged.CanaryStep != 0 || unchanged.TrafficPercent != 1 {
		t.Fatalf("early worker advance mutated canary = %+v, err=%v", unchanged, err)
	}
	audit, err = (*e.Store()).ListDeploymentAudit(ctx, canary.ID, 10)
	if err != nil || len(audit) != 0 {
		t.Fatalf("early worker advance audit = %d rows, err=%v", len(audit), err)
	}
	if err := (*e.Store()).SetDeploymentCanaryState(ctx, canary.ID, "balanced", 0, 4, time.Now().Add(-24*time.Hour), "rolling_out"); err != nil {
		t.Fatal(err)
	}
	client := api.NewInternalSafeDeployClient(server.URL, canaryToken, actionToken)
	advanced, err := client.AdvanceCanary(ctx, canary.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if advanced.Deployment.CanaryStep != 1 || advanced.Deployment.TrafficPercent != 10 {
		t.Fatalf("advanced deployment = %+v", advanced.Deployment)
	}
	if _, err := client.AdvanceCanary(ctx, canary.ID, 0); err == nil {
		t.Fatal("stale step unexpectedly advanced twice")
	}
	recoveryPath := "/v1/internal/safe-deploy/apps/" + app.Slug + "/rollouts/recover"
	for _, authorization := range []string{"Bearer " + canaryToken, actionToken} {
		req := httptest.NewRequest(http.MethodPost, recoveryPath, bytes.NewBufferString(`{"action":"abort","reason":"scope check"}`))
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("Authorization", authorization)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("canary/raw token on recovery route status = %d, want 401", rec.Code)
		}
	}
	recovered, err := client.RecoverDeploymentRolloutAndIdempotencyKey(ctx, canary.ID, prior.ID, "abort", "circuit breaker test", "exact-recovery-test")
	if err != nil {
		t.Fatal(err)
	}
	if recovered.Deployment.RolloutState != "aborted" {
		t.Fatalf("recovered state = %q, want aborted", recovered.Deployment.RolloutState)
	}
	if got, err := (*e.Store()).DeploymentByID(ctx, prior.ID); err != nil || got.TrafficPercent != 100 {
		t.Fatalf("exact recovery predecessor = traffic:%d err:%v; want restored to 100%%", got.TrafficPercent, err)
	}
}

func TestInternalSafeDeployRollbackAcrossAccount(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	ctx := context.Background()
	other, err := (*e.Store()).CreateAccount(ctx, "rollback-other@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := (*e.Store()).CreateApp(ctx, state.App{AccountID: other.ID, Slug: "other-account-rollback"})
	if err != nil {
		t.Fatal(err)
	}
	prior, err := (*e.Store()).CreateDeployment(ctx, state.Deployment{AppID: app.ID, ImageDigest: "sha256:prior"})
	if err != nil {
		t.Fatal(err)
	}
	if err := (*e.Store()).SetDeploymentRootfs(ctx, prior.ID, "/srv/fc/apps/"+app.Slug+"/"+prior.ID+".ext4", "apps/"+app.Slug+"/"+prior.ID+".ext4", 1); err != nil {
		t.Fatal(err)
	}
	if err := (*e.Store()).MarkDeploymentLive(ctx, prior.ID); err != nil {
		t.Fatal(err)
	}
	current, err := (*e.Store()).CreateDeployment(ctx, state.Deployment{AppID: app.ID, ImageDigest: "sha256:current"})
	if err != nil {
		t.Fatal(err)
	}
	if err := (*e.Store()).MarkDeploymentLive(ctx, current.ID); err != nil {
		t.Fatal(err)
	}
	if err := (*e.Store()).MarkDeploymentSuperseded(ctx, prior.ID); err != nil {
		t.Fatal(err)
	}

	const canaryToken = "canary-service-secret-0000000000000001"
	const actionToken = "action-service-secret-0000000000000001"
	mux := http.NewServeMux()
	if err := (*e.S()).MountInternalSafeDeploy(mux, "127.0.0.1:9101", canaryToken, actionToken); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(mux)
	defer server.Close()
	client := api.NewInternalSafeDeployClient(server.URL, canaryToken, actionToken)
	queued, err := client.RollbackToWithRuleAndIdempotencyKey(ctx, app.Slug, prior.ID, "", "internal-cross-account-rollback")
	if err != nil {
		t.Fatal(err)
	}
	if queued.ID != prior.ID || queued.Status != string(state.DeploySnapshotting) {
		t.Fatalf("rollback response = %+v, want prior deployment queued for snapshot validation", queued)
	}
	stillLive, err := (*e.Store()).DeploymentByID(ctx, current.ID)
	if err != nil || stillLive.Status != state.DeployLive {
		t.Fatalf("current deployment = %+v, err=%v; must stay live until rollback validates", stillLive, err)
	}
}
