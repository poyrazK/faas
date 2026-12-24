package apidserver

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

func TestCheckedRollbackAutoUndoAPI(t *testing.T) {
	old := routeProbeChallengeDelay
	routeProbeChallengeDelay = 0
	t.Cleanup(func() { routeProbeChallengeDelay = old })
	for _, scenario := range []string{"confirmed", "verify_recovery", "recovered", "wrong_revision", "new_release", "unhealthy_fallback", "changed_visibility"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			e, app, deploy := codeRollbackHealthFixture(t, []string{"/ready"})
			target, current := deploy(), deploy()
			path := "/v1/apps/" + app.Slug + "/rollback"
			policy := api.DatabaseSwitchHealthPolicy{TimeoutSeconds: 60, ConsecutiveSuccesses: 2, StabilizeSeconds: 5}
			req := api.RollbackRequest{TargetDeploymentID: &target.ID, ExpectedCurrentDeploymentID: &current.ID, UndoOnHealthFailure: true}
			if response := e.do(t, http.MethodPost, path, req, nil); response.Code != 400 {
				t.Fatalf("missing verify %d %s", response.Code, response.Body)
			}
			req.Verify, req.HealthPolicy = true, &policy
			if response := e.do(t, http.MethodPost, path, req, nil); response.Code != 503 {
				t.Fatalf("missing prepared probes %d %s", response.Code, response.Body)
			}
			e.s.WithRouteProbes(preparedRollbackSender{check: func(slug, id, token, method, path string) (int, bool, error) {
				if slug != app.Slug || token == "" || id != current.ID || path != "/ready" || method != http.MethodGet {
					t.Errorf("wrong prepared probe %q %q", id, path)
				}
				d, err := e.store.DeploymentByID(ctx, current.ID)
				if err != nil || d.TrafficPercent != 0 {
					t.Errorf("fallback has traffic during probe %d %v", d.TrafficPercent, err)
				}
				if scenario == "unhealthy_fallback" {
					return 503, true, nil
				}
				return 204, true, nil
			}})
			if scenario == "verify_recovery" {
				e.s.store = statetest.NewMem(&appRollbackTrafficStore{MemStore: e.store})
				rev, budget := int64(0), int64(500)
				_, err := e.store.SetRouteMonitor(ctx, app.AccountID, app.ID, api.SetRouteMonitorRequest{
					Enabled: true, ExpectedRevision: &rev,
					Routes: []api.RouteMonitorRoute{{Method: "POST", Path: "/checkout", Max5xxRateBPS: &budget, MaxP95MS: 500}},
				})
				if err != nil {
					t.Fatal(err)
				}
				req.VerifyLiveTraffic, req.VerifyLatency = true, true
			}
			resp := e.do(t, http.MethodPost, path, req, nil)
			var receipt api.DeploymentResponse
			if resp.Code != 202 || json.Unmarshal(resp.Body.Bytes(), &receipt) != nil || receipt.RollbackOperation == nil || !receipt.RollbackOperation.UndoOnHealthFailure {
				t.Fatalf("rollback %d %s", resp.Code, resp.Body)
			}
			id := receipt.RollbackOperation.ID
			sweep := func() {
				t.Helper()
				if err := e.s.checkedRollbackSweep(ctx); err != nil {
					t.Fatal(err)
				}
			}
			read := func(id string) api.RollbackOperation {
				t.Helper()
				var got api.RollbackOperation
				r := e.do(t, http.MethodGet, path+"s/"+id, nil, nil)
				if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &got) != nil {
					t.Fatalf("receipt %d %s", r.Code, r.Body)
				}
				return got
			}
			if err := e.store.MarkDeploymentLive(ctx, target.ID); err != nil {
				t.Fatal(err)
			}
			sweep()
			claims, err := e.store.ClaimRollbackHealth(ctx, 1)
			if err != nil || len(claims) != 1 {
				t.Fatalf("claim %+v %v", claims, err)
			}
			run := *claims[0].Operation.Verification.Current
			now := time.Now().UTC()
			run.Status, run.Code, run.FinishedAt, run.Rounds = "failed", "health_http_error", &now, 2
			run.Probes = []api.DatabaseSwitchProbe{{Path: "/ready", HTTPStatus: 503, Status: api.PromotionServingFailed, ObservedDeploymentID: target.ID, CheckedAt: now}}
			source, err := e.store.FinishRollbackHealth(ctx, claims[0], run)
			if err != nil || source.AutoUndoStatus != "pending" {
				t.Fatalf("pending %+v %v", source, err)
			}
			serving := target
			if scenario == "new_release" {
				serving = deploy()
			}
			if scenario == "changed_visibility" {
				v := api.AppVisibilityInternal
				if _, err := e.store.UpdateApp(ctx, app.ID, state.UpdateAppParams{SetVisibility: true, Visibility: &v}); err != nil {
					t.Fatal(err)
				}
			}
			e.s.servingPromotionProbe = func(_ context.Context, slug, token, path string) (routeprobe.ServingResult, error) {
				if slug != app.Slug || token == "" || path != "/ready" {
					t.Errorf("wrong confirmation probe %q %q", slug, path)
				}
				if scenario == "recovered" {
					return routeprobe.ServingResult{DeploymentID: target.ID, HTTPStatus: 200}, nil
				}
				if scenario == "wrong_revision" {
					return routeprobe.ServingResult{DeploymentID: current.ID, HTTPStatus: 503}, nil
				}
				return routeprobe.ServingResult{DeploymentID: target.ID, HTTPStatus: 503}, nil
			}
			e.s.runRollbackHealthPass(ctx, e.store)
			got := read(id)
			if got.Status != "complete" || got.AuditID != source.AuditID || got.Verification.Current.Status != "failed" {
				t.Fatalf("lost original outcome %+v", got)
			}
			assertPromotionWeights(t, e, serving, current, 0)
			if scenario != "confirmed" && scenario != "verify_recovery" && scenario != "unhealthy_fallback" {
				if got.AutoUndoStatus != "blocked" || got.AutoUndoCode == "" || got.UndoOperationID != "" {
					t.Fatalf("unsafe undo %+v", got)
				}
				return
			}
			if got.AutoUndoStatus != "started" || got.UndoOperationID == "" {
				t.Fatalf("no linked undo %+v", got)
			}
			child := read(got.UndoOperationID)
			if child.UndoOnLiveTrafficFailure || (child.LiveTraffic != nil) != req.VerifyLiveTraffic ||
				req.VerifyLiveTraffic && (got.LiveTraffic == nil || !child.LiveTraffic.VerifyLatency || child.LiveTraffic.MonitorRevision != got.LiveTraffic.MonitorRevision || child.LiveTraffic.Status != "pending") {
				t.Fatalf("automatic undo traffic policy %+v, source %+v", child.LiveTraffic, got.LiveTraffic)
			}
			if child.UndoOf != id || child.TargetDeploymentID != current.ID || child.CurrentDeploymentID != target.ID || child.UndoOnHealthFailure || child.CutoverDeadline == nil || child.Verification == nil || child.Verification.Policy != policy || child.PreCutoverHealth == nil {
				t.Fatalf("invalid undo %+v", child)
			}
			if child.Status == "preparing" {
				if err := e.store.MarkDeploymentLive(ctx, current.ID); err != nil {
					t.Fatal(err)
				}
			}
			sweep()
			sweep()
			final := read(child.ID)
			if scenario == "unhealthy_fallback" {
				if final.Status != "failed" || final.Code != "rollback_pre_cutover_http_error" {
					t.Fatalf("fallback %+v", final)
				}
				assertPromotionWeights(t, e, target, current, 0)
				return
			}
			if final.Status != "complete" || !final.PassedPreCutover() || final.Verification.Current == nil || final.Verification.Current.Status != "checking" {
				t.Fatalf("final %+v", final)
			}
			assertPromotionWeights(t, e, target, current, 100)
			e.s.servingPromotionProbe = func(context.Context, string, string, string) (routeprobe.ServingResult, error) {
				return routeprobe.ServingResult{DeploymentID: current.ID, HTTPStatus: 204}, nil
			}
			e.s.runRollbackHealthPass(ctx, e.store)
			if got := read(child.ID); got.Verification.Current.Successes != 1 || got.AutoUndoStatus != "" {
				t.Fatalf("undo health %+v", got)
			}
		})
	}
}
