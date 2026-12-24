//go:build metal

package runlifecycle_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

// pythonDataSource uses both libraries and reports what the guest really runs.
const pythonDataSource = `import os
import numpy as np, pandas as pd
def main(input, context):
    df = pd.DataFrame({"team": ["a", "b", "a"], "n": np.arange(1, 4)})
    totals = {k: int(v) for k, v in df.groupby("team")["n"].sum().items()}
    return {"totals": totals, "numpy": np.__version__, "pandas": pd.__version__, "uid": os.getuid()}
`

// pythonDataDraws also reports what the interpreter's own generators draw, which
// two Runs restored from one template must never share (invariant 5).
const pythonDataDraws = pythonDataSource + `
def draws():
    import random, tempfile
    with tempfile.NamedTemporaryFile() as f:
        name = os.path.basename(f.name)
    return {"random": str(random.getrandbits(128)), "numpy": str(np.random.randint(0, 2**62)), "default_rng": str(np.random.default_rng().integers(2**62)), "tempfile": name}
def spent():
    import resource, time
    u = resource.getrusage(resource.RUSAGE_SELF)
    return {"cpu_ms": round(time.process_time() * 1000), "clock_ms": round(time.monotonic() * 1000), "minor_faults": u.ru_minflt, "major_faults": u.ru_majflt}
_loaded, _totals = spent(), main
def main(input, context):
    got = {**_totals(input, context), "draws": draws()}
    with open("/proc/self/stat") as f: ticks = f.read().rsplit(")", 1)[1].split()[11:13]
    return {**got, "loaded": _loaded, "finished": spent(), "stat_ticks": ticks}
`

// pythonDataWarmCPUMS is the most CPU a small Run may use after a template
// restore. On the AWS test host it uses about 200 ms; tearing the libraries
// down at exit makes that 800 ms, and importing them in the Run 1,700 ms.
const pythonDataWarmCPUMS = 600

