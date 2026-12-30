//go:build metal

package fcvm

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Metal helpers for the external fcvm_test package, whose tests import
// packages (pkg/sched) that themselves import fcvm.

func NewMetalVMMForTest(t *testing.T, timeout time.Duration) *JailerVMM {
	return newMetalVMM(t, timeout)
}

func MetalImagesForTest(t *testing.T) (kernel, base, layer string) { return metalImages(t) }

func WithCgroupRootAtForTest(t *testing.T, path string) { withCgroupRootAt(t, path) }

func FirstResponseForTest(url string, within time.Duration) (*http.Response, error) {
	return firstResponse(url, within)
}

func MemAvailableMBForTest(t *testing.T) int64 { return memAvailableMB(t) }

// VMCgroupIntForTest reads one integer file of an instance's cgroup.
func VMCgroupIntForTest(plan api.Plan, instance, name string) (int64, error) {
	return readCgroupInt(cgroupRoot+"/"+tenantCgroupParent(Lease{Instance: instance, Plan: plan})+"/"+PerInstanceScope(instance), name)
}

// SwapVMCgroupForTest writes value to a file of an instance's cgroup and
// returns what it held.
func SwapVMCgroupForTest(t *testing.T, plan api.Plan, instance, name, value string) string {
	t.Helper()
	path := cgroupRoot + "/" + tenantCgroupParent(Lease{Instance: instance, Plan: plan}) + "/" + PerInstanceScope(instance) + "/" + name
	old, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(value), 0o644); err != nil {
		t.Fatalf("set %s to %q: %v", name, value, err)
	}
	return strings.TrimSpace(string(old))
}

// SandboxRootLayerForTest builds a sandbox session's private layer drive.
func SandboxRootLayerForTest(t *testing.T) string { return sandboxRootLayer(t) }

// adr: 20261223130000

// SellerImageDriveForTest packs an unpacked image root as a session image drive.
func SellerImageDriveForTest(t *testing.T, root string) string { return sellerImageDrive(t, root) }

// SandboxRootExecForTest runs script as root in a session; output and exit code.
func SandboxRootExecForTest(t *testing.T, m *Manager, instance, sandboxID, script string) (string, int) {
	return rootExec(t, m, instance, sandboxID, script)
}

// MetalSandboxMemMiBForTest is the session memory the sandbox metal tests boot with.
func MetalSandboxMemMiBForTest(t *testing.T) int { return metalSandboxMemMiB(t) }
