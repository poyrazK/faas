package instancestats

import (
	"math"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

// NodeMemoryShadow compares, for one node, what admission books today with
// what admission by measured memory books (ADR-909). Admission uses
// MeasuredMB only when schedd enables measured admission.
type NodeMemoryShadow struct {
	ReservedMB int
	MeasuredMB int
	// Frozen counts the node's frozen instances, which peers cap per node
	// (FrozenMaxPerNode, ADR 20261101091815).
	Frozen int
}

// memoryShadow sums both bookings over the instances that count toward a
// node's RAM (invariant 2). An instance without an RSS sample books its full
// reservation in both columns. bridgeMB is each node's instance bridge
// memory (connection-survival ADR §2, the ADR-909 amendment): measured
// admission charges it on top; it reserves nothing.
func memoryShadow(instances []state.Instance, rows []InstanceStat, bridgeMB map[string]int) map[string]NodeMemoryShadow {
	rss := make(map[string]float64, len(rows))
	ladderFrozen := make(map[string]struct{})
	for _, row := range rows {
		rss[row.InstanceID] = row.RSSMB
		if row.IdleLadderLevel >= api.IdleLadderFreezeLevel {
			ladderFrozen[row.InstanceID] = struct{}{}
		}
	}
	out := make(map[string]NodeMemoryShadow)
	for _, in := range instances {
		if in.NodeID == "" || !state.State(in.State).CountsForRAM() {
			continue
		}
		sample, ok := rss[in.ID]
		if !ok {
			sample = math.NaN()
		}
		s := out[in.NodeID]
		s.ReservedMB += api.BillableRAMMB(in.RAMMB)
		if state.State(in.State) == state.StateFrozen {
			s.Frozen++
			// A paused VM cannot grow; its floor is FrozenChargeFloorMB
			// (ADR 20261031143521).
			s.MeasuredMB += api.FrozenChargeMB(in.RAMMB, sample)
		} else if _, l2 := ladderFrozen[in.ID]; l2 {
			// vmmd holds it quiet-paused at the idle ladder's freeze level
			// (ADR-20261107122928): charged with the frozen floor. Its
			// sample is still the window's p95, which covers the requests
			// it served, because a request resumes it without admission.
			s.MeasuredMB += api.FrozenChargeMB(in.RAMMB, sample)
		} else {
			s.MeasuredMB += api.MeasuredChargeMB(in.RAMMB, sample)
		}
		out[in.NodeID] = s
	}
	for node, mb := range bridgeMB {
		if node == "" || mb <= 0 {
			continue
		}
		s := out[node]
		s.MeasuredMB += mb
		out[node] = s
	}
	return out
}

// publishMemoryShadow records the shadow for admission and metrics. asOf is
// when the tick started, before it listed the instances.
func (p *Poller) publishMemoryShadow(instances []state.Instance, rows []InstanceStat, asOf time.Time) {
	p.publishMemoryShadowWithBridges(instances, rows, nil, asOf)
}

// publishMemoryShadowWithBridges is publishMemoryShadow with each node's
// instance bridge memory.
func (p *Poller) publishMemoryShadowWithBridges(instances []state.Instance, rows []InstanceStat, bridgeMB map[string]int, asOf time.Time) {
	if p.rssHistory == nil {
		p.rssHistory = newRSSHistory()
	}
	// A paused VM cannot grow, and a thaw re-admits its full reservation, so
	// a frozen instance is charged its latest sample, not the window's p95:
	// the memory a compression frees reaches admission with the next sample,
	// not ten minutes later (ADR 20261031190030). An instance vmmd holds
	// compressed at the idle ladder's L3 or L4 is charged the same way: what
	// stays resident is the share its wakes showed it needs, and the ladder
	// parks it at ten minutes, so the window's p95 would never let the
	// compression count (ADR-20261107122928 amendment 1).
	frozen := make(map[string]struct{})
	for _, in := range instances {
		if state.State(in.State) == state.StateFrozen {
			frozen[in.ID] = struct{}{}
		}
	}
	charged := make([]InstanceStat, 0, len(rows))
	sampled := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		if row.RSSMB >= 0 { // false for NaN, an unmeasured instance
			charge := p.rssHistory.chargeSample(row.InstanceID, row.RSSMB, asOf)
			_, isFrozen := frozen[row.InstanceID]
			if !isFrozen && row.IdleLadderLevel < api.IdleLadderColdLevel {
				row.RSSMB = charge
			}
			sampled[row.InstanceID] = struct{}{}
		}
		charged = append(charged, row)
	}
	// A gap in the samples (a vmmd restart, a late stream batch) used to
	// charge every instance its full reservation, which on a node booked past
	// its ceiling refused every wake until samples returned. An instance
	// sampled within MeasuredChargeHoldSeconds keeps its recent charge
	// instead (ADR 20261101091815).
	live := make(map[string]struct{}, len(instances))
	for _, in := range instances {
		live[in.ID] = struct{}{}
		if _, ok := sampled[in.ID]; ok {
			continue
		}
		_, isFrozen := frozen[in.ID]
		if held, ok := p.rssHistory.held(in.ID, asOf, isFrozen); ok {
			charged = append(charged, InstanceStat{InstanceID: in.ID, RSSMB: held})
		}
	}
	p.rssHistory.retain(live)
	shadow := memoryShadow(instances, charged, bridgeMB)
	if p.Reader != nil {
		p.Reader.replaceMemoryShadow(shadow, asOf)
	}
	if p.Metrics == nil {
		return
	}
	byNode := make(map[string][2]int, len(shadow))
	for node, s := range shadow {
		byNode[node] = [2]int{s.ReservedMB, s.MeasuredMB}
	}
	p.Metrics.ReplaceNodeMemoryShadow(byNode)
}

