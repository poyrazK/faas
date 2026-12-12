package main

// adr: 171

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/imagechain"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

type fakeBaseProducers map[string]state.BaseImageProducer

func (f fakeBaseProducers) GetCurrentBaseImageProducer(_ context.Context, key string) (state.BaseImageProducer, error) {
	p, ok := f[key]
	if !ok {
		return state.BaseImageProducer{}, state.ErrNotFound
	}
	return p, nil
}

func catalogProducer(key, base, init string) state.BaseImageProducer {
	return state.BaseImageProducer{Input: state.BaseImageProducerInput{
		Artifact:        imagechain.BaseArtifact{StorageKey: key, Digest: "sha256:" + base, Bytes: 1},
		GuestInitDigest: "sha256:" + init,
	}}
}

func TestExecutionArtifactCatalogResolvesFromCurrentRunnerBase(t *testing.T) {
	kernel, base, init := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	key := "base/runner-python313-" + runtime.GOARCH + ".ext4"
	env := map[string]string{executionKernelDigestEnv: "sha256:" + strings.ToUpper(kernel)}
	pinnedCalls := 0
	pinned := func(context.Context, api.ExecutionRuntime, api.ExecutionSnapshotShape) (sched.ExecutionRuntimeArtifacts, error) {
		pinnedCalls++
		return sched.ExecutionRuntimeArtifacts{BaseKey: "pinned"}, nil
	}
	catalog, err := newExecutionArtifactCatalog(fakeBaseProducers{key: catalogProducer(key, base, init)}, "1.17.0", func(k string) string { return env[k] }, pinned)
	if err != nil {
		t.Fatal(err)
	}
	shape := api.ExecutionSnapshotShape{Runtime: api.ExecutionRuntimePython313, MemoryMB: 512, EphemeralDiskMB: 512}
	got, err := catalog.resolve(context.Background(), api.ExecutionRuntimePython313, shape)
	if err != nil {
		t.Fatal(err)
	}
	want := sched.ExecutionRuntimeArtifacts{
		Profile: api.ExecutionProfileStandard, Architecture: runtime.GOARCH,
		KernelDigest: kernel, GuestExecutorDigest: init, BaseImageDigest: base,
		KernelKey: "kernel/1.17.0", BaseKey: key, LayerKey: "layers/run-python313.ext4", FCVersion: "1.17.0",
	}
	if got != want {
		t.Fatalf("artifacts = %+v\nwant %+v", got, want)
	}
	if pinnedCalls != 0 {
		t.Fatal("catalog runtime consulted the pinned path")
	}

	t.Run("runtime_without_staged_base_is_unavailable", func(t *testing.T) {
		shape := api.ExecutionSnapshotShape{Runtime: api.ExecutionRuntimeNode22, MemoryMB: 512, EphemeralDiskMB: 512}
		if _, err := catalog.resolve(context.Background(), api.ExecutionRuntimeNode22, shape); !errors.Is(err, sched.ErrExecutionRuntimeArtifactsUnavailable) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("operator_pin_wins", func(t *testing.T) {
		env["FAAS_EXECUTION_PYTHON313_BASE_KEY"] = "base/pinned.ext4"
		defer delete(env, "FAAS_EXECUTION_PYTHON313_BASE_KEY")
		if got, err := catalog.resolve(context.Background(), api.ExecutionRuntimePython313, shape); err != nil || got.BaseKey != "pinned" {
			t.Fatalf("pinned runtime = %+v, %v", got, err)
		}
	})
	t.Run("non_standard_profile_stays_pinned", func(t *testing.T) {
		data := api.ExecutionSnapshotShape{Profile: api.ExecutionProfilePythonDataV1, Runtime: api.ExecutionRuntimePython313, MemoryMB: 512, EphemeralDiskMB: 512}
		if got, err := catalog.resolve(context.Background(), api.ExecutionRuntimePython313, data); err != nil || got.BaseKey != "pinned" {
			t.Fatalf("profile = %+v, %v", got, err)
		}
	})
	t.Run("producer_without_guest_init_refused", func(t *testing.T) {
		broken := catalogProducer(key, base, "")
		c, _ := newExecutionArtifactCatalog(fakeBaseProducers{key: broken}, "1.17.0", func(k string) string { return env[k] }, pinned)
		if _, err := c.resolve(context.Background(), api.ExecutionRuntimePython313, shape); !errors.Is(err, sched.ErrExecutionRuntimeArtifactsUnavailable) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("unknown_firecracker_version_refused", func(t *testing.T) {
		c, _ := newExecutionArtifactCatalog(fakeBaseProducers{key: catalogProducer(key, base, init)}, "", func(k string) string { return env[k] }, pinned)
		if _, err := c.resolve(context.Background(), api.ExecutionRuntimePython313, shape); !errors.Is(err, sched.ErrExecutionRuntimeArtifactsUnavailable) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestExecutionArtifactCatalogNeedsKernelDigest(t *testing.T) {
	pinnedCalls := 0
	pinned := func(context.Context, api.ExecutionRuntime, api.ExecutionSnapshotShape) (sched.ExecutionRuntimeArtifacts, error) {
		pinnedCalls++
		return sched.ExecutionRuntimeArtifacts{}, errors.New("pinned")
	}
	catalog, err := newExecutionArtifactCatalog(fakeBaseProducers{}, "1.17.0", func(string) string { return "" }, pinned)
	if err != nil {
		t.Fatal(err)
	}
	shape := api.ExecutionSnapshotShape{Runtime: api.ExecutionRuntimeNode24, MemoryMB: 512, EphemeralDiskMB: 512}
	if _, err := catalog.resolve(context.Background(), api.ExecutionRuntimeNode24, shape); err == nil || pinnedCalls != 1 {
		t.Fatalf("without the kernel digest the pinned path must stay authoritative: %v, %d", err, pinnedCalls)
	}
	for _, bad := range []string{"replace-me", strings.Repeat("a", 63), strings.Repeat("g", 64)} {
		if _, err := newExecutionArtifactCatalog(fakeBaseProducers{}, "1.17.0", func(string) string { return bad }, pinned); err == nil {
			t.Fatalf("kernel digest %q accepted", bad)
		}
	}
}
