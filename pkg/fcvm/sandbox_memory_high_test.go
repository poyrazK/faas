package fcvm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxMemoryHighSitsBelowMaxAndWidensWithSnapshots(t *testing.T) {
	dir := withFakeCgroupRoot(t)
	inst := "sbx-memory-high"
	scope := filepath.Join(dir, ParentCgroupFor(api.PlanPro), PerInstanceScope(inst))
	if err := os.MkdirAll(scope, 0o755); err != nil {
		t.Fatal(err)
	}
	l := Lease{Instance: inst, Plan: api.PlanPro, MemoryMaxMiB: 1024}
	if err := writeMemoryMaxAt(scope, api.AppVMMemoryMaxMB(l.MemoryMaxMiB)); err != nil {
		t.Fatal(err)
	}
	read := func(name string) string {
		body, err := os.ReadFile(filepath.Join(scope, name))
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(body))
	}
	ordinaryHigh := itoa((api.AppVMMemoryMaxMB(l.MemoryMaxMiB) - sandboxMemoryHighGapMB) << 20)
	if err := setSandboxMemoryHigh(l); err != nil {
		t.Fatal(err)
	}
	if got := read("memory.high"); got != ordinaryHigh {
		t.Fatalf("memory.high = %s, want %s (memory.max less %d MB)", got, ordinaryHigh, sandboxMemoryHighGapMB)
	}
	restore, err := widenSnapshotMemoryCgroup(l)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := read("memory.high"), itoa((api.SnapshotMemoryMaxMB(l.MemoryMaxMiB)-sandboxMemoryHighGapMB)<<20); got != want {
		t.Fatalf("widened memory.high = %s, want %s: a capture would be throttled", got, want)
	}
	if err := restore(); err != nil {
		t.Fatal(err)
	}
	if got := read("memory.high"); got != ordinaryHigh {
		t.Fatalf("restored memory.high = %s, want %s", got, ordinaryHigh)
	}
}

func TestWidenSnapshotLeavesAnUnsetMemoryHighAlone(t *testing.T) {
	dir := withFakeCgroupRoot(t)
	inst := "app-no-high"
	scope := filepath.Join(dir, ParentCgroupFor(api.PlanPro), PerInstanceScope(inst))
	if err := os.MkdirAll(scope, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scope, "memory.high"), []byte("max\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	l := Lease{Instance: inst, Plan: api.PlanPro, MemoryMaxMiB: 512}
	restore, err := widenSnapshotMemoryCgroup(l)
	if err != nil {
		t.Fatal(err)
	}
	if err := restore(); err != nil {
		t.Fatal(err)
	}
	if body, _ := os.ReadFile(filepath.Join(scope, "memory.high")); strings.TrimSpace(string(body)) != "max" {
		t.Fatalf("an app VM's memory.high became %q", body)
	}
}
