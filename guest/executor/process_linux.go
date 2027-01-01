//go:build linux

package executor

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// configureProcess keeps customer-created descendants in a private process
// group and drops the interpreter to the unprivileged runtime identity. The
// guest init remains root only long enough to bind vsock and launch this
// process; no customer code runs as PID 1.
func configureProcess(cmd *exec.Cmd) {
	attrs := &syscall.SysProcAttr{Setpgid: true}
	// guest-init is root in the production microVM and can enforce the
	// dedicated runtime uid. Local tests and developer builds often already
	// run as an unprivileged user; asking the kernel to switch identities there
	// would make an otherwise valid interpreter launch fail with EPERM.
	if os.Geteuid() == 0 {
		attrs.Credential = &syscall.Credential{Uid: 1000, Gid: 1000}
	}
	cmd.SysProcAttr = attrs
}

func terminateProcess(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	// Kill the whole customer process group. Node's child_process and Python's
	// subprocess can otherwise outlive a timed-out top-level interpreter.
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		_ = cmd.Process.Kill()
	}
}

// peakMemoryMBOf reads wait4's high-water resident set, which Linux reports in
// KiB.
func peakMemoryMBOf(state *os.ProcessState) int {
	usage, ok := state.SysUsage().(*syscall.Rusage)
	if !ok || usage == nil {
		return 0
	}
	return int((max(int64(usage.Maxrss), 0) + 1023) / 1024)
}

// clockTick is USER_HZ, the unit of /proc/<pid>/stat times on every Linux
// architecture Gregale runs.
const clockTick = 10 * time.Millisecond

// processCPUTime is the user and system time a live process has used, 0 when
// it cannot be read.
func processCPUTime(pid int) time.Duration {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)) //nolint:forbidigo // Kernel counters of a process this package started.
	if err != nil {
		return 0
	}
	// The command name can hold spaces and parentheses; fields resume after
	// its last one, with utime and stime the 12th and 13th from there.
	fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
	if len(fields) < 13 {
		return 0
	}
	user, userErr := strconv.ParseInt(fields[11], 10, 64)
	system, systemErr := strconv.ParseInt(fields[12], 10, 64)
	if userErr != nil || systemErr != nil {
		return 0
	}
	return time.Duration(user+system) * clockTick
}
