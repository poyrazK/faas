package apidserver_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// Prod hunt r85: a variable set after a deploy made the app crash; the
// first-wake rollback reverted the innocent code while the config guard
// closed clean. A release whose config changed after it was created is left
// to that change's guard while the guard watches.
func TestRollbackOn5xxLeavesAConfigChangeToItsGuard(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	t.Cleanup(apidserver.WithTestRecipient(t))
	ctx := context.Background()
	previous := apidserver.MustSeedDeployment(t, e, "r85-app")
	if err := (*e.Store()).MarkDeploymentLive(ctx, previous.ID); err != nil {
		t.Fatal(err)
	}
	app, _ := (*e.Store()).AppBySlug(ctx, "r85-app")
	release, err := (*e.Store()).CreateDeployment(ctx, state.Deployment{
		AppID: app.ID, ImageDigest: "sha256:" + apidserver.Repeat("e", 64), Kind: state.DeploymentKindImage,
		Status: state.DeployBuilding, CreatedAt: time.Now().UTC().Add(-time.Minute), RollbackOn5xx: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := (*e.Store()).MarkDeploymentLive(ctx, release.ID); err != nil {
		t.Fatal(err)
	}
	if err := (*e.Store()).MarkDeploymentSuperseded(ctx, previous.ID); err != nil {
		t.Fatal(err)
	}
	if rec := e.Do(t, http.MethodPut, "/v1/apps/r85-app/env/CRASH", api.PutAppEnvRequest{Value: "1"}, nil); rec.Code != http.StatusOK {
		t.Fatalf("guarded env write = %d %s", rec.Code, rec.Body)
	}
	guard, err := (*e.Store()).LatestConfigGuard(ctx, app.ID, "default")
	if err != nil || guard.Status != state.ConfigGuardWatching {
		t.Fatalf("guard after the write = %+v, %v; want watching", guard, err)
	}
	store := &rollbackOn5xxTestStore{MemStore: (*e.Store()), requests: 40, serverErrors: 38}
	(*(*e.S()).Store()) = store
	for range 2 {
		if err := (*e.S()).RollbackOn5xxSweep(ctx, rollbackOn5xxSweepAt()); err != nil {
			t.Fatal(err)
		}
	}
	got, err := (*e.Store()).DeploymentByID(ctx, release.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastAutoRollbackReason != "" || got.Status != state.DeployLive {
		t.Fatalf("release under a watching config guard = status %s reason %q; want live, no code rollback", got.Status, got.LastAutoRollbackReason)
	}
}
