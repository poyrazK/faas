//go:build linux

package fcvm

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// The kernel's own cookies: same account shares, others differ, a dead peer
// is not followed.
func TestTagCoreGroupKernel(t *testing.T) {
	if err := probeCoreSched(); err != nil {
		t.Skip(err)
	}
	tag := func(peers []int, cookie uint64, pid int) uint64 {
		t.Helper()
		got, err := tagCoreGroup(peers, cookie, pid)
		if err != nil {
			t.Fatal(err)
		}
		held, err := coreSchedCookie(pid)
		if err != nil || held == 0 || held != got {
			t.Fatalf("pid %d holds %x, %v; tagger returned %x", pid, held, err, got)
		}
		return got
	}
	a1, stopA1 := coreSchedChild(t)
	a2, _ := coreSchedChild(t)
	a3, _ := coreSchedChild(t)
	b1, _ := coreSchedChild(t)
	a := tag(nil, 0, a1)
	if got := tag([]int{a1}, a, a2); got != a {
		t.Fatalf("a2 holds %x, want a1's %x", got, a)
	}
	b := tag(nil, 0, b1)
	if a == b {
		t.Fatal("two groups share a cookie")
	}
	stopA1()
	if got := tag([]int{a1, a2}, a, a3); got != a {
		t.Fatalf("a3 holds %x, want a2's %x once a1 is gone", got, a)
	}
	c1, _ := coreSchedChild(t)
	if got := tag([]int{b1}, a, c1); got == a || got == b {
		t.Fatalf("c1 joined %x through a peer with the wrong cookie", got)
	}
}

// The main thread never ends, so a join that starts there must not leave the
// account's cookie on it.
func TestTagCoreGroupLeavesTheMainThreadUntagged(t *testing.T) {
	if err := probeCoreSched(); err != nil {
		t.Skip(err)
	}
	// A goroutine another test left in a system call can hold the main thread
	// for good, so this runs in a process of its own.
	const alone = "FAAS_TEST_CORE_SCHED_ALONE"
	if os.Getenv(alone) == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
		cmd.Env = append(os.Environ(), alone+"=1")
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "--- PASS: "+t.Name()) {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	a1, _ := coreSchedChild(t)
	a2, _ := coreSchedChild(t)
	// Creating a group does not tag the calling thread.
	a, err := tagCoreGroupOnThread(nil, 0, a1)
	if err != nil {
		t.Fatal(err)
	}
	fromMainThread(t, func() {
		if got, err := tagCoreGroup([]int{a1}, a, a2); err != nil || got != a {
			t.Errorf("joined %x, %v, want %x", got, err, a)
		}
	})
	if own, err := coreSchedCookie(os.Getpid()); err != nil || own != 0 {
		t.Fatalf("the main thread holds %x, %v, want no cookie", own, err)
	}
}

func coreSchedChild(t *testing.T) (int, func()) {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop := func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }
	t.Cleanup(stop)
	return cmd.Process.Pid, stop
}

// fromMainThread runs f on the process's main thread. With one P, a goroutine
// f starts and waits for is scheduled on that thread too.
func fromMainThread(t *testing.T, f func()) {
	t.Helper()
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	release := make(chan struct{})
	defer close(release)
	// Each miss holds its thread, so the main one is soon the only idle one.
	for range 1000 {
		hit := make(chan bool)
		go func() {
			runtime.LockOSThread()
			main := unix.Gettid() == unix.Getpid()
			if main {
				runtime.UnlockOSThread()
				f()
			}
			hit <- main
			if !main {
				<-release
				runtime.UnlockOSThread()
			}
		}()
		if <-hit {
			return
		}
	}
	t.Fatal("no goroutine ran on the main thread")
}