type memoryShadowSnapshot struct {
	byNode map[string]NodeMemoryShadow
	asOf   time.Time
}

func (r *Reader) replaceMemoryShadow(byNode map[string]NodeMemoryShadow, asOf time.Time) {
	r.shadow.Store(&memoryShadowSnapshot{byNode: byNode, asOf: asOf})
}

// MemoryReport is the node's measured charge and frozen instances from the
// latest tick, and the time that tick read the instances, under MeasuredMB's
// freshness; the node's own scheduler publishes it for its peers (ADR
// 20261101091815).
func (r *Reader) MemoryReport(nodeID string, now time.Time) (measuredMB, frozen int, asOf time.Time, ok bool) {
	snap := r.shadow.Load()
	if snap == nil || now.Sub(snap.asOf) > time.Duration(api.MeasuredAdmissionSampleMaxAgeMillis)*time.Millisecond {
		return 0, 0, time.Time{}, false
	}
	s, ok := snap.byNode[nodeID]
	return s.MeasuredMB, s.Frozen, snap.asOf, ok
}

// ReservedMB is the node's Σ(ram_mb + 8) over its resident instances from the
// latest tick, every owner's, under MeasuredMB's freshness: 0 for a node with
// none. fcvm_resident_ram_pct reports it over the node's ceiling (ADR
// 20261102072403).
func (r *Reader) ReservedMB(nodeID string, now time.Time) (int, bool) {
	snap := r.shadow.Load()
	if snap == nil || now.Sub(snap.asOf) > time.Duration(api.MeasuredAdmissionSampleMaxAgeMillis)*time.Millisecond {
		return 0, false
	}
	return snap.byNode[nodeID].ReservedMB, true
}

// MeasuredMB is the node's ADR-909 measured charge from the latest tick and
// the time that tick read the instances. ok is false when the node was not
// measured or the measurement is older than MeasuredAdmissionSampleMaxAgeMillis.
func (r *Reader) MeasuredMB(nodeID string, now time.Time) (int, time.Time, bool) {
	snap := r.shadow.Load()
	if snap == nil || now.Sub(snap.asOf) > time.Duration(api.MeasuredAdmissionSampleMaxAgeMillis)*time.Millisecond {
		return 0, time.Time{}, false
	}
	s, ok := snap.byNode[nodeID]
	return s.MeasuredMB, snap.asOf, ok
}

type vmMemorySnapshot struct {
	byNode map[string]map[string]float64
	charge map[string]map[string]float64
	asOf   time.Time
}

// vmSample is one VM's memory as vmmd reported it, in MB: resident is
// memory.current, charge its guest memory without host page cache
// (ADR-20261205174347 §4). NaN marks a value vmmd did not report.
type vmSample struct {
	node, instance   string
	resident, charge float64
}

func bytesToMB(b *int64) float64 {
	if b == nil || *b < 0 {
		return math.NaN()
	}
	return float64(*b) / float64(1024*1024)
}

