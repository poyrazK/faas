package apidserver_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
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
		Status: state.DeployBuilding, CreatedAt: previous.CreatedAt.Add(time.Microsecond), RollbackOn5xx: true,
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
	if err != nil || guard.Status != state.ConfigGuardWatching || !guard.LastChangeAt.After(release.CreatedAt) {
		t.Fatalf("guard after the write = %+v, %v; want watching, changed after the release (%s)", guard, err, release.CreatedAt)
	}
	store := &rollbackOn5xxTestStore{MemStore: (*e.Store()), requests: 40, serverErrors: 38}
	(*(*e.S()).Store()) = statetest.NewMem(store)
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
		latest, _ := (*e.Store()).LatestConfigGuard(ctx, app.ID, "default")
		candidates, _ := (*e.Store()).ListRollbackOn5xxCandidates(ctx, time.Hour, 10)
		t.Fatalf("release under a watching config guard = status %s reason %q; want live, no code rollback\nrelease created %s scope %q\nguard %s scope %q last change %s\ncandidates %+v",
			got.Status, got.LastAutoRollbackReason, got.CreatedAt, got.Scope, latest.Status, latest.Scope, latest.LastChangeAt, candidates)
	}
}

// Code review of r85: a guard that restored the config stopped owning the
// failure. While the code keeps failing after the restore, the release is
// rolled back; before the fix a restored guard kept rollback-on-5xx off for
// good.
func TestRollbackOn5xxJudgesTheCodeAfterARestoredGuard(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	t.Cleanup(apidserver.WithTestRecipient(t))
	ctx := context.Background()
	previous := apidserver.MustSeedDeployment(t, e, "r85-restored")
	if err := (*e.Store()).MarkDeploymentLive(ctx, previous.ID); err != nil {
		t.Fatal(err)
	}
	app, _ := (*e.Store()).AppBySlug(ctx, "r85-restored")
	release, err := (*e.Store()).CreateDeployment(ctx, state.Deployment{
		AppID: app.ID, ImageDigest: "sha256:" + apidserver.Repeat("f", 64), Kind: state.DeploymentKindImage,
		Status: state.DeployBuilding, CreatedAt: previous.CreatedAt.Add(time.Microsecond), RollbackOn5xx: true,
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
	if rec := e.Do(t, http.MethodPut, "/v1/apps/r85-restored/env/CRASH", api.PutAppEnvRequest{Value: "1"}, nil); rec.Code != http.StatusOK {
		t.Fatalf("guarded env write = %d %s", rec.Code, rec.Body)
	}
	guard, err := (*e.Store()).LatestConfigGuard(ctx, app.ID, "default")
	if err != nil || !guard.LastChangeAt.After(release.CreatedAt) {
		t.Fatalf("guard after the write = %+v, %v; want one changed after the release (%s)", guard, err, release.CreatedAt)
	}
	if closed, err := (*e.Store()).CloseConfigGuard(ctx, guard.ID, state.ConfigGuardRestored, []byte(`{}`), 0, time.Now().UTC()); err != nil || !closed {
		t.Fatalf("close guard = %v, %v", closed, err)
	}
	var logs bytes.Buffer
	*(*e.S()).Log() = slog.New(slog.NewTextHandler(&logs, nil))
	store := &rollbackOn5xxTestStore{MemStore: (*e.Store()), requests: 40, serverErrors: 38}
	(*(*e.S()).Store()) = statetest.NewMem(store)
	for range 2 {
		if err := (*e.S()).RollbackOn5xxSweep(ctx, rollbackOn5xxSweepAt()); err != nil {
			t.Fatal(err)
		}
	}
	got, err := (*e.Store()).DeploymentByID(ctx, release.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastAutoRollbackReason == "" {
		t.Fatalf("release still failing after a restored guard = status %s; want a code rollback; log:\n%s", got.Status, logs.String())
	}
}
