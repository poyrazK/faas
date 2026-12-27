//go:build linux && metal

// adr: 20261224190000 — faas-vmmd.service refuses what vmmd never does.

package fcvm

import (
	"errors"
	"os"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/onebox-faas/faas/pkg/vmmdsandbox"
)

// TestVMMDUnitRefusesHostTakeover checks the shipped unit from inside.
func TestVMMDUnitRefusesHostTakeover(t *testing.T) {
	vmmdsandbox.RunTests(t, "TestInsideVMMDUnitHostTakeover")
}

// requireAgentBaseFixtures skips where the inner tests would: RunTests counts
// a skipped inner test as a failure.
func requireAgentBaseFixtures(t *testing.T) {
	t.Helper()
	if os.Getenv("FAAS_TEST_KERNEL") == "" || os.Getenv("FAAS_TEST_AGENT_RUN_BASE") == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE")
	}
}

// TestMetalSandboxIsolationUnderVMMDUnit boots real sessions with vmmd's
// syscall filter and mount namespace, which every child it starts inherits.
// Outside the unit these tests run as a plain root process, where a call the
// unit wrongly refuses goes unseen until it stops VMs on a node.
func TestMetalSandboxIsolationUnderVMMDUnit(t *testing.T) {
	requireAgentBaseFixtures(t)
	vmmdsandbox.RunTests(t, "TestMetalSandboxRootStaysInsideTheVM", "TestMetalSandboxReachesNoHostServiceOrNeighbour")
}

// TestMetalSnapshotRestoreUnderVMMDUnit captures a VM and restores it under
// the same sandbox: nearly every app wake on a node is a restore.
func TestMetalSnapshotRestoreUnderVMMDUnit(t *testing.T) {
	requireAgentBaseFixtures(t)
	vmmdsandbox.RunTests(t, "TestMetalSandboxPauseAndResume", "TestMetalSandboxPausedDriveColdBoots")
}

// TestInsideVMMDUnitHostTakeover runs only through the test above.
func TestInsideVMMDUnitHostTakeover(t *testing.T) {
	if !vmmdsandbox.Inside() {
		t.Skip("runs inside faas-vmmd.service's sandbox")
	}
	// The arguments are invalid, so a call that got past the filter fails
	// with another error and changes nothing.
	bad := ^uintptr(0)
	for _, call := range []struct {
		name string
		nr   uintptr
	}{
		{"bpf", unix.SYS_BPF},
		{"io_uring_setup", unix.SYS_IO_URING_SETUP},
		{"userfaultfd", unix.SYS_USERFAULTFD},
		{"keyctl", unix.SYS_KEYCTL},
		{"perf_event_open", unix.SYS_PERF_EVENT_OPEN},
		{"process_vm_writev", unix.SYS_PROCESS_VM_WRITEV},
		{"fanotify_init", unix.SYS_FANOTIFY_INIT},
		{"swapon", unix.SYS_SWAPON},
	} {
		if _, _, errno := unix.Syscall6(call.nr, bad, bad, bad, bad, bad, bad); errno != unix.EPERM {
			t.Errorf("%s: %v, want EPERM from the unit's filter", call.name, errno)
		}
	}
	for _, path := range []string{"/proc/sys/kernel/core_pattern", "/proc/sys/vm/overcommit_memory",
		"/proc/sys/fs/binfmt_misc/register", "/proc/sysrq-trigger", "/sys/kernel/uevent_helper"} {
		f, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err == nil {
			_ = f.Close()
		}
		if !errors.Is(err, unix.EROFS) && !errors.Is(err, os.ErrNotExist) {
			t.Errorf("open %s for writing: %v, want a read-only file system", path, err)
		}
	}
	// What vmmd does need of the same trees.
	f, err := os.OpenFile("/proc/sys/net/ipv4/ip_forward", os.O_WRONLY, 0)
	if err != nil {
		t.Errorf("network settings are not writable: %v", err)
	} else {
		_ = f.Close()
	}
	// clone3 starts host helpers inside their cgroup. A size of zero is
	// EINVAL when the call is allowed.
	if _, _, errno := unix.Syscall(unix.SYS_CLONE3, 0, 0, 0); errno != unix.EINVAL {
		t.Errorf("clone3: %v, want EINVAL", errno)
	}
}
