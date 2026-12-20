//go:build !no_pg

package state_test

// adr: 20261219113705 amendment 1

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

// TestPgStopAppScopeCascadesRunningBuild: stopping a scope runs a cancel's
// cascade, so a staging build that is running is cancelled and its builder
// VM gets a durable cleanup row (code review of #9035).
func TestPgStopAppScopeCascadesRunningBuild(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	_, appID, depID := seedPendingDeployPg(t, s, ctx, "stop-scope-build")
	if _, err := pool.Exec(ctx, `update deployments set scope = 'staging' where id = $1`, depID); err != nil {
		t.Fatal(err)
	}
	buildID := seedBuildPg(t, s, ctx, depID)
	if _, err := s.ClaimQueuedBuild(ctx, buildID); err != nil {
		t.Fatalf("ClaimQueuedBuild: %v", err)
	}
	app, err := s.AppByID(ctx, appID)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.StopAppScope(ctx, state.AppScopeStop{AccountID: app.AccountID, OrgID: app.OrgID, AppID: appID, Scope: "staging", Principal: app.AccountID})
	if err != nil || got.Cancelled != 1 {
		t.Fatalf("stop staging = %+v %v, want 1 cancelled", got, err)
	}
	build, err := s.BuildByID(ctx, buildID)
	if err != nil || build.Status != state.BuildCancelled {
		t.Fatalf("build after the stop = %q %v, want %q", build.Status, err, state.BuildCancelled)
	}
	var cleanup int
	if err := pool.QueryRow(ctx, `select count(*) from builder_vm_cleanup where build_id = $1`, buildID).Scan(&cleanup); err != nil || cleanup != 1 {
		t.Fatalf("builder VM cleanup rows = %d %v, want 1", cleanup, err)
	}
}
