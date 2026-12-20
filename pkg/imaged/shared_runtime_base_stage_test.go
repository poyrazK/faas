package imaged

import (
	"context"
	"testing"

	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-1500 (H10-140): schedd boots a shared-runtime source deployment on its
// runner base, so imaged stages that base rather than the minimal one the app
// row alone would select.
func TestEnsureDeploymentRuntimeBaseStagesSharedRunnerBase(t *testing.T) {
	hs := newBaseHarness(t, newTwoLayerPuller(t), &callCountingBuilder{})
	hs.h.runtimeBaseStagingEnabled = true
	app := state.App{Slug: "node-source", Type: state.AppTypeApp}
	dep := state.Deployment{ID: "dep-1", Kind: state.DeploymentKindTarball, RuntimeBase: RuntimeNode22}

	if err := hs.h.ensureDeploymentRuntimeBaseForDeployment(context.Background(), app, dep); err != nil {
		t.Fatalf("ensureDeploymentRuntimeBaseForDeployment: %v", err)
	}
	key := sched.BaseKeyForArch(RuntimeNode22, oci.ImageArchitecture)
	if _, err := hs.be.Get(context.Background(), key); err != nil {
		t.Fatalf("runner base not staged at %s: %v", key, err)
	}
}

// The scan step of an image preparation attempt skips the runner base the
// same attempt's layer build already staged; any other base, or an attempt
// with no such record (resumed after a restart), stages as before.
func TestEnsureDeploymentRuntimeBaseSkipsBaseStagedThisAttempt(t *testing.T) {
	cases := []struct {
		name      string
		ctx       func() context.Context
		wantStage bool
	}{
		{"staged this attempt", func() context.Context {
			ctx := withStagedRuntimeBase(context.Background())
			noteStagedRuntimeBase(ctx, RuntimeNode22)
			return ctx
		}, false},
		{"another base staged", func() context.Context {
			ctx := withStagedRuntimeBase(context.Background())
			noteStagedRuntimeBase(ctx, RuntimePython312)
			return ctx
		}, true},
		{"resumed attempt without a record", func() context.Context {
			return withStagedRuntimeBase(context.Background())
		}, true},
		{"no attempt", context.Background, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			builder := &callCountingBuilder{}
			hs := newBaseHarness(t, newTwoLayerPuller(t), builder)
			hs.h.runtimeBaseStagingEnabled = true
			app := state.App{Slug: "node-source", Type: state.AppTypeApp}
			dep := state.Deployment{ID: "dep-1", Kind: state.DeploymentKindTarball, RuntimeBase: RuntimeNode22}

			if err := hs.h.ensureDeploymentRuntimeBaseForDeployment(tc.ctx(), app, dep); err != nil {
				t.Fatalf("ensureDeploymentRuntimeBaseForDeployment: %v", err)
			}
			key := sched.BaseKeyForArch(RuntimeNode22, oci.ImageArchitecture)
			_, err := hs.be.Get(context.Background(), key)
			if staged := err == nil; staged != tc.wantStage || (builder.calls > 0) != tc.wantStage {
				t.Fatalf("staged=%v builds=%d; want staged=%v", staged, builder.calls, tc.wantStage)
			}
		})
	}
}

func TestStagedRuntimeBaseRecordIgnoresEmptyRuntime(t *testing.T) {
	ctx := withStagedRuntimeBase(context.Background())
	noteStagedRuntimeBase(ctx, "")
	if runtimeBaseStagedThisAttempt(ctx, "") {
		t.Fatal("an empty runtime counted as staged")
	}
	noteStagedRuntimeBase(context.Background(), RuntimeNode22) // no record: no panic
}
