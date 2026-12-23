package apidserver

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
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

func TestDatabaseSwitchProofRequiresAttributedFailure(t *testing.T) {
	e, app, target, current := promotionFixture(t)
	ctx := t.Context()
	finished := time.Now().UTC().Truncate(time.Microsecond)
	start := finished.Add(-time.Second)
	if _, err := e.store.SafedeployStampRollout(ctx, target.ID, "complete", nil, &start, nil, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.store.RecordAppRollbackHealth(ctx, app.AccountID, app.ID, target.ID, "promotion", true, start); err != nil {
		t.Fatal(err)
	}
	list := func() api.AppRollbackTargets {
		t.Helper()
		got, err := e.store.AppRollbackTargets(ctx, app.AccountID, app.ID, current.ID)
		if err != nil || len(got.Targets) != 1 {
			t.Fatalf("target lookup: %+v %v", got, err)
		}
		return got
	}
	initial := list()
	if initial.LastHealthyDeploymentID != target.ID || initial.Targets[0].AutomaticUntil == nil {
		t.Fatalf("missing original hold: %+v", initial)
	}
	failure := api.DatabaseSwitchProbe{
		Path: "/ready", Status: api.PromotionServingFailed, HTTPStatus: 503,
		ObservedDeploymentID: uuid.MustParse(target.ID).String(), CheckedAt: finished.Add(-time.Microsecond),
	}
	unknown, wrong, stale := failure, failure, failure
	unknown.ObservedDeploymentID = ""
	wrong.ObservedDeploymentID = current.ID
	stale.CheckedAt = start
	run := &api.DatabaseSwitchVerificationRun{Status: "failed", StartedAt: start.Add(time.Microsecond), FinishedAt: &finished, LastFailure: &stale}
	sw := state.DatabaseSwitch{AccountID: app.AccountID, AppID: app.ID, TargetDeploymentID: target.ID, Verification: &api.DatabaseSwitchVerification{Current: run}}
	for _, tc := range []struct {
		name, code string
		probes     []api.DatabaseSwitchProbe
	}{
		{name: "timeout without probes", code: "health_timeout"},
		{name: "unattributed response", code: "health_http_error", probes: []api.DatabaseSwitchProbe{unknown}},
		{name: "different revision", code: "health_wrong_revision", probes: []api.DatabaseSwitchProbe{wrong}},
		{name: "binding changed", code: "health_database_changed", probes: []api.DatabaseSwitchProbe{failure}},
		{name: "outdated observation", code: "health_http_error", probes: []api.DatabaseSwitchProbe{stale}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run.Code, run.Probes = tc.code, tc.probes
			e.s.recordRollbackSwitchProof(ctx, sw)
			// Checked code rollbacks share HTTP evidence attribution.
			op := api.RollbackOperation{AppID: app.ID, TargetDeploymentID: target.ID, Verification: sw.Verification}
			e.s.recordRollbackHealthResult(ctx, state.RollbackHealthClaim{Operation: op, AccountID: app.AccountID}, op, nil)
			got := list()
			p := got.Targets[0]
			if got.LastHealthyDeploymentID != target.ID || p.Health != "healthy" || p.Source != "promotion" ||
				p.AutomaticUntil == nil || !p.AutomaticUntil.Equal(*initial.Targets[0].AutomaticUntil) {
				t.Fatalf("inconclusive check displaced the hold: %+v", got)
			}
		})
	}
	run.Code, run.Probes = "health_http_error", []api.DatabaseSwitchProbe{failure}
	e.s.recordRollbackSwitchProof(ctx, sw)
	got := list()
	p := got.Targets[0]
	if got.LastHealthyDeploymentID != "" || p.Health != "failed" || p.Source != "database_switch" || p.AutomaticUntil != nil ||
		p.ObservedAt == nil || !p.ObservedAt.Equal(failure.CheckedAt) {
		t.Fatalf("attributed failure did not replace prior health: %+v", got)
	}

	// The first path passed before the attributed 503 and the second
	// passed later. The whole round cannot displace the newer failure.
	ready, orders := failure, failure
	ready.Status, ready.HTTPStatus, ready.CheckedAt = api.PromotionServingVerified, 204, failure.CheckedAt.Add(-time.Microsecond)
	orders.Path, orders.Status, orders.HTTPStatus, orders.CheckedAt = "/orders", api.PromotionServingVerified, 204, finished
	completedLater := time.Now().UTC()
	run.FinishedAt = &completedLater
	run.Status, run.Code, run.Probes = "passed", "", []api.DatabaseSwitchProbe{ready, orders}
	e.s.recordRollbackSwitchProof(ctx, sw)
	if got := list(); got.Targets[0].Health != "failed" || got.Targets[0].AutomaticUntil != nil {
		t.Fatalf("stale success displaced a newer failure: %+v", got)
	}
	ready.CheckedAt = orders.CheckedAt
	run.Probes[0] = ready
	e.s.recordRollbackSwitchProof(ctx, sw)
	if got := list(); got.Targets[0].Health != "healthy" || got.Targets[0].ObservedAt == nil ||
		!got.Targets[0].ObservedAt.Equal(ready.CheckedAt) {
		t.Fatalf("fresh successful round did not become the health evidence: %+v", got)
	}
}
