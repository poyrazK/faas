//go:build linux

package main

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"golang.org/x/sys/unix"
)

// Sandbox VMs do not otherwise need to mount cgroup2. Delegate only the
// requested controllers and leave Docker's existing delegation intact.
func startLimitedSandboxCommand(cmd *exec.Cmd, limits api.SandboxCommandLimits) (sandboxCommandCleanup, error) {
	var want []string
	if limits.CPUMillicores > 0 {
		want = append(want, "cpu")
	}
	if limits.MemoryMB > 0 {
		want = append(want, "memory")
	}
	if limits.PIDs > 0 {
		want = append(want, "pids")
	}
	if err := ensureCgroup2(cgroupRoot); err != nil {
		return nil, commandLimitsUnavailable(err)
	}
	if err := enableCgroupControllers(cgroupRoot, want); err != nil {
		return nil, commandLimitsUnavailable(err)
	}
	return startInSandboxCgroup(cmd, limits, cgroupRoot)
}

func commandLimitsUnavailable(err error) error {
	slog.Warn("sandbox command limits unavailable", "err", err)
	return errSandboxCommandLimits
}

func startInSandboxCgroup(cmd *exec.Cmd, limits api.SandboxCommandLimits, parent string) (sandboxCommandCleanup, error) {
	leaf, err := os.MkdirTemp(parent, "gregale-exec-")
	if err != nil {
		return nil, commandLimitsUnavailable(err)
	}
	started := false
	defer func() {
		if !started {
			removeSandboxCgroup(leaf)
		}
	}()

	// Use the same directory descriptor to configure and launch. Opening
	// existing files without O_CREAT also detects missing controllers.
	group, err := attachWorkloadCgroup(cmd, leaf)
	if err != nil {
		return nil, commandLimitsUnavailable(err)
	}
	defer func() { _ = group.Close() }()
	fd := int(group.Fd())
	if err := configureSandboxCgroup(fd, limits); err != nil {
		return nil, commandLimitsUnavailable(err)
	}
	// Require cgroup.kill before launching. Detached workers must not
	// survive the command, even if they have left its process group.
	kill, err := unix.Openat(fd, "cgroup.kill", unix.O_WRONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, commandLimitsUnavailable(err)
	}
	if err := cmd.Start(); err != nil {
		_ = unix.Close(kill)
		if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EOPNOTSUPP) {
			return nil, commandLimitsUnavailable(err)
		}
		return nil, err
	}
	started = true
	return func() *api.SandboxCommandDiagnostics {
		if _, err := unix.Write(kill, []byte("1")); err != nil {
			slog.Warn("sandbox command cgroup kill failed", "err", err)
		}
		_ = unix.Close(kill)
		diagnostics := readSandboxDiagnostics(leaf)
		removeSandboxCgroup(leaf)
		return diagnostics
	}, nil
}

func configureSandboxCgroup(fd int, limits api.SandboxCommandLimits) error {
	write := func(name, value string) error {
		control, err := unix.Openat(fd, name, unix.O_WRONLY|unix.O_CLOEXEC, 0)
		if err != nil {
			return fmt.Errorf("open %s: %w", name, err)
		}
		_, err = unix.Write(control, []byte(value))
		_ = unix.Close(control)
		if err != nil {
			return fmt.Errorf("set %s: %w", name, err)
		}
		return nil
	}
	if limits.CPUMillicores > 0 {
		if err := write("cpu.max", fmt.Sprintf("%d 100000", limits.CPUMillicores*100)); err != nil {
			return err
		}
	}
	if limits.MemoryMB > 0 {
		if err := write("memory.max", strconv.FormatInt(int64(limits.MemoryMB)<<20, 10)); err != nil {
			return err
		}
		if err := write("memory.oom.group", "1"); err != nil {
			return err
		}
		// Kernels built without swap have no swap controller.
		if err := write("memory.swap.max", "0"); err != nil && !errors.Is(err, unix.ENOENT) {
			return err
		}
	}
	if limits.PIDs > 0 {
		return write("pids.max", strconv.Itoa(limits.PIDs))
	}
	return nil
}

func removeSandboxCgroup(leaf string) {
	err := unix.Rmdir(leaf)
	if err == nil {
		return
	}
	// cgroup.kill sends SIGKILL synchronously, but tasks may still be
	// exiting. Do not charge this delay to the command's wall time.
	if errors.Is(err, unix.EBUSY) {
		go func() {
			for delay := time.Millisecond; delay <= time.Second; delay *= 2 {
				time.Sleep(delay)
				err = unix.Rmdir(leaf)
				if !errors.Is(err, unix.EBUSY) {
					break
				}
			}
			if err != nil {
				slog.Warn("sandbox command cgroup removal failed", "err", err)
			}
		}()
		return
	}
	slog.Warn("sandbox command cgroup removal failed", "err", err)
}
