//go:build metal

package runlifecycle_test

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// TestSourceDefaultShapeTemplatesMetal captures a template at the default Run
// shape (api.ExecutionMemoryDefaultMB, api.ExecutionEphemeralDiskDefaultMB)
// for every offered runtime and restores one default Run from each. A
// template matches a Run only on its exact shape, so the node24 512 MB shape
// production started with never served a default Run, and no evidence had
// restored a python or node22 template before production captures them.
func TestSourceDefaultShapeTemplatesMetal(t *testing.T) {
	extra := []api.ExecutionRuntime{api.ExecutionRuntimeNode22, api.ExecutionRuntimePython312, api.ExecutionRuntimePython313}
	configured := 0
	for _, rt := range extra {
		if os.Getenv("FAAS_TEST_EXECUTION_BASE_"+strings.ToUpper(string(rt))) != "" {
			configured++
		}
	}
	if configured == 0 && !releaseBinaries() {
		t.Skip("no per-runtime bases configured (FAAS_TEST_EXECUTION_BASE_<RUNTIME>)")
	}
	if configured != len(extra) {
		t.Fatalf("every runtime needs its base: %d of %d configured", configured, len(extra))
	}
	node := "export default () => ({version: process.versions.node.split('.')[0], uid: process.getuid()})"
	python := "import sys, os\ndef main(input, context):\n    return {\"version\": f\"{sys.version_info[0]}.{sys.version_info[1]}\", \"uid\": os.getuid()}\n"
	cases := []struct {
		rt              api.ExecutionRuntime
		source, version string
	}{
		{api.ExecutionRuntimeNode22, node, "22"},
		{api.ExecutionRuntimeNode24, node, "24"},
		{api.ExecutionRuntimePython312, python, "3.12"},
		{api.ExecutionRuntimePython313, python, "3.13"},
	}
	shapes := make([]api.ExecutionSnapshotShape, 0, len(cases))
	for _, c := range cases {
		shapes = append(shapes, api.ExecutionSnapshotShape{Runtime: c.rt, MemoryMB: api.ExecutionMemoryDefaultMB, EphemeralDiskMB: api.ExecutionEphemeralDiskDefaultMB})
	}
	raw, err := json.Marshal(shapes)
	if err != nil {
		t.Fatal(err)
	}
	// The later duplicate wins in the daemon's environment, replacing the
	// fixture's single node24 256 MB shape.
	f := startRunFixtureWithServices(t, true, nil, func(string) []string {
		return []string{"FAAS_EXECUTION_TEMPLATE_SHAPES=" + string(raw)}
	}, 0)
	if len(f.extraRuntimes) != len(extra) {
		t.Fatalf("fixture pinned %v", f.extraRuntimes)
	}
	if !t.Run("every_runtime_publishes_a_default_shape_template", func(t *testing.T) {
		store := state.NewPgStore(f.h.Pool)
		deadline := time.Now().Add(4 * time.Minute)
		for {
			records, err := store.RuntimeSnapshotRecords(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			ready := map[api.ExecutionRuntime]state.RuntimeSnapshotRecord{}
			for _, r := range records {
				if r.State == state.RuntimeSnapshotStateReady && r.MemoryMB == api.ExecutionMemoryDefaultMB && r.EphemeralDiskMB == api.ExecutionEphemeralDiskDefaultMB {
					ready[r.Runtime] = r
				}
			}
			if len(ready) == len(cases) {
				for _, c := range cases {
					r := ready[c.rt]
					if !r.Sanitized || !r.PayloadFree || r.NodeID == "" {
						t.Fatalf("%s template is not a sanitized, payload-free, node-local row: %+v", c.rt, r)
					}
					t.Logf("default shape template: runtime=%s mem_bytes=%d vmstate_bytes=%d", c.rt, r.MemBytes, r.VMStateBytes)
				}
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("ready default-shape templates: %d of %d", len(ready), len(cases))
			}
			time.Sleep(500 * time.Millisecond)
		}
	}) {
		return
	}
	for _, c := range cases {
		t.Run(string(c.rt)+"_default_run_restores", func(t *testing.T) {
			for i := range 2 {
				req := runRequest(c.source)
				req.Runtime = c.rt
				req.Limits.MemoryMB, req.Limits.EphemeralDiskMB = api.ExecutionMemoryDefaultMB, api.ExecutionEphemeralDiskDefaultMB
				row := f.wait(t, f.submit(t, fmt.Sprintf("default-shape-%s-%d", c.rt, i), req).ID, api.ExecutionStatusSucceeded)
				f.requireWakeMethod(t, row.ID, "restore")
				var result struct {
					Version string `json:"version"`
					UID     int    `json:"uid"`
				}
				if json.Unmarshal(row.Result, &result) != nil || result.Version != c.version || result.UID != 1000 {
					t.Fatalf("%s result %s", c.rt, row.Result)
				}
			}
		})
	}
	t.Run("payload_erasure_and_single_usage_entry", func(t *testing.T) { f.assertSettled(t) })
}
