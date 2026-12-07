package fcvm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestVMMemoryHighSitsBelowMaxAndWidensWithSnapshots(t *testing.T) {
	dir := withFakeCgroupRoot(t)
	inst := "app-memory-high"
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
	ordinaryHigh := itoa((api.AppVMMemoryMaxMB(l.MemoryMaxMiB) - vmMemoryHighGapMB) << 20)
	if err := setVMMemoryHigh(l); err != nil {
		t.Fatal(err)
	}
	if got := read("memory.high"); got != ordinaryHigh {
		t.Fatalf("memory.high = %s, want %s (memory.max less %d MB)", got, ordinaryHigh, vmMemoryHighGapMB)
	}
	restore, err := widenSnapshotMemoryCgroup(l)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := read("memory.high"), itoa((api.SnapshotMemoryMaxMB(l.MemoryMaxMiB)-vmMemoryHighGapMB)<<20); got != want {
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
		t.Fatalf("an unset memory.high became %q", body)
	}
}

// An app VM gets memory.high at the billed RAM from its pre-boot fence, before
// Firecracker runs; a native-launcher node's VM gets none.
func TestPreBootFenceSetsAppMemoryHigh(t *testing.T) {
	for _, tc := range []struct {
		name  string
		vmm   *JailerVMM
		lease Lease
		want  string
	}{
		{"app", &JailerVMM{}, Lease{Instance: "app-high", Plan: api.PlanPro, MemoryMaxMiB: 512, CPUMillicores: 500},
			itoa(api.BillableRAMMB(512) << 20)},
		{"native node", &JailerVMM{nativeRecovery: &nativeProcessRecoveryRuntime{}},
			Lease{Instance: "app-native", Plan: api.PlanPro, MemoryMaxMiB: 512, CPUMillicores: 500}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := withFakeCgroupRoot(t)
			scope := filepath.Join(dir, ParentCgroupFor(tc.lease.Plan), PerInstanceScope(tc.lease.Instance))
			if err := os.MkdirAll(scope, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := tc.vmm.applyPreBootCgroupFence(tc.lease, nil); err != nil {
				t.Fatalf("applyPreBootCgroupFence: %v", err)
			}
			body, err := os.ReadFile(filepath.Join(scope, "memory.high"))
			if tc.want == "" {
				if err == nil {
					t.Fatalf("memory.high = %q, want none", body)
				}
				return
			}
			if err != nil || strings.TrimSpace(string(body)) != tc.want {
				t.Fatalf("memory.high = %q (%v), want %s, the billed RAM", body, err, tc.want)
			}
		})
	}
}
