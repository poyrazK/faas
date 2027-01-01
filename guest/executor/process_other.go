//go:build !linux

package executor

import (
	"os"
	"os/exec"
	"time"
)

func configureProcess(_ *exec.Cmd) {}

func terminateProcess(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

// peakMemoryMBOf is Linux-only: the guest is always Linux, and other systems
// report the resident set in different units.
func peakMemoryMBOf(_ *os.ProcessState) int { return 0 }

// processCPUTime is Linux-only, like peakMemoryMBOf.
func processCPUTime(_ int) time.Duration { return 0 }
