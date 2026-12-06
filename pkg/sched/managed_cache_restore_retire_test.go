// adr: 20261116192126 amendment 7
package sched_test

import (
	"context"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

// TestWakeRetiresARestoredCacheCapture pins that a managed cache comes back
// empty after a crash or node loss while it runs: once a VM restored from a
// capture is RUNNING, the capture and every other live capture of the
// deployment (other CPU platforms included) are retired, so the next wake
// cold-boots instead of rolling back to the last park. An ordinary app keeps
// its snapshots.
func TestWakeRetiresARestoredCacheCapture(t *testing.T) {
	for _, cache := range []bool{true, false} {
		ctx := context.Background()
		store := state.NewMemStore()
		_, app, _ := sched.SeedApp(t, store, api.PlanPro, 256, 2)
		seed := state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:abc", Status: state.DeployPending}
		if cache {
			seed.ImageDigest = api.ManagedValkeyImage
			seed.OverrideEntrypoint = api.ManagedValkeyServerCommand(192, "allkeys-lru")
			seed.OverridePort = api.ManagedValkeyPort
		}
		dep, err := store.CreateDeployment(ctx, seed)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
			t.Fatal(err)
		}
		for i, model := range []string{"", "Other CPU"} {
			if _, err := store.CreateSnapshot(ctx, state.Snapshot{
				DeploymentID: dep.ID, FCVersion: "1.10.0", MemBytes: 256 << 20, CPUModel: model,
				StorageKey: state.SnapshotCaptureMemKey(dep.ID, state.SnapshotTierInit, []string{"c1", "c2"}[i]),
				Tier:       state.SnapshotTierInit,
			}); err != nil {
				t.Fatal(err)
			}
		}
		vmm := &sched.FakeVMM{}
		e := sched.XNewEngine(t, store, vmm, &sched.FakeNotifier{}, "1.10.0")
		if _, err := e.Wake(ctx, app.ID, "", "", ""); err != nil {
			t.Fatalf("cache=%v: Wake: %v", cache, err)
		}
		if *vmm.Restores() != 1 {
			t.Fatalf("cache=%v: restores = %d, want the capture restored", cache, *vmm.Restores())
		}
		rows, err := state.LiveSnapshotsForTier(ctx, store, dep.ID, state.SnapshotTierInit)
		if err != nil {
			t.Fatal(err)
		}
		want := 2
		if cache {
			want = 0
		}
		if len(rows) != want {
			t.Fatalf("cache=%v: live snapshots after the wake = %d, want %d", cache, len(rows), want)
		}
	}
}
