package fcvm

import (
	"errors"
	"slices"
	"testing"
)

// fakeCores is a coreGroupTagger over a map: a peer is joinable while it
// holds the cookie asked for.
type fakeCores struct {
	held map[int]uint64
	next uint64
	err  error
}

func (f *fakeCores) tag(peers []int, cookie uint64, pid int) (uint64, error) {
	if f.err != nil {
		return 0, f.err
	}
	for _, p := range peers {
		if f.held[p] == cookie {
			f.held[pid] = cookie
			return cookie, nil
		}
	}
	f.next++
	f.held[pid] = f.next
	return f.next, nil
}

func coreVMM() (*JailerVMM, *fakeCores) {
	f := &fakeCores{held: map[int]uint64{}}
	v := &JailerVMM{}
	v.sandboxCores.tag = f.tag
	return v, f
}

func session(id, account string) Lease { return Lease{Instance: "sandbox-" + id, AccountID: account} }

func TestSandboxCoreGroupsPerAccount(t *testing.T) {
	v, f := coreVMM()
	leaveA1 := v.isolateSandboxCores(session("a1", "a"), 1)
	leaveA2 := v.isolateSandboxCores(session("a2", "a"), 2)
	v.isolateSandboxCores(session("b1", "b"), 3)
	if f.held[1] != f.held[2] || f.held[1] == f.held[3] {
		t.Fatalf("cookies = %v, want one per account", f.held)
	}
	// The group outlives its first session.
	leaveA1()
	delete(f.held, 1)
	v.isolateSandboxCores(session("a3", "a"), 4)
	if f.held[4] != f.held[2] {
		t.Fatalf("cookies = %v, want a3 with a2", f.held)
	}
	leaveA2()
	if got := v.sandboxCores.groups["a"].pids; !slices.Equal(got, []int{4}) {
		t.Fatalf("group a = %v, want only a3's process", got)
	}
}

func TestSandboxCoreGroupEndsWithItsLastProcess(t *testing.T) {
	v, f := coreVMM()
	leave := v.isolateSandboxCores(session("a1", "a"), 1)
	leave()
	if len(v.sandboxCores.groups) != 0 {
		t.Fatalf("groups = %v, want none", v.sandboxCores.groups)
	}
	first := f.held[1]
	v.isolateSandboxCores(session("a2", "a"), 2)
	if f.held[2] == first {
		t.Fatal("a session joined a group with no live process")
	}
}

// A PID reused by another account's session holds another cookie.
func TestSandboxCoreGroupIgnoresAReusedPID(t *testing.T) {
	v, f := coreVMM()
	v.isolateSandboxCores(session("a1", "a"), 1)
	f.held[1] = 99
	v.isolateSandboxCores(session("a2", "a"), 2)
	if f.held[2] == 99 {
		t.Fatal("a session joined another process's group through a reused PID")
	}
}

func TestSandboxCoresOnlyTagsSessions(t *testing.T) {
	v, f := coreVMM()
	v.isolateSandboxCores(Lease{Instance: "app-1", AccountID: "a"}, 1)
	v.isolateSandboxCores(Lease{Instance: "sandbox-x", AccountID: "a", IsBuilder: true}, 2)
	if len(f.held) != 0 {
		t.Fatalf("tagged %v, want sessions only", f.held)
	}
	// Without an account, sessions must not end up together.
	v.isolateSandboxCores(session("n1", ""), 3)
	v.isolateSandboxCores(session("n2", ""), 4)
	if f.held[3] == f.held[4] {
		t.Fatal("two sessions without an account share a group")
	}
	(&JailerVMM{}).isolateSandboxCores(session("off", "a"), 5)() // the switch off
}

func TestSandboxCoresFailureKeepsTheSession(t *testing.T) {
	v, f := coreVMM()
	f.err = errors.New("no")
	v.isolateSandboxCores(session("a1", "a"), 1)()
	if len(v.sandboxCores.groups) != 0 {
		t.Fatalf("groups = %v after a failed tag", v.sandboxCores.groups)
	}
}