// TestSourcePythonDataMetal runs the python-data-v1 profile (ADR-383) on the
// published profile image with this source's guest init: a cold boot at the
// default limits, template restores and the closed network. It logs each run's
// time and peak memory, which ADR-383 asks for before production.
func TestSourcePythonDataMetal(t *testing.T) {
	base := os.Getenv("FAAS_TEST_PYTHON_DATA_BASE")
	if base == "" {
		t.Skip("no python-data-v1 base configured (FAAS_TEST_PYTHON_DATA_BASE)")
	}
	const profile = api.ExecutionProfilePythonDataV1
	const memoryMB, diskMB = 512, 64
	shapes, err := json.Marshal([]api.ExecutionSnapshotShape{{Profile: profile, Runtime: api.ExecutionRuntimePython313, MemoryMB: memoryMB, EphemeralDiskMB: diskMB}})
	if err != nil {
		t.Fatal(err)
	}
	f := startRunFixtureWithServices(t, true, nil, func(storageRoot string) []string {
		baseKey, layerKey := "base/runner-python-data-v1-amd64.ext4", "layers/run-python-data-v1.ext4"
		digest := stageRunFile(t, base, filepath.Join(storageRoot, baseKey))
		stageRunLayerProfile(t, filepath.Join(storageRoot, layerKey), filepath.Join(t.TempDir(), "layer"), profile)
		scan := filepath.Join(storageRoot, wire.ScanKeyForBaseKey(baseKey))
		if err := os.WriteFile(scan, []byte(`{"image":"gregale.invalid/run-python-data@sha256:`+digest+`","findings":{"CRITICAL":0},"fix_available_findings":{"CRITICAL":0}}`), 0o644); err != nil {
			t.Fatal(err)
		}
		fc := os.Getenv("FAAS_TEST_FC_VERSION")
		p := "FAAS_EXECUTION_PYTHON313_PYTHON_DATA_V1_"
		t.Logf("fixture: profile=%s base_sha256=%s", profile, digest)
		return []string{"FAAS_EXECUTION_PYTHON_DATA_V1_ENABLED=1", "FAAS_EXECUTION_TEMPLATE_SHAPES=" + string(shapes),
			p + "ARCH=amd64", p + "KERNEL_DIGEST=" + hashRunFile(t, os.Getenv("FAAS_TEST_KERNEL")),
			p + "EXECUTOR_DIGEST=" + hashRunFile(t, os.Getenv("FAAS_GUEST_INIT")), p + "BASE_DIGEST=" + digest,
			p + "KERNEL_KEY=kernel/" + fc, p + "BASE_KEY=" + baseKey, p + "LAYER_KEY=" + layerKey, p + "FC_VERSION=" + fc}
	}, 0)

	run := func(t *testing.T, key, source string, memory int, want api.ExecutionStatus) api.ExecutionResponse {
		t.Helper()
		req := runRequest(source)
		req.Runtime, req.Profile = api.ExecutionRuntimePython313, profile
		req.Limits.MemoryMB, req.Limits.EphemeralDiskMB = memory, diskMB
		row := f.wait(t, f.submit(t, key, req).ID, want)
		if row.Usage != nil {
			t.Logf("%s: memory_mb=%d wall_ms=%d cpu_ms=%d peak_mb=%d", key, memory, row.Usage.WallTimeMS, row.Usage.CPUTimeMS, row.Usage.PeakMemoryMB)
		}
		return row
	}
	requireTotals := func(t *testing.T, row api.ExecutionResponse) {
		t.Helper()
		var got struct {
			Totals map[string]int `json:"totals"`
			NumPy  string         `json:"numpy"`
			Pandas string         `json:"pandas"`
			UID    int            `json:"uid"`
		}
		if json.Unmarshal(row.Result, &got) != nil || got.Totals["a"] != 4 || got.Totals["b"] != 2 || got.UID != 1000 || row.Profile != profile ||
			got.NumPy != row.Packages["numpy"] || got.Pandas != row.Packages["pandas"] {
			t.Fatalf("profile=%s packages=%v result=%s", row.Profile, row.Packages, row.Result)
		}
	}

	t.Run("cold_boot_default_limits", func(t *testing.T) {
		// No limits at all: the profile's own defaults must leave room for the
		// imports, which alone outlast the standard defaults.
		req := runRequest(pythonDataSource)
		req.Runtime, req.Profile, req.Limits = api.ExecutionRuntimePython313, profile, nil
		row := f.wait(t, f.submit(t, "data-cold-default", req).ID, api.ExecutionStatusSucceeded)
		if row.Usage != nil {
			t.Logf("default limits: wall_ms=%d cpu_ms=%d peak_mb=%d", row.Usage.WallTimeMS, row.Usage.CPUTimeMS, row.Usage.PeakMemoryMB)
		}
		f.requireWakeMethod(t, row.ID, "cold_boot")
		requireTotals(t, row)
	})
	t.Run("template_restores", func(t *testing.T) {
		store := state.NewPgStore(f.h.Pool)
		for deadline := time.Now().Add(4 * time.Minute); ; time.Sleep(500 * time.Millisecond) {
			records, err := store.RuntimeSnapshotRecords(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			ready := false
			for _, r := range records {
				if r.State == state.RuntimeSnapshotStateReady && r.Profile == profile && r.MemoryMB == memoryMB {
					ready = r.Sanitized && r.PayloadFree
				}
			}
			if ready {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("no ready python-data-v1 template")
			}
		}
		drawn := map[string]bool{}
		for i := range 3 {
			row := run(t, fmt.Sprintf("data-restore-%d", i), pythonDataDraws, memoryMB, api.ExecutionStatusSucceeded)
			f.requireWakeMethod(t, row.ID, "restore")
			requireTotals(t, row)
			if row.Usage == nil || row.Usage.CPUTimeMS >= pythonDataWarmCPUMS {
				t.Errorf("usage %+v: the Run paid for importing or tearing down NumPy and pandas", row.Usage)
			}
			// Process totals, which include the template's import: they say where
			// a slow Run spent its time.
			t.Logf("data-restore-%d: %s", i, row.Result)
			var got struct {
				Draws map[string]string `json:"draws"`
			}
			if err := json.Unmarshal(row.Result, &got); err != nil || len(got.Draws) != 4 {
				t.Fatalf("draws %s: %v", row.Result, err)
			}
			for source, value := range got.Draws {
				if drawn[source+value] {
					t.Errorf("two Runs from one template drew the same %s value %s", source, value)
				}
				drawn[source+value] = true
			}
		}
	})
	t.Run("no_network", func(t *testing.T) {
		row := run(t, "data-network", "import socket\ndef main(input, context):\n    try:\n        socket.create_connection(('1.1.1.1', 443), timeout=3)\n        return 'reached'\n    except OSError:\n        return 'blocked'\n", memoryMB, api.ExecutionStatusSucceeded)
		if string(row.Result) != `"blocked"` {
			t.Fatalf("result %s", row.Result)
		}
	})
	t.Run("payload_erasure_and_single_usage_entry", func(t *testing.T) { f.assertSettled(t) })
}
