package fcvm

import (
	"context"
	"time"
)

// egressDrainTimeout bounds the egress drain hook so a wedged namespace can
// never hold a teardown. The hook lists two nft sets, which takes
// milliseconds.
const egressDrainTimeout = 2 * time.Second

// EgressDrainFunc receives one instance's identity at teardown, after its
// guest is dead and before its network namespace is removed (ADR-371
// addendum 2). vmmd's egress flow logger uses it to read the instance's
// egress_flows and egress_blocked sets one last time: its 15-second poll
// never sees an instance that lived or died between two polls, such as a job
// that tried to send mail and exited. The hook must be quick and must not
// block on a database; the context carries the timeout.
type EgressDrainFunc func(ctx context.Context, instance string, meta LiveEgressInstance)

// SetEgressDrain wires the teardown-time egress drain. NOT safe to call
// concurrently with Wake or Destroy; cmd/vmmd wires it once at startup, before
// serving traffic. A nil fn disables it.
func (m *Manager) SetEgressDrain(fn EgressDrainFunc) {
	m.egressDrain = fn
}

// egressIdentityOf is the app, account and static egress address an
// instance's egress belongs to. The drain takes the namespace from the
// retained network config, which outlives the live entry.
func (m *Manager) egressIdentityOf(inst *Instance) LiveEgressInstance {
	if inst == nil {
		return LiveEgressInstance{}
	}
	pins := m.staticEgressPins()
	m.mu.Lock()
	defer m.mu.Unlock()
	if inst.QualificationOnly {
		return LiveEgressInstance{}
	}
	return liveEgressEntry(inst, pins)
}

// cleanupInstance is cleanup for a caller that holds the live Instance, which
// most teardown paths removed from m.live before cleaning up. It carries the
// instance's app and account to the egress drain; cleanup alone has only the
// lease and network config, so failed boots, qualification runs and
// recovered leases drain nothing.
func (m *Manager) cleanupInstance(ctx context.Context, inst *Instance) error {
	return m.cleanupWithEgress(ctx, inst.Lease, inst.Net, inst.WorkloadNames, m.egressIdentityOf(inst))
}

// drainEgress calls the egress drain once per retained cleanup, with the
// guest dead and its namespace still in place. Without an app or account the
// rows could not be attributed, so nothing is drained.
func (m *Manager) drainEgress(ctx context.Context, retained *instanceCleanup) {
	fn := m.egressDrain
	if fn == nil || retained.drained || retained.lease.Networkless {
		return
	}
	meta := retained.egress
	if meta.AppID == "" && meta.AccountID == "" {
		return
	}
	meta.Netns = retained.net.Netns
	if meta.Netns == "" {
		return
	}
	retained.drained = true
	ctx, cancel := context.WithTimeout(ctx, egressDrainTimeout)
	defer cancel()
	fn(ctx, retained.lease.Instance, meta)
}
