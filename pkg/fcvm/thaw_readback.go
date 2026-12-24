package fcvm

// Parallel read-back of a compressed guest at its thaw (ADR-20261205174347
// amendment 8).
//
// A thawed guest faults its compressed pages back one at a time, per vCPU:
// 850 MB took 1.25 s with one thread on bhs-2 and 0.2 s with eight. After a
// thaw that asks for it (ThawOptions.ReadBack) vmmd watches how much the
// guest takes back. A call that needs little, such as one browser action,
// leaves the rest compressed; one that keeps going gets all of it at once.

import (
	"context"
	"errors"
	"os"
	"runtime"
	"syscall"
	"time"
)

const (
	// readBackMinBytes is the least memory left in swap worth it. Reading a small
	// session back made its first call slower (171–204 ms against 113 ms,
	// test host, 2026-12-20).
	readBackMinBytes = 128 << 20
	// readBackMaxWorkers bounds the threads; at most half the host's CPUs.
	readBackMaxWorkers = 8
	// readBackAfterBytes is what the guest must have taken back by itself
	// first. A browser action on a loaded page took 60–90 MB of 860 MB, and
	// reading the rest back made it slower (1361 ms against 1129 ms, test
	// host, 2026-12-24).
	readBackAfterBytes = 96 << 20
	// readBackPollEvery is how often that is checked.
	readBackPollEvery = 10 * time.Millisecond
	// readBackTimeout ends a read-back that has stopped being useful.
	readBackTimeout = 2 * time.Second
)

// readBackWorkers is the threads one read-back uses on a host with cpus.
func readBackWorkers(cpus int) int {
	return max(1, min(readBackMaxWorkers, cpus/2))
}

// guestNeedsReadBack waits until the guest has taken readBackAfterBytes of
// its swapped memory back, and reports false when ctx ends first or too
// little is left to be worth it.
func guestNeedsReadBack(ctx context.Context, swapped int64, current func() (int64, error)) bool {
	tick := time.NewTicker(readBackPollEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-tick.C:
		}
		left, err := current()
		if err != nil || left < readBackMinBytes {
			return false
		}
		if swapped-left >= readBackAfterBytes {
			return true
		}
	}
}

// startReadBack reads a thawing guest's compressed memory back once the guest
// turns out to need much of it. It is only a head start: the guest faults in whatever it misses,
// so a failure costs time and nothing else.
func (m *Manager) startReadBack(inst *Instance) {
	pids, ok := m.vmm.(interface {
		InstancePID(instance string) (int, bool)
	})
	if !ok {
		return
	}
	inSwap := func() (int64, error) { return readCgroupInt(vmCgroupScope(inst.Lease), "memory.swap.current") }
	swapped, err := inSwap()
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
		if !guestNeedsReadBack(ctx, swapped, inSwap) {
			return
		}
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
