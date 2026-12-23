//go:build metal

package runlifecycle_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// TestSourceRuntimeBasesMetal cold boots one Run in every offered runtime on
// its own runner base (ADR-171 amendment 4). In release mode those are the
// release's signed bases, so the evidence covers each runtime production
// offers, not only node24, the template runtime.
func TestSourceRuntimeBasesMetal(t *testing.T) {
	want := []api.ExecutionRuntime{api.ExecutionRuntimeNode22, api.ExecutionRuntimePython312, api.ExecutionRuntimePython313}
	configured := 0
	for _, rt := range want {
		if os.Getenv("FAAS_TEST_EXECUTION_BASE_"+strings.ToUpper(string(rt))) != "" {
			configured++
		}
	}
	if configured == 0 && !releaseBinaries() {
		t.Skip("no per-runtime bases configured (FAAS_TEST_EXECUTION_BASE_<RUNTIME>)")
	}
	if configured != len(want) {
		t.Fatalf("every runtime needs its base: %d of %d configured", configured, len(want))
	}
	f := newRunFixture(t)
	if len(f.extraRuntimes) != len(want) {
		t.Fatalf("fixture pinned %v", f.extraRuntimes)
	}
	cases := []struct {
		rt      api.ExecutionRuntime
		source  string
		version string
	}{
		{api.ExecutionRuntimeNode22, "export default () => ({version: process.versions.node.split('.')[0], uid: process.getuid()})", "22"},
		{api.ExecutionRuntimeNode24, "export default () => ({version: process.versions.node.split('.')[0], uid: process.getuid()})", "24"},
		{api.ExecutionRuntimePython312, "import sys, os\ndef main(input, context):\n    return {\"version\": f\"{sys.version_info[0]}.{sys.version_info[1]}\", \"uid\": os.getuid()}\n", "3.12"},
		{api.ExecutionRuntimePython313, "import sys, os\ndef main(input, context):\n    return {\"version\": f\"{sys.version_info[0]}.{sys.version_info[1]}\", \"uid\": os.getuid()}\n", "3.13"},
	}
	for _, c := range cases {
		t.Run(string(c.rt)+"_cold_boot", func(t *testing.T) {
			req := runRequest(c.source)
			req.Runtime = c.rt
			row := f.wait(t, f.submit(t, "runtime-"+string(c.rt), req).ID, api.ExecutionStatusSucceeded)
			var result struct {
				Version string `json:"version"`
				UID     int    `json:"uid"`
			}
			if json.Unmarshal(row.Result, &result) != nil || result.Version != c.version || result.UID != 1000 {
				t.Fatalf("%s result %s", c.rt, row.Result)
			}
		})
	}
	t.Run("payload_erasure_and_single_usage_entry", func(t *testing.T) { f.assertSettled(t) })
}