// vmSamplesFromTelemetry reads every VM in the nodes' fresh capacity stream
// batches, VMs without an instances row (agent runs, sandbox sessions)
// included. A VM two nodes' batches list, as during a move, counts once, on
// the node whose batch is newest.
func vmSamplesFromTelemetry(snapshot []sched.NodeTelemetryWithNode) []vmSample {
	type pick struct {
		at time.Time
		s  vmSample
	}
	byInstance := make(map[string]pick, len(snapshot))
	for _, cached := range snapshot {
		in := cached.Telemetry
		if in.InstanceID == "" || cached.NodeID == "" {
			continue
		}
		if prev, seen := byInstance[in.InstanceID]; seen && !cached.SampledAt.After(prev.at) {
			continue
		}
		byInstance[in.InstanceID] = pick{at: cached.SampledAt, s: vmSample{node: cached.NodeID, instance: in.InstanceID,
			resident: bytesToMB(in.ResidentBytes), charge: bytesToMB(in.ChargeBytes)}}
	}
	out := make([]vmSample, 0, len(byInstance))
	for _, p := range byInstance {
		out = append(out, p.s)
	}
	return out
}

// vmSamplesFromStats reads every VM of one node's Stats reply.
func vmSamplesFromStats(nodeID string, snap *sched.StatsSnapshot) []vmSample {
	if snap == nil || nodeID == "" {
		return nil
	}
	out := make([]vmSample, 0, len(snap.Instances))
	for _, in := range snap.Instances {
		if in.InstanceID == "" {
			continue
		}
		out = append(out, vmSample{node: nodeID, instance: in.InstanceID,
			resident: bytesToMB(in.ResidentBytes), charge: bytesToMB(in.ChargeBytes)})
	}
	return out
}

// publishVMMemory keeps each VM's latest memory by node. Unlike the
// measurement above it covers VMs without an instances row, such as agent
// run VMs and sandbox sessions (ADR-20261027090015 §3, ADR-20261205174347).
func (p *Poller) publishVMMemory(samples []vmSample, asOf time.Time) {
	if p.Reader != nil {
		p.Reader.replaceVMMemory(samples, asOf)
	}
}

func (r *Reader) replaceVMMemory(samples []vmSample, asOf time.Time) {
	byNode := make(map[string]map[string]float64)
	charge := make(map[string]map[string]float64)
	put := func(m map[string]map[string]float64, node, instance string, mb float64) {
		if m[node] == nil {
			m[node] = make(map[string]float64)
		}
		m[node][instance] = mb
	}
	for _, s := range samples {
		if s.node == "" || !(s.resident >= 0) { // NaN: not measured
			continue
		}
		put(byNode, s.node, s.instance, s.resident)
		// Without a charge reading (an older vmmd) the charge is
		// memory.current, the figure admission used before.
		c := s.resident
		if s.charge >= 0 {
			c = s.charge
		}
		put(charge, s.node, s.instance, c)
	}
	r.vmMemory.Store(&vmMemorySnapshot{byNode: byNode, charge: charge, asOf: asOf})
}

// VMCharge is every VM's latest guest memory (MB) on a node, without the
// host page cache VMMemory counts, falling back to VMMemory's figure for a
// VM whose vmmd does not report it (ADR-20261205174347 §4), and when the
// tick that read it started. ok is false when the sample is older than
// MeasuredAdmissionSampleMaxAgeMillis.
func (r *Reader) VMCharge(nodeID string, now time.Time) (map[string]float64, time.Time, bool) {
	snap := r.vmMemory.Load()
	if snap == nil || now.Sub(snap.asOf) > time.Duration(api.MeasuredAdmissionSampleMaxAgeMillis)*time.Millisecond {
		return nil, time.Time{}, false
	}
	return snap.charge[nodeID], snap.asOf, true
}

// VMMemory and VMCharge return the snapshot's own maps, shared by every
// caller until the next tick: callers must not modify them.

// VMMemory is every VM's latest memory sample (MB) on a node and when the
// tick that read it started. ok is false when the sample is older than
// MeasuredAdmissionSampleMaxAgeMillis.
func (r *Reader) VMMemory(nodeID string, now time.Time) (map[string]float64, time.Time, bool) {
	snap := r.vmMemory.Load()
	if snap == nil || now.Sub(snap.asOf) > time.Duration(api.MeasuredAdmissionSampleMaxAgeMillis)*time.Millisecond {
		return nil, time.Time{}, false
	}
	return snap.byNode[nodeID], snap.asOf, true
}
