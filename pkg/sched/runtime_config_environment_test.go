// adr: 568 — environment intent and runtime ownership contracts.
package sched_test

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

func runtimeEnvironmentDeployment(t *testing.T, store state.Store, appID, scope string) state.Deployment {
	t.Helper()
	deployment, err := store.CreateDeployment(t.Context(), state.Deployment{AppID: appID, Scope: scope,
		Kind: state.DeploymentKindImage, ImageDigest: "sha256:abc", Status: state.DeployLive})
	if err != nil {
		t.Fatal(err)
	}
	return deployment
}

func TestRefreshRuntimeConfigForEnvironmentPreservesNeighborsAndIdleDeployments(t *testing.T) {
	store := state.NewMemStore()
	account, app, _ := sched.SeedApp(t, store, api.PlanPro, 256, 5)
	production := runtimeEnvironmentDeployment(t, store, app.ID, "production")
	idleCanary := runtimeEnvironmentDeployment(t, store, app.ID, "production")
	staging := runtimeEnvironmentDeployment(t, store, app.ID, "staging")
	if err := store.UpsertAppEnvInScope(t.Context(), account.ID, app.ID, "production", "MODE", "old"); err != nil {
		t.Fatal(err)
	}
	vmm := &sched.FakeVMM{}
	engine := sched.XNewEngine(t, store, vmm, &sched.FakeNotifier{}, "1.10.0")
	old, err := engine.Wake(t.Context(), app.ID, production.ID, "production", sched.TriggerAppWake)
	if err != nil {
		t.Fatal(err)
	}
	neighbor, err := engine.Wake(t.Context(), app.ID, staging.ID, "staging", sched.TriggerAppWake)
	if err != nil {
		t.Fatal(err)
	}
	neighborBoot, err := store.CreateInstance(t.Context(), app.ID, staging.ID, string(state.StateWaking), 256, "test-node", uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertAppEnvInScope(t.Context(), account.ID, app.ID, "production", "MODE", "approved"); err != nil {
		t.Fatal(err)
	}
	if _, err := state.InvalidateAppSnapshotsInScope(t.Context(), store, app.ID, "production"); err != nil {
		t.Fatal(err)
	}
	(*vmm.ColdBootHook()) = func() {
		instance, err := store.InstanceByID(t.Context(), old.InstanceID)
		if err != nil || instance.State != string(state.StateRunning) {
			t.Errorf("predecessor withdrawn before replacement became ready: %+v %v", instance, err)
		}
	}
	wakeID := uuid.NewString()
	// Exercise the actual durable event decoder, not only the engine method.
	raw, _ := json.Marshal(state.EnvironmentGitOpsRuntimeRequest{AppID: app.ID, WakeID: wakeID, Scope: "production"})
	loop := sched.NewLoop(nil, engine, sched.TestLog())
	if err := loop.HandleRuntimeConfigRestart(t.Context(), db.Notification{Channel: db.NotifyRuntimeConfigRestart, Payload: string(raw)}); err != nil {
		t.Fatal(err)
	}
	for id, expected := range map[string]string{old.InstanceID: string(state.StateStopped), neighbor.InstanceID: string(state.StateRunning), neighborBoot.ID: string(state.StateWaking)} {
		instance, err := store.InstanceByID(t.Context(), id)
		if err != nil || instance.State != expected {
			t.Fatalf("instance %s: %+v %v; want %s", id, instance, err, expected)
		}
	}
	instances, err := store.ListInstancesForApp(t.Context(), app.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, instance := range instances {
		if instance.DeploymentID == idleCanary.ID {
			t.Fatal("refresh booted a previously idle canary")
		}
	}
	if (*vmm.ColdBoots()) != 3 || (*vmm.Destroys()) != 1 || (*vmm.Snapshots()) != 0 || (*vmm.WarmSnapshots()) != 0 {
		t.Fatalf("unexpected VM work: cold=%d destroy=%d snapshots=%d warm=%d", (*vmm.ColdBoots()), (*vmm.Destroys()), (*vmm.Snapshots()), (*vmm.WarmSnapshots()))
	}
	if err := loop.HandleRuntimeConfigRestart(t.Context(), db.Notification{Payload: string(raw)}); err != nil || (*vmm.ColdBoots()) != 3 {
		t.Fatalf("duplicate delivery booted again: cold=%d %v", (*vmm.ColdBoots()), err)
	}
}

func TestRefreshRuntimeConfigForEnvironmentPreservesScaleToZero(t *testing.T) {
	for _, status := range []state.AppStatus{state.AppActive, state.AppEvictedCold} {
		t.Run(string(status), func(t *testing.T) {
			store := state.NewMemStore()
			_, app, _ := sched.SeedApp(t, store, api.PlanPro, 256, 1)
			runtimeEnvironmentDeployment(t, store, app.ID, "production")
			if _, err := store.UpdateApp(t.Context(), app.ID, state.UpdateAppParams{Status: &status}); err != nil {
				t.Fatal(err)
			}
			vmm := &sched.FakeVMM{}
			engine := sched.XNewEngine(t, store, vmm, &sched.FakeNotifier{}, "1.10.0")
			out, err := engine.RefreshRuntimeConfigForEnvironment(t.Context(), app.ID, uuid.NewString(), "production")
			current, readErr := store.AppByID(t.Context(), app.ID)
			if err != nil || out.Instance != nil || readErr != nil || current.Status != status || (*vmm.ColdBoots()) != 0 || (*vmm.Restores()) != 0 || (*vmm.Destroys()) != 0 {
				t.Fatalf("cold environment was activated: %+v %+v %v %v", out, current, err, readErr)
			}
		})
	}
}

func TestRefreshRuntimeConfigForEnvironmentRejectsInvalidScope(t *testing.T) {
	engine := &sched.Engine{}
	for _, scope := range []string{"default", "../production", "Production", ""} {
		if _, err := engine.RefreshRuntimeConfigForEnvironment(t.Context(), "app", uuid.NewString(), scope); err == nil {
			t.Fatalf("invalid scope %q accepted", scope)
		}
	}
}

// apid claims the whole app (active → evicted_cold) when it queues a scoped
// refresh. If the scope's last instance stops before schedd handles it, the
// refresh finds nothing of the scope resident; it must hand the app back to
// active while another environment still serves, or the reaper parks
// production.
func TestScopedRefreshWithNothingResidentReleasesTheClaim(t *testing.T) {
	store := state.NewMemStore()
	_, app, _ := sched.SeedApp(t, store, api.PlanPro, 256, 5)
	production := runtimeEnvironmentDeployment(t, store, app.ID, "production")
	runtimeEnvironmentDeployment(t, store, app.ID, "staging")
	vmm := &sched.FakeVMM{}
	engine := sched.XNewEngine(t, store, vmm, &sched.FakeNotifier{}, "1.10.0")
	serving, err := engine.Wake(t.Context(), app.ID, production.ID, "production", sched.TriggerAppWake)
	if err != nil {
		t.Fatal(err)
	}
	claimed := state.AppEvictedCold
	if _, err := store.UpdateApp(t.Context(), app.ID, state.UpdateAppParams{Status: &claimed}); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.RefreshRuntimeConfigForEnvironment(t.Context(), app.ID, uuid.NewString(), "staging"); err != nil {
		t.Fatal(err)
	}
	current, err := store.AppByID(t.Context(), app.ID)
	if err != nil || current.Status != state.AppActive {
		t.Fatalf("app after an empty staging refresh = %+v %v, want active", current, err)
	}
	instance, err := store.InstanceByID(t.Context(), serving.InstanceID)
	if err != nil || instance.State != string(state.StateRunning) {
		t.Fatalf("production instance = %+v %v, want running", instance, err)
	}
}
