package main

// adr: 171

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"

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
	t.Run("data_profile_uses_its_own_base", func(t *testing.T) {
		data := api.ExecutionSnapshotShape{Profile: api.ExecutionProfilePythonDataV1, Runtime: api.ExecutionRuntimePython313, MemoryMB: 512, EphemeralDiskMB: 512}
		// The plain python313 base must never stand in for the profile's.
		if _, err := catalog.resolve(context.Background(), api.ExecutionRuntimePython313, data); !errors.Is(err, sched.ErrExecutionRuntimeArtifactsUnavailable) {
			t.Fatalf("unstaged profile: err = %v", err)
		}
		dataKey, dataBase := "base/runner-python-data-v1-"+runtime.GOARCH+".ext4", strings.Repeat("d", 64)
		c, _ := newExecutionArtifactCatalog(fakeBaseProducers{key: catalogProducer(key, base, init), dataKey: catalogProducer(dataKey, dataBase, init)}, "1.17.0", func(k string) string { return env[k] }, pinned)
		got, err := c.resolve(context.Background(), api.ExecutionRuntimePython313, data)
		if err != nil {
			t.Fatal(err)
		}
		if got.Profile != api.ExecutionProfilePythonDataV1 || got.BaseKey != dataKey || got.BaseImageDigest != dataBase || got.LayerKey != "layers/run-python-data-v1.ext4" {
			t.Fatalf("artifacts = %+v", got)
		}
		env["FAAS_EXECUTION_PYTHON313_PYTHON_DATA_V1_BASE_KEY"] = "base/pinned.ext4"
		defer delete(env, "FAAS_EXECUTION_PYTHON313_PYTHON_DATA_V1_BASE_KEY")
		if got, err := c.resolve(context.Background(), api.ExecutionRuntimePython313, data); err != nil || got.BaseKey != "pinned" {
			t.Fatalf("pinned profile = %+v, %v", got, err)
		}
		if got, err := c.resolve(context.Background(), api.ExecutionRuntimePython313, shape); err != nil || got.BaseKey != key {
			t.Fatalf("a profile pin changed plain python313: %+v, %v", got, err)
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

type fakeNodeBases struct {
	calls int
	base  sched.ExecutionBase
	err   error
	node  string
}

func (f *fakeNodeBases) DescribeExecutionBase(_ context.Context, nodeID, _ string) (sched.ExecutionBase, error) {
	f.calls++
	f.node = nodeID
	return f.base, f.err
}

// ADR-171 amendment 7: production 2026-12-21, rc.415 beside rc.416. The
// current producer named the other node's node24 base, so every template
// capture on this node failed the backing check and every run cold booted.
func TestExecutionArtifactCatalogKeysByTheBaseThisNodeBoots(t *testing.T) {
	kernel, fleet, fleetInit := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	local, localInit := strings.Repeat("d", 64), strings.Repeat("e", 64)
	key := "base/runner-node24-" + runtime.GOARCH + ".ext4"
	env := map[string]string{executionKernelDigestEnv: kernel}
	shape := api.ExecutionSnapshotShape{Runtime: api.ExecutionRuntimeNode24, MemoryMB: 128, EphemeralDiskMB: 64}
	newCatalog := func(t *testing.T, bases nodeExecutionBases) *executionArtifactCatalog {
		t.Helper()
		c, err := newExecutionArtifactCatalog(fakeBaseProducers{key: catalogProducer(key, fleet, fleetInit)}, "1.17.0", func(k string) string { return env[k] }, nil)
		if err != nil {
			t.Fatal(err)
		}
		return c.withNodeBases(bases, "bhs-3")
	}

	t.Run("node_base_wins_over_the_fleet_producer", func(t *testing.T) {
		bases := &fakeNodeBases{base: sched.ExecutionBase{BaseDigest: "sha256:" + strings.ToUpper(local), GuestInitDigest: localInit}}
		got, err := newCatalog(t, bases).resolve(context.Background(), api.ExecutionRuntimeNode24, shape)
		if err != nil {
			t.Fatal(err)
		}
		if got.BaseImageDigest != local || got.GuestExecutorDigest != localInit || got.BaseKey != key {
			t.Fatalf("artifacts = %+v, want this node's base %s / guest-init %s", got, local, localInit)
		}
		if bases.node != "bhs-3" {
			t.Fatalf("asked node %q, want this node", bases.node)
		}
	})
	t.Run("answers_are_cached_for_claims", func(t *testing.T) {
		bases := &fakeNodeBases{base: sched.ExecutionBase{BaseDigest: local, GuestInitDigest: localInit}}
		c := newCatalog(t, bases)
		now := time.Unix(1_000, 0)
		c.now = func() time.Time { return now }
		for range 3 {
			if _, err := c.resolve(context.Background(), api.ExecutionRuntimeNode24, shape); err != nil {
				t.Fatal(err)
			}
		}
		if bases.calls != 1 {
			t.Fatalf("vmmd asked %d times within the TTL, want 1", bases.calls)
		}
		now = now.Add(nodeExecutionBaseTTL)
		if _, err := c.resolve(context.Background(), api.ExecutionRuntimeNode24, shape); err != nil {
			t.Fatal(err)
		}
		if bases.calls != 2 {
			t.Fatalf("vmmd asked %d times after the TTL, want 2", bases.calls)
		}
	})
	for _, tc := range []struct {
		name string
		base sched.ExecutionBase
		err  error
	}{
		{"older_vmmd_keeps_the_producer", sched.ExecutionBase{}, errors.New("rpc error: code = Unimplemented")},
		{"unadopted_base_keeps_the_producer", sched.ExecutionBase{}, errors.New("rpc error: code = FailedPrecondition")},
		{"malformed_answer_keeps_the_producer", sched.ExecutionBase{BaseDigest: "nothex", GuestInitDigest: localInit}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bases := &fakeNodeBases{base: tc.base, err: tc.err}
			c := newCatalog(t, bases)
			got, err := c.resolve(context.Background(), api.ExecutionRuntimeNode24, shape)
			if err != nil {
				t.Fatalf("a node that cannot name its base must not fail the run: %v", err)
			}
			if got.BaseImageDigest != fleet || got.GuestExecutorDigest != fleetInit {
				t.Fatalf("artifacts = %+v, want the fleet producer", got)
			}
			if _, err := c.resolve(context.Background(), api.ExecutionRuntimeNode24, shape); err != nil || bases.calls != 1 {
				t.Fatalf("failure not cached: calls=%d err=%v", bases.calls, err)
			}
		})
	}
	t.Run("no_node_id_keeps_the_producer", func(t *testing.T) {
		bases := &fakeNodeBases{base: sched.ExecutionBase{BaseDigest: local, GuestInitDigest: localInit}}
		c, _ := newExecutionArtifactCatalog(fakeBaseProducers{key: catalogProducer(key, fleet, fleetInit)}, "1.17.0", func(k string) string { return env[k] }, nil)
		got, err := c.withNodeBases(bases, " ").resolve(context.Background(), api.ExecutionRuntimeNode24, shape)
		if err != nil || got.BaseImageDigest != fleet || bases.calls != 0 {
			t.Fatalf("artifacts = %+v, calls=%d, err=%v", got, bases.calls, err)
		}
	})
}
