package instancestats

import (
	"context"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/sched"
)

// ADR-20261214155209 amendment 5: a sandbox VM's transmitted bytes count as
// its account's egress. vmmd reports every VM's cumulative counters, but a
// tick's app rows are joined with instances rows, which sandbox VMs do not
// have, so their bytes were dropped. The poller hands them to a recorder
// instead.

// SandboxEgressUsage is one reading of a sandbox VM's cumulative transmit
// counters. InternalTxBytes is the part sent to Gregale's own addresses.
type SandboxEgressUsage struct {
	InstanceID      string
	SandboxID       string
	NodeID          string
	TxBytes         int64
	InternalTxBytes int64
	ObservedAt      time.Time
}

// SandboxEgressUsageHandler records one reading. The counters are cumulative,
// so a failed call loses nothing while the VM lives: the next reading carries
// it.
type SandboxEgressUsageHandler func(ctx context.Context, usage SandboxEgressUsage) error

// sandboxEgressUsageEvery is how often a VM whose counter moved is recorded.
// A VM that leaves the node's report is recorded once more with its last
// reading, so at most the bytes of its last tick are missed.
const sandboxEgressUsageEvery = 30 * time.Second

// WithSandboxEgressUsageHandler records sandbox VMs' transmitted bytes.
func (p *Poller) WithSandboxEgressUsageHandler(handler SandboxEgressUsageHandler) *Poller {
	if p != nil {
		p.SandboxEgressUsageHandler = handler
	}
	return p
}

// sandboxEgressUsageState is what the poller remembers between ticks.
type sandboxEgressUsageState struct {
	mu   sync.Mutex
	seen map[string]*sandboxEgressSeen
}

type sandboxEgressSeen struct {
	last       SandboxEgressUsage
	recordedTx int64
	recordedAt time.Time
	recorded   bool
}

func sandboxEgressUsageOf(nodeID, instanceID string, tx, internal *int64) (SandboxEgressUsage, bool) {
	sandboxID, ok := sched.SandboxIDOfInstance(instanceID)
	if !ok || tx == nil || *tx < 0 {
		return SandboxEgressUsage{}, false
	}
	u := SandboxEgressUsage{InstanceID: instanceID, SandboxID: sandboxID, NodeID: nodeID, TxBytes: *tx}
	if internal != nil && *internal > 0 {
		u.InternalTxBytes = *internal
	}
	return u, true
}

func sandboxEgressUsageFromTelemetry(snapshot []sched.NodeTelemetryWithNode) []SandboxEgressUsage {
	var out []SandboxEgressUsage
	for _, cached := range snapshot {
		in := cached.Telemetry
		if u, ok := sandboxEgressUsageOf(cached.NodeID, in.InstanceID, in.NetTxBytes, in.InternalTxBytes); ok {
			out = append(out, u)
		}
	}
	return out
}

func sandboxEgressUsageFromStats(nodeID string, snap *sched.StatsSnapshot) []SandboxEgressUsage {
	if snap == nil {
		return nil
	}
	var out []SandboxEgressUsage
	for _, in := range snap.Instances {
		if u, ok := sandboxEgressUsageOf(nodeID, in.InstanceID, in.NetTxBytes, in.InternalTxBytes); ok {
			out = append(out, u)
		}
	}
	return out
}

// recordSandboxEgressUsage hands SandboxEgressUsageHandler the readings due:
// a VM seen for the first time, one whose counter moved since it was last
// recorded sandboxEgressUsageEvery ago or more, and the last reading of a VM
// that left the report.
func (p *Poller) recordSandboxEgressUsage(ctx context.Context, readings []SandboxEgressUsage, now time.Time) {
	if p == nil || p.SandboxEgressUsageHandler == nil {
		return
	}
	for _, u := range p.sandboxEgressUsage.due(readings, now) {
		p.runEnforcement("egress-usage/"+u.InstanceID, func() {
			if err := p.SandboxEgressUsageHandler(ctx, u); err != nil && p.Log != nil {
				p.Log.Warn("instance stats: sandbox egress usage handler failed", "instance_id", u.InstanceID, "err", err)
			}
		})
	}
}

func (s *sandboxEgressUsageState) due(readings []SandboxEgressUsage, now time.Time) []SandboxEgressUsage {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen == nil {
		s.seen = make(map[string]*sandboxEgressSeen)
	}
	var due []SandboxEgressUsage
	present := make(map[string]bool, len(readings))
	for _, u := range readings {
		u.ObservedAt = now
		present[u.InstanceID] = true
		seen := s.seen[u.InstanceID]
		if seen == nil {
			seen = &sandboxEgressSeen{}
			s.seen[u.InstanceID] = seen
		}
		seen.last = u
		if !seen.recorded || (u.TxBytes != seen.recordedTx && now.Sub(seen.recordedAt) >= sandboxEgressUsageEvery) {
			seen.recorded, seen.recordedTx, seen.recordedAt = true, u.TxBytes, now
			due = append(due, u)
		}
	}
	for id, seen := range s.seen {
		if present[id] {
			continue
		}
		if seen.last.TxBytes != seen.recordedTx {
			// Its last reading, dated after the one recorded before it.
			last := seen.last
			last.ObservedAt = now
			seen.recordedTx, seen.recordedAt = last.TxBytes, now
			due = append(due, last)
		}
		// A node whose report fails for a tick drops every VM at once; the
		// entry stays for a while so that VM is not recorded anew each time
		// the report comes back.
		if now.Sub(seen.last.ObservedAt) >= 2*sandboxEgressUsageEvery {
			delete(s.seen, id)
		}
	}
	return due
}
