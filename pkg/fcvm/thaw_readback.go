package fcvm

// Parallel read-back of a compressed guest at its thaw (ADR-20261205174347
// amendment 8).
//
// A thawed guest faults its compressed pages back one at a time, per vCPU:
// 850 MB took 1.25 s with one thread on bhs-2 and 0.2 s with eight. A thaw
// that asks for it (ThawOptions.ReadBack) starts the threads as the guest
// resumes, so the call finds most pages ready.

import (
	"context"
	"errors"
	"os"
	"runtime"
	"syscall"
	"time"
)

const (
	// readBackMinBytes is the least swapped memory worth it. Reading a small
	// session back made its first call slower (171–204 ms against 113 ms,
	// test host, 2026-12-20).
	readBackMinBytes = 128 << 20
	// readBackMaxWorkers bounds the threads; at most half the host's CPUs.
	readBackMaxWorkers = 8
	// readBackTimeout ends a read-back that has stopped being useful.
	readBackTimeout = 2 * time.Second
)

// readBackWorkers is the threads one read-back uses on a host with cpus.
func readBackWorkers(cpus int) int {
	return max(1, min(readBackMaxWorkers, cpus/2))
}

// startReadBack reads a thawing guest's compressed memory back behind the
// resume. It is only a head start: the guest faults in whatever it misses,
// so a failure costs time and nothing else.
func (m *Manager) startReadBack(inst *Instance) {
	pids, ok := m.vmm.(interface {
		InstancePID(instance string) (int, bool)
	})
	if !ok {
		return
	}
	swapped, err := readCgroupInt(vmCgroupScope(inst.Lease), "memory.swap.current")
	if err != nil || swapped < readBackMinBytes {
		return
	}
	instance := inst.Lease.Instance
	pid, ok := pids.InstancePID(instance)
	if !ok {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), readBackTimeout)
		defer cancel()
		started := time.Now()
		read, err := readBackSwapped(ctx, pid, readBackWorkers(runtime.NumCPU()))
		// The VM may end meanwhile.
		if err != nil && !errors.Is(err, syscall.ESRCH) && !errors.Is(err, os.ErrNotExist) {
			m.log.Warn("thaw: read compressed memory back", "instance", instance, "err", err)
			return
		}
		m.log.Info("read compressed memory back", "instance", instance, "swapped_bytes", swapped,
			"read_bytes", read, "took_ms", time.Since(started).Milliseconds())
	}()
}
