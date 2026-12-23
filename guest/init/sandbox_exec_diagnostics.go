package main

import (
	"os"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// Each launch owns a fresh leaf, so these counters cover exactly one run.
// Read only at exit, while the leaf still exists. Missing controllers or
// malformed readings must not turn a successful command into a failure.
func readSandboxDiagnostics(leaf string) *api.SandboxCommandDiagnostics {
	root, err := os.OpenRoot(leaf)
	if err != nil {
		return nil
	}
	defer func() { _ = root.Close() }()
	read := func(name string) string {
		b, err := root.ReadFile(name)
		if err != nil {
			return ""
		}
		return string(b)
	}
	cpu := read("cpu.stat")
	d := api.SandboxCommandDiagnostics{
		CPUThrottledPeriods: sandboxCounter(cpu, "nr_throttled"),
		OOMKills:            sandboxCounter(read("memory.events"), "oom_kill"),
		PIDsLimitHits:       sandboxCounter(read("pids.events"), "max"),
	}
	if us := sandboxCounter(cpu, "throttled_usec"); us != nil {
		d.CPUThrottledMillis = new(*us / 1000)
	}
	// memory.current can be close to zero by the time the leader exits.
	// Only memory.peak represents the process tree's high-water mark.
	if peak, err := strconv.ParseUint(strings.TrimSpace(read("memory.peak")), 10, 64); err == nil {
		mib := peak >> 20
		if peak%(1<<20) != 0 {
			mib++
		}
		d.PeakMemoryMB = &mib
	}
	if d == (api.SandboxCommandDiagnostics{}) {
		return nil
	}
	return &d
}

func sandboxCounter(raw, key string) *uint64 {
	for line := range strings.Lines(raw) {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == key {
			if value, err := strconv.ParseUint(fields[1], 10, 64); err == nil {
				return &value
			}
		}
	}
	return nil
}
