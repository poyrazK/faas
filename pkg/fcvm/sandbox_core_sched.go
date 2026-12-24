package fcvm

// Sandbox session VMs do not share a CPU core with anyone else
// (ADR-20261205174347 amendment 6).
//
// With hyper-threading on, two VMs can run on one core at the same moment and
// leak data to each other through it. Core scheduling (CONFIG_SCHED_CORE)
// tags tasks with a cookie, and the kernel runs two tasks on one core only
// when their cookies match. vmmd gives every account's sessions one cookie,
// so sessions of one account may share a core, and never share one with an
// app, a daemon or another account's session, which have another cookie or
// none.

import (
	"errors"
	"log/slog"
	"sync"
)

// errCoreSchedUnsupported reports a host without core scheduling: another OS,
// a kernel built without it, or hyper-threading off (nothing to isolate).
var errCoreSchedUnsupported = errors.New("fcvm: core scheduling is not available on this host")

// coreGroupTagger puts process pid in a core scheduling group. It joins the
// group of the first live peer that still holds cookie, else makes a new
// group, and returns the cookie pid ended up with.
type coreGroupTagger func(peers []int, cookie uint64, pid int) (uint64, error)

// sandboxCoreGroups remembers which session processes hold each account's
// cookie. A cookie lives as long as a process holds it, so a group is
// dropped with its last process. An adopted session is not in it after a
// vmmd restart: it keeps its cookie, and the account's next session starts a
// new group, which isolates more, not less.
type sandboxCoreGroups struct {
	tag coreGroupTagger // nil: off

	mu     sync.Mutex
	groups map[string]*coreGroup // by account
}

type coreGroup struct {
	cookie uint64
	pids   []int
}

// WithSandboxCoreScheduling tags sandbox session VMs this VMM launches
// (vmmd.toml sandbox_core_scheduling, FAAS_SANDBOX_CORE_SCHEDULING). Sessions
// already running keep what they launched with. A host without core
// scheduling logs why and launches sessions as before.
func (v *JailerVMM) WithSandboxCoreScheduling(enabled bool) *JailerVMM {
	v.sandboxCores.tag = nil
	if !enabled {
		return v
	}
	if err := probeCoreSched(); err != nil {
		slog.Default().Warn("vmm: sandbox sessions may share CPU cores", "err", err)
		return v
	}
	v.sandboxCores.tag = tagCoreGroup
	return v
}

// isolateSandboxCores tags a just-launched session. The launch's process
// becomes the jailer and then Firecracker, and both execs and new threads
// keep the cookie, so the vCPU threads have it before the guest runs. A
// failure leaves the session running untagged and is logged: the VM boundary
// does not depend on the cookie. release drops the process from its group and
// must run once the process has exited.
func (v *JailerVMM) isolateSandboxCores(l Lease, pid int) (release func()) {
	g := &v.sandboxCores
	if g.tag == nil || l.IsBuilder || !isSandboxSessionInstance(l.Instance) {
		return func() {}
	}
	if err := g.join(l.AccountID, pid); err != nil {
		slog.Default().Warn("vmm: sandbox session may share a CPU core", "instance", l.Instance, "err", err)
		return func() {}
	}
	return func() { g.leave(l.AccountID, pid) }
}

// join tags pid with the account's cookie. A session without an account gets
// a cookie of its own.
func (g *sandboxCoreGroups) join(account string, pid int) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	var peers []int
	var cookie uint64
	current := g.groups[account]
	if account != "" && current != nil {
		peers, cookie = current.pids, current.cookie
	}
	got, err := g.tag(peers, cookie, pid)
	if err != nil {
		return err
	}
	if account == "" {
		return nil
	}
	if current != nil && current.cookie == got {
		current.pids = append(current.pids, pid)
		return nil
	}
	if g.groups == nil {
		g.groups = make(map[string]*coreGroup)
	}
	g.groups[account] = &coreGroup{cookie: got, pids: []int{pid}}
	return nil
}

// leave forgets an exited process, and the group with its last one.
func (g *sandboxCoreGroups) leave(account string, pid int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	current := g.groups[account]
	if current == nil {
		return
	}
	for i, p := range current.pids {
		if p == pid {
			current.pids = append(current.pids[:i:i], current.pids[i+1:]...)
			break
		}
	}
	if len(current.pids) == 0 {
		delete(g.groups, account)
	}
}
