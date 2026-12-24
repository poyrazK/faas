package apidserver

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

type appRollbackTrafficStore struct {
	MemStore *state.MemStore
	reads    int
}

func (s *appRollbackTrafficStore) ObserveRollbackTraffic(context.Context, api.RollbackOperation) (state.RollbackTrafficObservation, error) {
	s.reads++
	return state.RollbackTrafficObservation{Generation: 37}, nil
}

func TestCheckedRollbackLiveTrafficAPI(t *testing.T) {
	ctx := t.Context()
	e, app, deploy := codeRollbackHealthFixture(t, []string{"/ready"})
	target, current := deploy(), deploy()
	path := "/v1/apps/" + app.Slug + "/rollback"
	req := api.RollbackRequest{TargetDeploymentID: &target.ID, ExpectedCurrentDeploymentID: &current.ID, VerifyLiveTraffic: true}
	post := func(want int) api.DeploymentResponse {
		t.Helper()
		res := e.do(t, http.MethodPost, path, req, nil)
		var got api.DeploymentResponse
		if res.Code != want || want == 202 && json.Unmarshal(res.Body.Bytes(), &got) != nil {
			t.Fatalf("want %d, got %d %s", want, res.Code, res.Body)
		}
		return got
	}
	post(400)
	req.Verify, req.VerifyLatency, req.VerifyLiveTraffic = true, true, false
	post(400) // latency requires the production traffic gate
	req.VerifyLatency = false
	req.Verify, req.UndoOnLiveTrafficFailure, req.VerifyLiveTraffic = true, true, false
	post(400)
	req.VerifyLiveTraffic = true
	post(503) // no live traffic reader
	store := &appRollbackTrafficStore{MemStore: e.store}
	wrapped := statetest.NewMem(store)
	e.s.store = wrapped
	post(503) // the reversal must support zero-traffic probes
	e.s.WithRouteProbes(preparedRollbackSender{})
	req.Progressive = true
	post(503) // a reader alone must never fall back to a single cutover
	req.Progressive = false
	post(409) // no route monitor
	rev := int64(0)
	cfg := api.SetRouteMonitorRequest{Enabled: true, ExpectedRevision: &rev, Routes: []api.RouteMonitorRoute{{Method: "POST", Path: "/checkout", MaxP95MS: 500}}}
	set := func() {
		t.Helper()
		c, err := store.MemStore.SetRouteMonitor(ctx, app.AccountID, app.ID, cfg)
		if err != nil {
			t.Fatal(err)
		}
		rev = c.Revision
	}
	set()
	post(409) // latency alone cannot authorize an undo
	req.VerifyLatency = true
	post(409) // a p95 opt-in still does not authorize undo on latency
	budget := int64(500)
	cfg.Routes[0].Max5xxRateBPS = &budget
	cfg.Routes[0].MaxP95MS = 0
	set()
	post(409) // requested p95 verification cannot silently become 5xx-only
	cfg.Routes[0].MaxP95MS = 500
	set()
	resp := post(202)
	op := resp.RollbackOperation
	if op == nil || op.LiveTraffic == nil || !op.LiveTraffic.VerifyLatency || op.LiveTraffic.MonitorRevision != rev || !op.UndoOnLiveTrafficFailure || op.UndoOnHealthFailure {
		t.Fatalf("receipt %+v", op)
	}
	if err := store.MemStore.MarkDeploymentLive(ctx, target.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.s.checkedRollbackSweep(ctx); err != nil {
		t.Fatal(err)
	}
	claims, err := store.MemStore.ClaimRollbackHealth(ctx, 1)
	if err != nil || len(claims) != 1 {
		t.Fatalf("claims %+v %v", claims, err)
	}
	run := *claims[0].Operation.Verification.Current
	finish := run.StartedAt.Add(time.Minute)
	run.Status, run.Rounds, run.Successes, run.StableSince, run.FinishedAt = "passed", 3, 3, &run.StartedAt, &finish
	run.Probes = []api.DatabaseSwitchProbe{{Path: "/ready", CheckedAt: finish, Status: api.PromotionServingVerified, HTTPStatus: 204, ObservedDeploymentID: target.ID}}
	saved, err := store.MemStore.FinishRollbackHealth(ctx, claims[0], run)
	if err != nil || saved.VerifiedProduction() {
		t.Fatalf("early success %+v %v", saved, err)
	}
	budget++
	set()
	e.s.runRollbackHealthPass(ctx, wrapped)
	status := e.do(t, http.MethodGet, path+"s/"+op.ID, nil, nil)
	var got api.RollbackOperation
	if status.Code != 200 || json.Unmarshal(status.Body.Bytes(), &got) != nil || store.reads != 1 || got.LiveTraffic == nil || got.LiveTraffic.Reason != "monitor_changed" || got.AutoUndoStatus != "skipped" || got.UndoOperationID != "" || got.VerifiedProduction() {
		t.Fatalf("changed monitor %d %s", status.Code, status.Body)
	}
	assertPromotionWeights(t, e, target, current, 0)
}
