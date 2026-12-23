// adr: 1741 — a boot admitted from schedd's owner cache publishes on the
// app's runtime generation instead of the fence's reads, and writes nothing
// when the generation moved.
package state_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestMemGenerationGuardedPublication(t *testing.T) {
	testGenerationGuardedPublication(t, state.NewMemStore())
}

func testGenerationGuardedPublication(t *testing.T, store runtimeAppEnvTestStore) {
	generations := store.(state.AppRuntimeGenerationReader)
	configs := store.(state.DeploymentRuntimeConfigStore)
	f := seedRuntimeAppEnv(t, store)
	node := runtimeSecretNodeForTest(t, store)
	startup := &state.DeploymentRuntimeConfig{
		Variables: map[string]state.DeploymentRuntimeConfigEntry{"MODE": {Origin: api.ReleaseDiffProjectEnvironmentConfig, Fingerprint: strings.Repeat("a", 64)}},
		Secrets:   map[string]state.DeploymentRuntimeConfigEntry{},
	}
	generation := func(t *testing.T) int64 {
		t.Helper()
		g, err := generations.AppRuntimeGeneration(t.Context(), f.app.ID)
		if err != nil {
			t.Fatal(err)
		}
		return g
	}

	t.Run("flag without the guard is refused", func(t *testing.T) {
		p := seedRuntimeInstancePublication(t, store, f, f.deployments["stage"], node)
		p.GenerationGuarded = true
		if _, err := store.PublishOwnedInstanceRuntime(t.Context(), p); !errors.Is(err, state.ErrInvalidArgument) {
			t.Fatalf("guarded publication without a guard = %v, want ErrInvalidArgument", err)
		}
		assertRuntimePublicationUnchanged(t.Context(), t, store, p)
	})

	t.Run("moved generation writes nothing", func(t *testing.T) {
		p := seedRuntimeInstancePublication(t, store, f, f.deployments["stage"], node)
		p.GenerationGuarded = true
		p.ReleaseConfig = startup
		provisional := seedPublicationBoost(t, store, &p)
		ctx := state.WithRuntimeGenerationGuard(t.Context(), f.app.ID, generation(t))
		// A new deployment moves the generation but neither this
		// deployment's fence nor its plan, so only the generation can refuse
		// this publication.
		if _, err := store.CreateDeployment(t.Context(), state.Deployment{AppID: f.app.ID, Scope: "production", Kind: state.DeploymentKindImage}); err != nil {
			t.Fatal(err)
		}
		if _, err := store.PublishOwnedInstanceRuntime(ctx, p); !errors.Is(err, state.ErrRuntimeGenerationMoved) {
			t.Fatalf("publication on a moved generation = %v, want ErrRuntimeGenerationMoved", err)
		}
		assertRuntimePublicationUnchanged(t.Context(), t, store, p)
		assertPublicationBoost(t, store, p.InstanceID, provisional)
		if _, err := configs.DeploymentRuntimeConfig(t.Context(), p.Fence.DeploymentID); !errors.Is(err, state.ErrNotFound) {
			t.Fatalf("refused publication left startup evidence: %v", err)
		}
		// The same publication through the fence still succeeds.
		p.GenerationGuarded = false
		p.ReleaseConfig = nil
		if published, err := store.PublishOwnedInstanceRuntime(ctx, p); err != nil || published.State != string(state.StateRunning) {
			t.Fatalf("fenced publication after the refusal = %+v, %v", published, err)
		}
		assertPublicationBoost(t, store, p.InstanceID, p.StartupCPUBoostUntil)
	})

	t.Run("no new deadline returns the provisional reservation", func(t *testing.T) {
		p := seedRuntimeInstancePublication(t, store, f, f.deployments["stage"], node)
		p.GenerationGuarded = true
		provisional := seedPublicationBoost(t, store, &p)
		p.StartupCPUBoostUntil = time.Time{}
		ctx := state.WithRuntimeGenerationGuard(t.Context(), f.app.ID, generation(t))
		got, err := store.PublishOwnedInstanceRuntime(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		assertReturnedBoost(t, got, provisional)
		assertPublicationBoost(t, store, p.InstanceID, provisional)
	})

	t.Run("held generation publishes", func(t *testing.T) {
		p := seedRuntimeInstancePublication(t, store, f, f.deployments["stage"], node)
		p.GenerationGuarded = true
		p.ReleaseConfig = startup
		seedPublicationBoost(t, store, &p)
		// A boot publishes the inputs it delivered; the receipt commits with it.
		inputs := state.RuntimeConfigInputs{Scope: "stage", Boundary: time.Now().UTC().Truncate(time.Microsecond),
			Variables: map[string]string{"MODE": "guarded"}, SecretVersions: map[string]int64{}, SecretRefs: map[string]string{}, AllSecrets: true}
		p.Inputs = &inputs
		ctx := state.WithRuntimeGenerationGuard(t.Context(), f.app.ID, generation(t))
		published, err := store.PublishOwnedInstanceRuntime(ctx, p)
		if err != nil || published.State != string(state.StateRunning) || published.Netns != p.Netns || published.GuestUID != p.GuestUID {
			t.Fatalf("guarded publication = %+v, %v; want RUNNING with its runtime", published, err)
		}
		assertPublicationBoost(t, store, p.InstanceID, p.StartupCPUBoostUntil)
		assertReturnedBoost(t, published, p.StartupCPUBoostUntil)
		receipt, exists, err := store.(state.RuntimeConfigReceiptStore).InstanceRuntimeConfigReceipt(t.Context(), p.InstanceID)
		if err != nil || !exists || receipt.Variables["MODE"] != "guarded" {
			t.Fatalf("receipt after a guarded publication = %+v, %v, %v", receipt, exists, err)
		}
		// Publishing the same instance again finds it RUNNING and changes nothing.
		if _, err := store.PublishOwnedInstanceRuntime(ctx, p); !errors.Is(err, state.ErrConflict) {
			t.Fatalf("second guarded publication = %v, want ErrConflict", err)
		}
		saved, err := configs.DeploymentRuntimeConfig(t.Context(), p.Fence.DeploymentID)
		if err != nil || !saved.RecordedAt.Equal(published.StartedAt) || !reflect.DeepEqual(saved.Variables, startup.Variables) {
			t.Fatalf("startup evidence = %+v, %v", saved, err)
		}
		restart := seedRuntimeInstancePublication(t, store, f, f.deployments["stage"], node)
		restart.ReleaseConfig = &state.DeploymentRuntimeConfig{}
		if _, err := store.PublishOwnedInstanceRuntime(t.Context(), restart); err != nil {
			t.Fatal(err)
		}
		after, err := configs.DeploymentRuntimeConfig(t.Context(), p.Fence.DeploymentID)
		if err != nil || !reflect.DeepEqual(saved, after) {
			t.Fatalf("restart changed startup evidence: %+v, %v", after, err)
		}
	})
}
