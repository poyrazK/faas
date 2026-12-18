// adr: 20261116192126 amendment 7
package sched_test

import (
	"context"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

// TestWakeRetiresARunningCacheCaptures pins that a managed cache comes back
// empty after a crash or node loss while it runs: once a VM of it is
// RUNNING, every live capture of its deployment (other CPU platforms
// included) is retired, so the next wake cold-boots instead of rolling back.
// That holds when the VM was restored and when it cold-booted, including a
// node-local restore fallback that keeps its capture for other nodes. An
// ordinary app keeps its snapshots.
func TestWakeRetiresARunningCacheCaptures(t *testing.T) {
	for _, tc := range []struct {
		name                string
		cache, coldFallback bool
		wantLive            int
	}{
		{name: "cache restored", cache: true, wantLive: 0},
		{name: "cache cold-booted by a node-local fallback", cache: true, coldFallback: true, wantLive: 0},
		{name: "ordinary app", wantLive: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			store := state.NewMemStore()
			_, app, _ := sched.SeedApp(t, store, api.PlanPro, 256, 2)
			seed := state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:abc", Status: state.DeployPending}
			if tc.cache {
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
			if tc.coldFallback {
				vmm.SetNodeLocalColdFallback()
			}
			e := sched.XNewEngine(t, store, vmm, &sched.FakeNotifier{}, "1.10.0")
			if _, err := e.Wake(ctx, app.ID, "", "", ""); err != nil {
				t.Fatalf("Wake: %v", err)
			}
			e.WaitCacheCaptureRetires()
			rows, err := state.LiveSnapshotsForTier(ctx, store, dep.ID, state.SnapshotTierInit)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != tc.wantLive {
				t.Fatalf("live snapshots after the wake = %d, want %d", len(rows), tc.wantLive)
			}
		})
	}
}
