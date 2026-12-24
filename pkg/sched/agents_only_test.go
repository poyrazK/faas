// adr: 20261223120000
package sched

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state"
)

func agentsOnlyRelease(t *testing.T) (*state.MemStore, *fakeVMM, *fakeNotifier, *Engine, state.App, state.Deployment) {
	t.Helper()
	ctx := t.Context()
	store := state.NewMemStore()
	acct, err := store.CreateAccount(ctx, "agents@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "agents", Type: state.AppTypeApp, Status: state.AppActive,
		RAMMB: 256, MaxConcurrency: 2})
	if err != nil {
		t.Fatal(err)
	}
	if app, err = store.SettleAgentsOnlyApp(ctx, app.ID, true); err != nil {
		t.Fatal(err)
	}
	dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindTarball, Status: state.DeployPending,
		StageState: []byte(`{"current":"snapshot_prepare","current_started_at":"` + time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano) + `"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateDeploymentStatus(ctx, dep.ID, state.DeploySnapshotting, ""); err != nil {
		t.Fatal(err)
	}
	vmm, notifier := &fakeVMM{}, &fakeNotifier{}
	engine := newEngine(t, store, vmm, notifier, "1.10.0")
	// Any layer check would fail: there is no layer.
	engine.WithVerifier(&staleVerifier{reject: errors.New("no such layer")})
	return store, vmm, notifier, engine, app, dep
}

// §9 — the release is ready without a layer, an instance or a boot, and a
// lost hand-over is found by the recovery sweep.
func TestAgentsOnlyReleaseIsReadyWithoutABoot(t *testing.T) {
	for name, prime := range map[string]func(*testing.T, *Engine, state.App, state.Deployment) error{
		"notified": func(t *testing.T, e *Engine, app state.App, dep state.Deployment) error {
			return e.Prime(t.Context(), app.ID, dep.ID)
		},
		"recovered": func(t *testing.T, e *Engine, _ state.App, dep state.Deployment) error {
			loop := NewLoop(nil, e, testLog())
			err := loop.recoverPrimeCandidate(t.Context(), dep.ID, time.Now().Add(time.Minute))
			loop.WaitPrimes()
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			store, vmm, notifier, engine, app, dep := agentsOnlyRelease(t)
			if err := prime(t, engine, app, dep); err != nil {
				t.Fatal(err)
			}
			if notifier.count(db.NotifyDeploymentReady) != 1 {
				t.Fatalf("ready notifications = %d, want 1", notifier.count(db.NotifyDeploymentReady))
			}
			instances, err := store.ListInstancesForApp(t.Context(), app.ID)
			if err != nil || len(instances) != 0 || vmm.coldBoots != 0 {
				t.Fatalf("instances=%d boots=%d err=%v", len(instances), vmm.coldBoots, err)
			}
		})
	}
}

func TestAgentsOnlyAppNeverWakes(t *testing.T) {
	store, vmm, _, engine, app, dep := agentsOnlyRelease(t)
	if err := store.MarkDeploymentLive(t.Context(), dep.ID); err != nil {
		t.Fatal(err)
	}
	if res, err := engine.Wake(context.Background(), app.ID, "", "", ""); err == nil && !res.AtCapacity {
		t.Fatalf("wake = %+v; want a refusal", res)
	}
	instances, err := store.ListInstancesForApp(t.Context(), app.ID)
	if err != nil || len(instances) != 0 || vmm.coldBoots != 0 {
		t.Fatalf("instances=%d boots=%d err=%v", len(instances), vmm.coldBoots, err)
	}
}
