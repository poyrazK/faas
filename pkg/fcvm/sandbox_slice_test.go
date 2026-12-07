package fcvm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	if got := sandboxCgroupParent(session); got != "" {
		t.Fatalf("without the slice: parent %q, want the plan's sub-slice", got)
	}
	makeSandboxSlice(t, root)
	for _, tc := range []struct {
		name string
		req  WakeRequest
		want string
	}{
		{"a session", session, SandboxCgroupParent},
		{"a warm capture keeps its plan's share", WakeRequest{ExecutionOnly: true, sandboxID: "sb_1", sandboxWarmCapture: true}, ""},
		{"an app instance", WakeRequest{}, ""},
		{"an execution guest", WakeRequest{ExecutionOnly: true}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := sandboxCgroupParent(tc.req); got != tc.want {
				t.Fatalf("parent = %q, want %q", got, tc.want)
			}
		})
	}
}

// Overlapping starts hold the startup weight until the last one is done.
func TestSandboxSliceStartupWeight(t *testing.T) {
	dir := makeSandboxSlice(t, withCgroupRoot(t))
	var s sandboxSliceCPU
	first, err := s.startSandbox()
	if err != nil {
		t.Fatal(err)
	}
	if got := sandboxSliceWeight(t, dir); got != "16" {
		t.Fatalf("one start: weight %s, want %d", got, api.SandboxSliceStartupCPUWeight)
	}
	second, err := s.startSandbox()
	if err != nil {
		t.Fatal(err)
	}
	if err := first(); err != nil {
		t.Fatal(err)
	}
	// A second release of the same start must not end the other one.
	if err := first(); err != nil {
		t.Fatal(err)
	}
	if got := sandboxSliceWeight(t, dir); got != "16" {
		t.Fatalf("one start left: weight %s, want %d", got, api.SandboxSliceStartupCPUWeight)
	}
	if err := second(); err != nil {
		t.Fatal(err)
	}
	if got := sandboxSliceWeight(t, dir); got != "2" {
		t.Fatalf("no start left: weight %s, want %d", got, api.SandboxSliceCPUWeight)
	}
}

func TestSandboxSliceStartupWeightWithoutSlice(t *testing.T) {
	root := withCgroupRoot(t)
	var s sandboxSliceCPU
	release, err := s.startSandbox()
	if err != nil {
		t.Fatal(err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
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
