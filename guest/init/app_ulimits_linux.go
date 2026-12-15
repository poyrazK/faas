package main

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/onebox-faas/faas/pkg/api"
)

// applyAppUlimits makes cmd start through the ulimit helper
// (ADR-20261208170000). The helper runs as the app user, which may lower a
// limit or raise its soft limit up to the hard one but not raise a hard
// limit, so PID 1 first raises its own hard limits to the requested ones;
// the app inherits them, and PID 1's limits are never lowered.
func applyAppUlimits(cmd *exec.Cmd, limits []api.Ulimit) error {
	if len(limits) == 0 {
		return nil
	}
	if cmd.Err != nil {
		// The executable lookup failed; leave cmd alone so Start reports
		// that error instead of a helper failure.
		return nil //nolint:nilerr // cmd.Start returns cmd.Err.
	}
	settings, err := resolveUlimits(limits)
	if err != nil {
		return err
	}
	for _, s := range settings {
		if err := raiseInitHardLimit(s); err != nil {
			return fmt.Errorf("raise %s hard limit: %w", s.name, err)
		}
	}
	args, err := ulimitHelperArgs(limits, cmd.Path, cmd.Args)
	if err != nil {
		return err
	}
	// /proc/self/exe stays executable after pivot_root even though the
	// original guest-init path is gone.
	cmd.Path, cmd.Args = "/proc/self/exe", args
	return nil
}

// raiseInitHardLimit raises PID 1's hard limit to s.hard when it is lower,
// keeping its soft limit. nofile is already at the kernel's ceiling
// (raiseOpenFileLimit), and ValidateUlimits keeps requests at or below it.
func raiseInitHardLimit(s rlimitSetting) error {
	var current unix.Rlimit
	if err := unix.Prlimit(0, s.resource, nil, &current); err != nil {
		return err
	}
	if current.Max == rlimitInfinity || (s.hard != rlimitInfinity && s.hard <= current.Max) {
		return nil
	}
	return unix.Prlimit(0, s.resource, &unix.Rlimit{Cur: current.Cur, Max: s.hard}, nil)
}

// runUlimitExecHelper sets the limits on itself and execs the app in its
// place, keeping the pid, environment and descriptors. A limit it cannot set
// fails the start, as under Docker.
//
// The same helper drops a Compose service's cap_drop from its bounding set
// first when its arguments start with the capabilities (ADR-20261213183620).
func runUlimitExecHelper(args []string) int {
	caps, rest, withCaps, err := parseCapsHelperArg(args)
	if err == nil && withCaps {
		if err = applyOwnCapabilities(caps); err != nil {
			fmt.Fprintf(os.Stderr, "guest-init: capabilities: %v\n", err)
			return 126
		}
	}
	var limits []api.Ulimit
	var path string
	var argv []string
	if err == nil {
		limits, path, argv, err = parseUlimitHelperArgs(rest)
	}
	if err == nil {
		err = setOwnUlimits(limits)
	}
	if err == nil {
		err = syscall.Exec(path, argv, os.Environ())
	}
	fmt.Fprintf(os.Stderr, "guest-init: ulimits: %v\n", err)
	return 126
}

func setOwnUlimits(limits []api.Ulimit) error {
	settings, err := resolveUlimits(limits)
	if err != nil {
		return err
	}
	for _, s := range settings {
		limit := &syscall.Rlimit{Cur: s.soft, Max: s.hard}
		// syscall.Setrlimit keeps the Go runtime's record of the nofile
		// limit in step, which it restores in children it execs.
		if err := syscall.Setrlimit(s.resource, limit); err != nil {
			return fmt.Errorf("set %s to %d:%d: %w", s.name, s.soft, s.hard, err)
		}
	}
	return nil
}
