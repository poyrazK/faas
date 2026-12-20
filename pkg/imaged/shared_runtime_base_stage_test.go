package imaged

import (
	"context"
	"testing"

	"github.com/google/uuid"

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
// same attempt's layer build staged while the base's producers are
// unchanged. A moved producer (another release's node published the key),
// a different base, or an attempt with no record (resumed after a restart)
// stages as before, so a stale base is still refused (runtime_base_retry.go).
func TestRuntimeBaseStagedThisAttempt(t *testing.T) {
	h, store, _, _, ref := verifiedBaseFixture(t, "complete")
	const baseKey, digestKey = "base/verified.ext4", "base/verified.digest"
	staged, err := h.EnsureBaseExt4(t.Context(), ref, baseKey, digestKey, "", "", "")
	if err != nil || staged.Producer.ID == "" {
		t.Fatalf("stage base: producer=%q err=%v", staged.Producer.ID, err)
	}
	attempt := func(runtime string, result BaseStageResult) context.Context {
		ctx := withStagedRuntimeBase(t.Context())
		h.noteStagedRuntimeBase(ctx, runtime, result)
		return ctx
	}
	parentMoved := staged
	parentMoved.Producer.Input.ParentProducerID = "parent-from-another-release"
	noProducer := staged
	noProducer.Producer.ID = ""
	for _, tc := range []struct {
		name    string
		ctx     context.Context
		runtime string
		want    bool
	}{
		{"unchanged since this attempt staged it", attempt(RuntimeNode22, staged), RuntimeNode22, true},
		{"another base staged", attempt(RuntimePython312, staged), RuntimeNode22, false},
		{"parent producer moved", attempt(RuntimeNode22, parentMoved), RuntimeNode22, false},
		{"staging result without a producer", attempt(RuntimeNode22, noProducer), RuntimeNode22, false},
		{"resumed attempt without a record", withStagedRuntimeBase(t.Context()), RuntimeNode22, false},
		{"no attempt", t.Context(), RuntimeNode22, false},
	} {
		if got := h.runtimeBaseStagedThisAttempt(tc.ctx, tc.runtime); got != tc.want {
			t.Errorf("%s: staged = %v, want %v", tc.name, got, tc.want)
		}
	}

	// Another release's node publishes a different producer for the key.
	ctx := attempt(RuntimeNode22, staged)
	in := staged.Producer.Input
	in.ID = uuid.NewString()
	if _, err := store.PublishBaseImageProducer(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	if h.runtimeBaseStagedThisAttempt(ctx, RuntimeNode22) {
		t.Fatal("a key whose producer moved counted as staged")
	}
}

// ensureDeploymentRuntimeBaseForDeployment returns without staging when the
// attempt's record still holds; without one it stages the runner base.
func TestEnsureDeploymentRuntimeBaseSkipsBaseStagedThisAttempt(t *testing.T) {
	h, _, _, _, ref := verifiedBaseFixture(t, "complete")
	h.runtimeBaseStagingEnabled = true
	staged, err := h.EnsureBaseExt4(t.Context(), ref, "base/verified.ext4", "base/verified.digest", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	ctx := withStagedRuntimeBase(t.Context())
	h.noteStagedRuntimeBase(ctx, RuntimeNode22, staged)
	app := state.App{Slug: "node-source", Type: state.AppTypeApp}
	dep := state.Deployment{ID: "dep-1", Kind: state.DeploymentKindTarball, RuntimeBase: RuntimeNode22}
	if err := h.ensureDeploymentRuntimeBaseForDeployment(ctx, app, dep); err != nil {
		t.Fatalf("skip: %v", err)
	}
	be, err := h.storageFor()
	if err != nil {
		t.Fatal(err)
	}
	key := sched.BaseKeyForArch(RuntimeNode22, oci.ImageArchitecture)
	if _, err := be.Get(t.Context(), key); err == nil {
		t.Fatalf("staged %s although this attempt had staged it", key)
	}
	// Without the record the same call stages node22 (this fixture cannot
	// pull it, so staging fails rather than skipping).
	if err := h.ensureDeploymentRuntimeBaseForDeployment(t.Context(), app, dep); err == nil {
		if _, getErr := be.Get(t.Context(), key); getErr != nil {
			t.Fatal("no record, yet the runner base was neither staged nor attempted")
		}
	}
}
