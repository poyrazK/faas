package apidserver

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
)

func TestAppRollbackTargetsAndLastHealthy(t *testing.T) {
	e, app, target, current := promotionFixture(t)
	ctx := t.Context()
	path := "/v1/apps/" + app.Slug + "/rollbacks/"
	completed := time.Now().UTC()
	if _, err := e.store.SafedeployStampRollout(ctx, target.ID, "complete", nil, &completed, nil, ""); err != nil {
		t.Fatal(err)
	}
	proof := api.PromotionServingVerification{Status: api.PromotionServingVerified, ExpectedDeploymentID: target.ID, ObservedDeploymentID: current.ID, CheckedAt: time.Now(), HTTPStatus: 200}
	e.s.recordRollbackServingProof(ctx, app, proof)
	unverified, err := e.store.AppRollbackTargets(ctx, app.AccountID, app.ID, current.ID)
	if err != nil || unverified.LastHealthyDeploymentID != "" {
		t.Fatalf("wrong deployment was credited: %+v %v", unverified, err)
	}
	proof.ObservedDeploymentID = target.ID
	proof.CheckedAt = time.Now()
	e.s.recordRollbackServingProof(ctx, app, proof)
	if _, err := e.store.UpdateDeploymentTraffic(ctx, current.ID, 100); err != nil {
		t.Fatal(err)
	}
	if err := e.store.MarkDeploymentLive(ctx, current.ID); err != nil {
		t.Fatal(err)
	}
	list := func() api.AppRollbackTargets {
		t.Helper()
		got := e.do(t, http.MethodGet, path+"targets", nil, nil)
		var out api.AppRollbackTargets
		if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &out) != nil || len(out.Targets) != 1 || out.CurrentDeploymentID != current.ID {
			t.Fatalf("targets: %d %s", got.Code, got.Body)
		}
		return out
	}
	got := list()
	if got.LastHealthyDeploymentID != target.ID || !got.Targets[0].Ready || got.Targets[0].AutomaticUntil == nil || got.Targets[0].Source != "promotion" {
		t.Fatalf("health: %+v", got)
	}
	hold := api.AppRollbackProtectionRequest{TargetDeploymentID: target.ID, TTLSeconds: 120}
	if r := e.do(t, http.MethodPost, path+"protect", hold, nil); r.Code != 200 || list().Targets[0].ManualUntil == nil {
		t.Fatalf("protect: %d %s", r.Code, r.Body)
	}
	targetUUID, currentUUID := uuid.MustParse(target.ID).String(), uuid.MustParse(current.ID).String()
	req := api.RollbackRequest{TargetDeploymentID: &targetUUID, ExpectedCurrentDeploymentID: &currentUUID, LastHealthy: true}
	send := func(body api.RollbackRequest, want int) {
		t.Helper()
		got := e.do(t, http.MethodPost, "/v1/apps/"+app.Slug+"/rollback", body, nil)
		if got.Code != want {
			t.Fatalf("rollback wanted %d, got %d %s", want, got.Code, got.Body)
		}
	}
	bad := req
	bad.ExpectedCurrentDeploymentID = &target.ID
	send(bad, http.StatusConflict)
	bad = req
	bad.AcknowledgeReleases = true
	send(bad, http.StatusBadRequest)
	verifier := e.s.rollbackArtifactVerifier
	e.s.rollbackArtifactVerifier = stubRollbackArtifactVerifier{err: storage.ErrNotFound}
	blocked := list().Targets[0]
	if blocked.Ready || blocked.BlockerCode != api.CodeRollbackTargetUnavailable {
		t.Fatalf("missing artifact: %+v", blocked)
	}
	send(req, http.StatusConflict)
	if ops, err := e.store.ListPendingCheckedRollbacks(ctx); err != nil || len(ops) != 0 {
		t.Fatalf("unexpected rollback: %v %v", ops, err)
	}
	e.s.rollbackArtifactVerifier = verifier
	send(req, http.StatusAccepted)
}
