//go:build linux

package fcvm

import (
	"os"
	"os/exec"
	"testing"
)

// The kernel's own cookies: same account shares, others differ, a dead peer
// is not followed, and this process stays untagged.
func TestTagCoreGroupKernel(t *testing.T) {
	if err := probeCoreSched(); err != nil {
		t.Skip(err)
	}
	child := func() (int, func()) {
		t.Helper()
		cmd := exec.Command("sleep", "60")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		stop := func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }
		t.Cleanup(stop)
		return cmd.Process.Pid, stop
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
	a1, stopA1 := child()
	a2, _ := child()
	a3, _ := child()
	b1, _ := child()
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
	c1, _ := child()
	if got := tag([]int{b1}, a, c1); got == a || got == b {
		t.Fatalf("c1 joined %x through a peer with the wrong cookie", got)
	}
	tasks, err := os.ReadDir("/proc/self/task")
	if err != nil {
		t.Fatal(err)
	}
	if own, err := coreSchedCookie(os.Getpid()); err != nil || own != 0 {
		t.Fatalf("the test process holds %x, %v (%d threads), want no cookie", own, err, len(tasks))
	}
}
