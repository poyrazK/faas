package fcvm

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// makeSandboxSlice creates faas-tenant-sandbox.slice under the test cgroup
// root at its steady weight and returns its directory.
func makeSandboxSlice(t *testing.T, root string) string {
	t.Helper()
	dir := filepath.Join(root, SandboxCgroupParent)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cpu.weight"), []byte("2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func sandboxSliceWeight(t *testing.T, dir string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "cpu.weight"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(raw))
}

func TestSandboxCgroupParent(t *testing.T) {
	root := withCgroupRoot(t)
	session := WakeRequest{ExecutionOnly: true, sandboxID: "sb_1"}
	on := (&Manager{}).WithSandboxCPUSlice(true)
	if got := on.sandboxCgroupParent(session); got != "" {
		t.Fatalf("without the slice: parent %q, want the plan's sub-slice", got)
	}
	makeSandboxSlice(t, root)
	for _, tc := range []struct {
		name string
		m    *Manager
		req  WakeRequest
		want string
	}{
		{"a session", on, session, SandboxCgroupParent},
		{"the switch off", &Manager{}, session, ""},
		{"flat tenant cgroups", (&Manager{}).WithSandboxCPUSlice(true).WithFlatTenantCgroups(true), session, ""},
		{"a warm capture keeps its plan's share", on, WakeRequest{ExecutionOnly: true, sandboxID: "sb_1", sandboxWarmCapture: true}, ""},
		{"an app instance", on, WakeRequest{}, ""},
		{"an execution guest", on, WakeRequest{ExecutionOnly: true}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.m.sandboxCgroupParent(tc.req); got != tc.want {
				t.Fatalf("parent = %q, want %q", got, tc.want)
			}
		})
	}
}

func sliceManager() *Manager {
	return (&Manager{log: slog.New(slog.DiscardHandler)}).WithSandboxCPUSlice(true)
}

// Overlapping starts hold the startup weight until the last one is done.
func TestSandboxSliceStartupWeight(t *testing.T) {
	dir := makeSandboxSlice(t, withCgroupRoot(t))
	m := sliceManager()
	first := m.HoldSandboxStart("i-1")
	if got := sandboxSliceWeight(t, dir); got != "16" {
		t.Fatalf("one start: weight %s, want %d", got, api.SandboxSliceStartupCPUWeight)
	}
	second := m.HoldSandboxStart("i-2")
	first()
	// A second release of the same start must not end the other one.
	first()
	if got := sandboxSliceWeight(t, dir); got != "16" {
		t.Fatalf("one start left: weight %s, want %d", got, api.SandboxSliceStartupCPUWeight)
	}
	second()
	if got := sandboxSliceWeight(t, dir); got != "2" {
		t.Fatalf("no start left: weight %s, want %d", got, api.SandboxSliceCPUWeight)
	}
}

// A start whose readiness never comes gives the weight back on its own.
func TestSandboxSliceStartupWeightIsCapped(t *testing.T) {
	dir := makeSandboxSlice(t, withCgroupRoot(t))
	m := sliceManager()
	m.sandboxSlice.boostMax = 20 * time.Millisecond
	release := m.HoldSandboxStart("i-1")
	defer release()
	deadline := time.Now().Add(5 * time.Second)
	for sandboxSliceWeight(t, dir) != "2" {
		if time.Now().After(deadline) {
			t.Fatal("the startup weight outlived its cap")
		}
		time.Sleep(5 * time.Millisecond)
	}
	// The capped start's own release must not end a later one.
	later := m.HoldSandboxStart("i-2")
	defer later()
	release()
	if got := sandboxSliceWeight(t, dir); got != "16" {
		t.Fatalf("a capped start's release ended a later one: weight %s", got)
	}
}

// A failed startup write is tried again by the next overlapping start.
func TestSandboxSliceStartupWeightRetries(t *testing.T) {
	dir := makeSandboxSlice(t, withCgroupRoot(t))
	weight := filepath.Join(dir, "cpu.weight")
	if err := os.Remove(weight); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(weight, 0o755); err != nil { // the write fails
		t.Fatal(err)
	}
	m := sliceManager()
	first := m.HoldSandboxStart("i-1")
	defer first()
	if err := os.Remove(weight); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(weight, []byte("2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	second := m.HoldSandboxStart("i-2")
	defer second()
	if got := sandboxSliceWeight(t, dir); got != "16" {
		t.Fatalf("the overlapping start did not retry the write: weight %s", got)
	}
}

func TestSandboxSliceStartupWeightUnused(t *testing.T) {
	root := withCgroupRoot(t)
	dir := makeSandboxSlice(t, root)
	for _, m := range []*Manager{
		{log: slog.New(slog.DiscardHandler)},
		sliceManager().WithFlatTenantCgroups(true),
	} {
		m.HoldSandboxStart("i-1")()
		if got := sandboxSliceWeight(t, dir); got != "2" {
			t.Fatalf("a vmmd not using the slice wrote weight %s", got)
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	sliceManager().HoldSandboxStart("i-1")()
	if _, err := os.Stat(filepath.Join(root, SandboxCgroupParent)); !os.IsNotExist(err) {
		t.Fatalf("a host without the slice got one: %v", err)
	}
}

// A lease rebuilt from a record (adoption, quarantine cleanup) finds a
// session's scope in the sandbox slice.
func TestTenantCgroupParentFindsSandboxSlice(t *testing.T) {
	root := withCgroupRoot(t)
	dir := makeSandboxSlice(t, root)
	if err := os.MkdirAll(filepath.Join(dir, PerInstanceScope("i-sb")), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := tenantCgroupParent(Lease{Instance: "i-sb", Plan: api.PlanPro}); got != SandboxCgroupParent {
		t.Fatalf("parent = %q, want the sandbox slice", got)
	}
	if got := tenantCgroupParent(Lease{Instance: "i-app", Plan: api.PlanPro}); got != ParentCgroupFor(api.PlanPro) {
		t.Fatalf("app parent = %q, want its plan's sub-slice", got)
	}
}

func TestSandboxSliceIsATenantParent(t *testing.T) {
	plan, builder, owned := nativeParentPlan("/" + SandboxCgroupParent)
	if plan != "" || builder || !owned {
		t.Fatalf("nativeParentPlan(sandbox) = %q, %t, %t; want a managed tenant VM", plan, builder, owned)
	}
	found := false
	for _, parent := range tenantCgroupParents() {
		found = found || parent == SandboxCgroupParent
	}
	if !found {
		t.Fatal("the orphan reaper does not sweep the sandbox slice")
	}
}
