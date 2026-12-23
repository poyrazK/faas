//go:build linux

package fcvm

import (
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// probeCoreSched reports whether the kernel accepts core scheduling calls:
// EINVAL without CONFIG_SCHED_CORE, ENODEV with hyper-threading off.
func probeCoreSched() error {
	if _, err := coreSchedCookie(0); err != nil {
		return fmt.Errorf("%w: %w", errCoreSchedUnsupported, err)
	}
	return nil
}

// tagCoreGroup is the coreGroupTagger. Joining a group goes through the
// calling thread: it takes the peer's cookie and hands it to pid. The thread
// then holds a tenant's cookie for good, so it must not run other goroutines:
// it is locked and never unlocked, which ends it with the goroutine. The main
// thread never ends, so it is held aside while another one does the work.
func tagCoreGroup(peers []int, cookie uint64, pid int) (uint64, error) {
	type result struct {
		cookie uint64
		err    error
	}
	done := make(chan result, 1)
	go func() {
		runtime.LockOSThread()
		if unix.Gettid() == unix.Getpid() {
			defer runtime.UnlockOSThread()
			got, err := tagCoreGroup(peers, cookie, pid)
			done <- result{got, err}
			return
		}
		got, err := tagCoreGroupOnThread(peers, cookie, pid)
		done <- result{got, err}
	}()
	r := <-done
	return r.cookie, r.err
}

func tagCoreGroupOnThread(peers []int, cookie uint64, pid int) (uint64, error) {
	if pid <= 0 {
		return 0, fmt.Errorf("fcvm: core scheduling: pid %d is not a process", pid)
	}
	for _, peer := range peers {
		if coreSched(unix.PR_SCHED_CORE_SHARE_FROM, peer, unix.PR_SCHED_CORE_SCOPE_THREAD) != nil {
			continue // the peer exited
		}
		// A reused pid carries another cookie; never hand that on.
		if got, err := coreSchedCookie(0); err != nil || got == 0 || got != cookie {
			continue
		}
		if err := coreSched(unix.PR_SCHED_CORE_SHARE_TO, pid, unix.PR_SCHED_CORE_SCOPE_THREAD_GROUP); err != nil {
			return 0, fmt.Errorf("fcvm: core scheduling: share a group with pid %d: %w", pid, err)
		}
		return cookie, nil
	}
	if err := coreSched(unix.PR_SCHED_CORE_CREATE, pid, unix.PR_SCHED_CORE_SCOPE_THREAD_GROUP); err != nil {
		return 0, fmt.Errorf("fcvm: core scheduling: new group for pid %d: %w", pid, err)
	}
	got, err := coreSchedCookie(pid)
	if err != nil {
		return 0, fmt.Errorf("fcvm: core scheduling: read the group of pid %d: %w", pid, err)
	}
	return got, nil
}

// coreSchedCookie reads the cookie of pid's thread; 0 is the calling thread,
// and a returned 0 means untagged.
func coreSchedCookie(pid int) (uint64, error) {
	var cookie uint64
	// Not unix.Prctl: the pointer must be converted in the syscall's own
	// argument list for the runtime to keep it valid.
	_, _, errno := unix.RawSyscall6(unix.SYS_PRCTL, unix.PR_SCHED_CORE, unix.PR_SCHED_CORE_GET,
		uintptr(pid), unix.PR_SCHED_CORE_SCOPE_THREAD, uintptr(unsafe.Pointer(&cookie)), 0) //nolint:gosec // G103: the kernel writes the cookie to this local.
	if errno != 0 {
		return 0, errno
	}
	return cookie, nil
}

func coreSched(op, pid, scope int) error {
	return unix.Prctl(unix.PR_SCHED_CORE, uintptr(op), uintptr(pid), uintptr(scope), 0)
}
