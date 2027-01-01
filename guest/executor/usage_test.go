package executor

import (
	"encoding/json"
	"runtime"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executionproto"
)

// Every result carries the interpreter's CPU time and peak memory. Production
// recorded 0 for both on every Run until 2026-12-22.
func TestResultReportsCPUTimeAndPeakMemory(t *testing.T) {
	// The shell burns CPU and holds a 40 MB variable. The result path is the
	// third argument the executor appends ($0 is the source path).
	const work = `x=$(head -c 40000000 /dev/zero | tr '\0' a); i=0; while [ $i -lt 100000 ]; do i=$((i+1)); done; `
	for _, tc := range []struct {
		name, script string
		maxOutput    int
		want         api.ExecutionStatus
		failure      string
	}{
		{"succeeded", work + `printf null > "$2"`, 4096, api.ExecutionStatusSucceeded, ""},
		{"failed", work + `exit 7`, 4096, api.ExecutionStatusFailed, "guest_error"},
		{"no result", work, 4096, api.ExecutionStatusFailed, "guest_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := New()
			e.resolve = func(executionproto.Request) (string, []string, string, error) {
				return "/bin/sh", []string{"-c", tc.script}, nodeSourceName, nil
			}
			result, err := e.Handle(t.Context(), executionproto.Request{
				Version: executionproto.Version, ExecutionID: "usage", Runtime: api.ExecutionRuntimeNode22,
				Source: "unused", Input: json.RawMessage("null"), TimeoutMS: 30000, MaxOutput: tc.maxOutput,
				NetworkMode: api.ExecutionNetworkNone,
			}, nil, nil)
			if err != nil || result.Status != tc.want || result.FailureCode != tc.failure {
				t.Fatalf("status = %s, failure = %q, err = %v; want %s, %q", result.Status, result.FailureCode, err, tc.want, tc.failure)
			}
			if result.Usage.CPUTimeMS <= 0 {
				t.Errorf("cpu_time_ms = %d, want the CPU time used", result.Usage.CPUTimeMS)
			}
			if runtime.GOOS == "linux" && result.Usage.PeakMemoryMB < 38 {
				t.Errorf("peak_memory_mb = %d, want at least the 38 MiB the program held", result.Usage.PeakMemoryMB)
			}
		})
	}
}

func TestProcessUsageWithoutAProcess(t *testing.T) {
	if cpu, peak := processUsage(nil, 0); cpu != 0 || peak != 0 {
		t.Fatalf("usage = %d ms, %d MB; want 0, 0", cpu, peak)
	}
}
