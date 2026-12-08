// adr: 20261116192126 amendments 7, 9
package sched_test

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

// A resize or update replaces a cache's VM. The replaced VM's writes are
// paused and the new VM holds the data, so every read the old VM still
// answers is stale. It is stopped at once, even with a client busy on it,
// and never parked: a park would capture an older copy of the data. An
// ordinary app's busy instance keeps its request grace.
func TestSupersededCacheVMStopsAtOnceWithoutCapture(t *testing.T) {
	defer sched.SetSupersededDrainPoll(time.Hour)()
	for _, tc := range []struct {
		name  string
		cache bool
		want  state.State
	}{
		{name: "cache", cache: true, want: state.StateStopped},
		{name: "ordinary app", want: state.StateRunning},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			mem := state.NewMemStore()
			acct, err := mem.CreateAccount(ctx, "drain-cache@example.com", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			app, err := mem.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "sessions", RAMMB: 256, MaxConcurrency: 5, IdleTimeoutS: 60})
			if err != nil {
				t.Fatal(err)
			}
			seed := state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:old", Status: state.DeployLive}
			if tc.cache {
				seed.ImageDigest = api.ManagedValkeyImage
				seed.OverrideEntrypoint = api.ManagedValkeyServerCommand(192, "allkeys-lru")
				seed.OverridePort = api.ManagedValkeyPort
			}
			dep, err := mem.CreateDeployment(ctx, seed)
			if err != nil {
				t.Fatal(err)
			}
			vmm := &sched.FakeVMM{}
			e := sched.XNewEngine(t, mem, vmm, &sched.FakeNotifier{}, "1.10.0")
			res, err := e.AdmitInstance(ctx, app.ID, "", "", sched.TriggerGateway)
			if err != nil {
				t.Fatalf("AdmitInstance: %v", err)
			}
			captures := *vmm.Snapshots()
			loop := sched.NewLoop(nil, e, nil).WithInstanceActivity(supersededActivity{res.InstanceID: {Inflight: 1}})
			loop.DrainSupersededDeployment(ctx, dep.ID, time.Now().Add(time.Minute))
			if got := supersededInstanceState(ctx, t, mem, res.InstanceID); got != string(tc.want) {
				t.Fatalf("busy superseded instance = %s, want %s", got, tc.want)
			}
			if got := *vmm.Snapshots(); got != captures {
				t.Fatalf("drain captured %d snapshots, want none", got-captures)
			}
		})
	}
}

// A managed cache's park keeps one capture, the init capture of its final
// memory: a warm capture earlier in the park would be an older second copy,
// left live beside the running VM when fresh traffic cancels the park.
func TestManagedCacheParkTakesNoWarmCapture(t *testing.T) {
	for _, tc := range []struct {
		name     string
		cache    bool
		wantWarm int
	}{
		{name: "cache", cache: true, wantWarm: 0},
		{name: "ordinary app", wantWarm: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := state.NewMemStore()
			acct, app, dep := sched.SeedApp(t, store, api.PlanPro, 256, 5)
			sched.EnableWarmSnapshot(t, store, app.ID)
			if tc.cache {
				if _, err := store.CreateManagedValkeyCache(t.Context(), state.ManagedValkeyCache{
					AppID: app.ID, AccountID: acct.ID, MemoryMB: 192, EvictionPolicy: "allkeys-lru",
				}); err != nil {
					t.Fatal(err)
				}
			}
			vmm := &sched.FakeVMM{}
			e := sched.XNewEngine(t, store, vmm, &sched.FakeNotifier{}, "1.10.0")
			id := sched.PrimeRunPlusFrameworkReady(t, store, vmm, &sched.FakeNotifier{}, e, app.ID, dep.ID)
			if err := e.Park(context.Background(), id); err != nil {
				t.Fatal(err)
			}
			if got := *vmm.WarmSnapshots(); got != tc.wantWarm {
				t.Fatalf("warm captures at park = %d, want %d", got, tc.wantWarm)
			}
		})
	}
}
