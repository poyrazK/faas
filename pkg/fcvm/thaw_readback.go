package fcvm

// Parallel read-back of a compressed guest at its thaw (ADR-20261205174347
// amendment 8).
//
// A thawed guest faults its compressed pages back one at a time, per vCPU.
// After a thaw that allows it (ThawOptions.ReadBackRoom) vmmd decompresses
// them ahead of the guest with several threads. It is a head start only: the
// guest faults in whatever it misses, so a skipped or failed read-back costs
// that call time and nothing else.

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	// readBackMinBytes is the least memory in swap worth it. Reading a small
	// session back made its first call slower (171–204 ms against 113 ms,
	// test host, 2026-12-20).
	readBackMinBytes = 128 << 20
	// readBackMaxWorkers bounds the threads; also at most half the CPUs that
	// are idle when it starts.
	readBackMaxWorkers = 8
	// readBackTimeout ends a read-back that has stopped being useful.
	readBackTimeout = 2 * time.Second
)

// loadavgPath is replaced in tests.
var loadavgPath = "/proc/loadavg"

// readBackWorkers is the threads one read-back uses on a host with cpus, of
// which running run something now. Zero skips it: one thread is no faster
// than the guest, and a busy host's CPUs belong to the running guests.
func readBackWorkers(cpus, running int) int {
	if n := min(readBackMaxWorkers, (cpus-running)/2); n >= 2 {
		return n
	}
	return 0
}

// runningThreads is the host's runnable threads, the first half of
// /proc/loadavg's fourth field.
func runningThreads() (int, error) {
	raw, err := os.ReadFile(loadavgPath)
	if err != nil {
		return 0, err
	}
	fields := strings.Fields(string(raw))
	if len(fields) < 4 {
		return 0, errors.New("unexpected /proc/loadavg")
	}
	running, _, _ := strings.Cut(fields[3], "/")
	return strconv.Atoi(running)
}

// startReadBack reads a thawing guest's compressed memory back when it takes
// at most room bytes. One runs on a host at a time, so room, which the
// caller measured, is not spent twice.
func (m *Manager) startReadBack(inst *Instance, room int64) {
	pids, ok := m.vmm.(interface {
		InstancePID(instance string) (int, bool)
	})
	if !ok {
		return
	}
	swapped, err := readCgroupInt(vmCgroupScope(inst.Lease), "memory.swap.current")
	if err != nil || swapped < readBackMinBytes || swapped > room {
		return
	}
	running, err := runningThreads()
	if err != nil {
		return
	}
	workers := readBackWorkers(runtime.NumCPU(), running)
	instance := inst.Lease.Instance
	pid, ok := pids.InstancePID(instance)
	if workers == 0 || !ok || !m.readingBack.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer m.readingBack.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), readBackTimeout)
		defer cancel()
		started := time.Now()
		read, err := readBackSwapped(ctx, pid, workers)
		// The VM may end meanwhile.
		if err != nil && !errors.Is(err, syscall.ESRCH) && !errors.Is(err, os.ErrNotExist) {
			m.log.Warn("thaw: read compressed memory back", "instance", instance, "err", err)
			return
		}
		m.log.Info("read compressed memory back", "instance", instance, "swapped_bytes", swapped,
			"read_bytes", read, "workers", workers, "took_ms", time.Since(started).Milliseconds())
	}()
}
