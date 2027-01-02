//go:build linux

package fcvm

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// writeInterruptEvery is how often a write past its end is signalled.
const writeInterruptEvery = 5 * time.Millisecond

// writeMemoryReclaim asks the kernel to reclaim n bytes from a cgroup and
// gives up after timeout or when ctx ends. A memory.reclaim write only returns early when the
// writer has a signal pending, so the write runs on a locked thread that
// receives SIGURG then. The Go runtime already uses SIGURG for
// preemption and ignores extra ones. The kernel ends the write with EINTR,
// which the raw write returns instead of retrying; any other signal that
// lands on the thread ends it the same way.
func writeMemoryReclaim(ctx context.Context, path string, n int64, timeout time.Duration) error {
	return writeWithDeadline(ctx, path, strconv.FormatInt(n, 10), timeout)
}

// writeWithDeadline writes payload to a kernel file whose write may run
// long (memory.reclaim, the MGLRU lru_gen debugfs file) and interrupts it
// the same way at timeout or when ctx ends. The signal repeats until the
// write returns: one that arrives before the write is in the kernel is lost.
func writeWithDeadline(ctx context.Context, path, payload string, timeout time.Duration) error {
	fd, err := unix.Open(path, unix.O_WRONLY|unix.O_TRUNC|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { _ = unix.Close(fd) }()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pid, tid := unix.Getpid(), unix.Gettid()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	written := make(chan struct{})
	var interrupter sync.WaitGroup
	interrupter.Go(func() {
		select {
		case <-written:
			return
		case <-ctx.Done():
		}
		for {
			_ = unix.Tgkill(pid, tid, unix.SIGURG)
			select {
			case <-written:
				return
			case <-time.After(writeInterruptEvery):
			}
		}
	})
	_, err = unix.Write(fd, []byte(payload))
	close(written)
	// The thread stays locked until no more signals are sent to it.
	interrupter.Wait()
	cancel()
	if err != nil {
		return &os.PathError{Op: "write", Path: path, Err: err}
	}
	return nil
}
