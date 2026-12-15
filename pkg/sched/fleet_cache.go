package sched

import (
	"sort"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched/flowcount"
	"github.com/onebox-faas/faas/pkg/state"
)

// NodeRegistry is the schedd-side cache of active compute nodes. The
// bootstrap snapshot is replaced incrementally by compute_node_changed
// notifications, so placement and observers do not have to enumerate the
// database on every hot-path operation.
type NodeRegistry struct {
	mu    sync.RWMutex
	nodes map[string]state.ComputeNode
}

// NewNodeRegistry seeds a registry from the active-node bootstrap snapshot.
func NewNodeRegistry(nodes []state.ComputeNode) *NodeRegistry {
	r := &NodeRegistry{nodes: make(map[string]state.ComputeNode, len(nodes))}
	for _, node := range nodes {
		if node.ID != "" && node.Active {
			r.nodes[node.ID] = node
		}
	}
	return r
}

// Refresh applies one compute-node notification. Inactive or empty rows are
// removed so a drain becomes visible to placement immediately after the
// notification is processed.
func (r *NodeRegistry) Refresh(node state.ComputeNode) {
	if r == nil || node.ID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !node.Active {
		delete(r.nodes, node.ID)
		return
	}
	r.nodes[node.ID] = node
}

// Remove evicts a node whose row disappeared between notification and
// refresh, or whose active flag changed to false.
func (r *NodeRegistry) Remove(nodeID string) {
	if r == nil || nodeID == "" {
		return
	}
	r.mu.Lock()
	delete(r.nodes, nodeID)
	r.mu.Unlock()
}

// Node returns the registry's row for nodeID, if the node is active.
func (r *NodeRegistry) Node(nodeID string) (state.ComputeNode, bool) {
	if r == nil {
		return state.ComputeNode{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	node, ok := r.nodes[nodeID]
	return node, ok
}

// Snapshot returns a stable copy suitable for a placement or observer sweep.
func (r *NodeRegistry) Snapshot() []state.ComputeNode {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]state.ComputeNode, 0, len(r.nodes))
	for _, node := range r.nodes {
		out = append(out, node)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// NodeTelemetry is one vmmd Stats row transported inside a node's persistent
// capacity stream. The outer stream frame supplies NodeID and SampledAt.
// Pointer fields preserve the existing absent-versus-zero semantics.
type NodeTelemetry struct {
	InstanceID    string
	ResidentBytes *int64
	// ChargeBytes is the VM's guest memory without host page cache
	// (ADR-20261205174347 §4); nil from an older vmmd.
	ChargeBytes         *int64
	DiskUsedBytes       *int64
	DiskCapacityBytes   *int64
	CPUPct              *float64
	CPUSeconds          *float64
	CPUThrottledSeconds *float64
	InflightRequests    int64
	RequestCountTotal   *int64
	LastRequestAt       time.Time
	NetTxBytes          *int64
	NetRxBytes          *int64
	InternalTxBytes     *int64
	OpenConns           int64
	// OpenInboundConns is the part of OpenConns a peer opened toward the
	// instance; nil on nodes that do not report the split.
	OpenInboundConns *int64
	// OpenConnsUnavailable reports that the node could not read conntrack
	// for this report: OpenConns is not a real zero.
	OpenConnsUnavailable bool
	FlowSummaries        []flowcount.FlowSummary
	// ADR-361 decision 6 fan-out sample and plan ceiling (0 = none).
	EgressNewDestinationsPerMin      *int64
	EgressNewDestinationsLimitPerMin int64
	// ADR-361 decision 9 flood drops and ceiling (0 = none).
	EgressFloodDropsPerMin      *int64
	EgressFloodDropsLimitPerMin int64
	// QuietPaused (ADR-1151): vmmd holds the instance paused between requests.
	QuietPaused bool
	// IdleLadderLevel (ADR-20261107122928) is the idle ladder level vmmd
	// holds a quiet-paused instance at: 1 quiet pause, 2 freeze. 0 otherwise.
	IdleLadderLevel int32
	// Frozen (ADR-1151): vmmd holds the instance frozen in place.
	Frozen bool
	// QuietPause is the instance's quiet pause record for the pause ledger
	// (ADR-20261023171905).
	QuietPause QuietPauseRecord
}

// NodeTelemetryCache holds the most recent batched report from each node.
// It is intentionally independent from nodeCapacityTable: capacity and
// per-instance observability have different consumers and can age out
// independently without coupling their locks.
type NodeTelemetryCache struct {
	mu    sync.RWMutex
	nodes map[string]telemetryEntry
	// bridges is each node's instance bridge memory from the same stream
	// (connection-survival ADR §2): node-level, so kept beside the rows.
	bridges map[string]bridgeMemorySample
	// cpuPressure is each node's CPU pressure readings from the same stream
	// (ADR 20261030100950).
	cpuPressure map[string]cpuPressureSample
}

type cpuPressureSample struct {
	reading  NodeCPUPressure
	lastSeen time.Time
}

type bridgeMemorySample struct {
	bytes    int64
	lastSeen time.Time
}

// ReplaceInstanceBridge records a node's instance bridge memory.
func (c *NodeTelemetryCache) ReplaceInstanceBridge(nodeID string, receivedAt time.Time, bytes int64) {
	if c == nil || nodeID == "" || bytes < 0 {
		return
	}
	c.mu.Lock()
	if c.bridges == nil {
		c.bridges = make(map[string]bridgeMemorySample)
	}
	c.bridges[nodeID] = bridgeMemorySample{bytes: bytes, lastSeen: receivedAt}
	c.mu.Unlock()
}

// InstanceBridgeMB returns each node's fresh instance bridge memory in MiB,
// rounded up.
func (c *NodeTelemetryCache) InstanceBridgeMB(now time.Time) map[string]int {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make(map[string]int, len(c.bridges))
	for nodeID, s := range c.bridges {
		if now.Sub(s.lastSeen) <= TelemetryFreshness {
			out[nodeID] = BytesToMiBCeil(s.bytes)
		}
	}
	return out
}

// BytesToMiBCeil converts a byte count to MiB, rounding up.
func BytesToMiBCeil(b int64) int {
	if b <= 0 {
		return 0
	}
	return int((b + (1 << 20) - 1) >> 20)
}

// InstanceBridgeSink applies a node's instance bridge memory from its
// capacity stream.
type InstanceBridgeSink func(nodeID string, receivedAt time.Time, bytes int64)

// NodeCPUPressure is a node's CPU pressure readings (ADR 20261030100950):
// the share of the last 10 s in which a tenant task waited for a CPU, and
// the host's busy share of its CPUs over api.NodeCPUBusyWindowSeconds, both
// in percent.
type NodeCPUPressure struct {
	SomeAvg10   float64
	BusyPercent float64
}

// Pressured reports whether the readings put the node under CPU pressure:
// tenant tasks wait while the host's CPUs are nearly all busy, so the wait
// is not only one app's own cpu.max quota.
func (p NodeCPUPressure) Pressured() bool {
	return p.SomeAvg10 >= api.NodeCPUPressureStallPercent && p.BusyPercent >= api.NodeCPUPressureBusyPercent
}

// CPUPressureSink applies a node's CPU pressure readings from its capacity
// stream.
type CPUPressureSink func(nodeID string, receivedAt time.Time, reading NodeCPUPressure)

// ReplaceCPUPressure records a node's CPU pressure readings.
func (c *NodeTelemetryCache) ReplaceCPUPressure(nodeID string, receivedAt time.Time, reading NodeCPUPressure) {
	if c == nil || nodeID == "" {
		return
	}
	c.mu.Lock()
	if c.cpuPressure == nil {
		c.cpuPressure = make(map[string]cpuPressureSample)
	}
	c.cpuPressure[nodeID] = cpuPressureSample{reading: reading, lastSeen: receivedAt}
	c.mu.Unlock()
}

// CPUPressure returns each node's fresh CPU pressure readings.
func (c *NodeTelemetryCache) CPUPressure(now time.Time) map[string]NodeCPUPressure {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make(map[string]NodeCPUPressure, len(c.cpuPressure))
	for nodeID, s := range c.cpuPressure {
		if now.Sub(s.lastSeen) <= TelemetryFreshness {
			out[nodeID] = s.reading
		}
	}
	return out
}

type telemetryEntry struct {
	sampledAt time.Time
	lastSeen  time.Time
	rows      []NodeTelemetry
}

// TelemetryFreshness is the maximum age accepted by the local observer
// projection. The vmmd publisher reports every second, so this tolerates a
// few transient missed ticks while preventing old node data from persisting.
const TelemetryFreshness = 5 * time.Second

// NewNodeTelemetryCache constructs an empty cache.
func NewNodeTelemetryCache() *NodeTelemetryCache {
	return &NodeTelemetryCache{nodes: make(map[string]telemetryEntry)}
}

// Replace atomically replaces one node's complete telemetry batch. A copied
// slice prevents a caller reusing its protobuf-conversion buffer from racing
// readers.
func (c *NodeTelemetryCache) Replace(nodeID string, sampledAt, receivedAt time.Time, rows []NodeTelemetry) {
	if c == nil || nodeID == "" {
		return
	}
	copyRows := cloneNodeTelemetryRows(rows)
	c.mu.Lock()
	if c.nodes == nil {
		c.nodes = make(map[string]telemetryEntry)
	}
	c.nodes[nodeID] = telemetryEntry{sampledAt: sampledAt, lastSeen: receivedAt, rows: copyRows}
	c.mu.Unlock()
}

// Snapshot flattens fresh node batches into one copy for the schedd-side
// metrics reader. The caller supplies the clock so tests can exercise expiry.
func (c *NodeTelemetryCache) Snapshot(now time.Time) []NodeTelemetryWithNode {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	var out []NodeTelemetryWithNode
	for nodeID, entry := range c.nodes {
		if now.Sub(entry.lastSeen) > TelemetryFreshness {
			continue
		}
		for _, row := range entry.rows {
			out = append(out, NodeTelemetryWithNode{NodeID: nodeID, SampledAt: entry.sampledAt, Telemetry: cloneNodeTelemetry(row)})
		}
	}
	return out
}

func cloneNodeTelemetryRows(rows []NodeTelemetry) []NodeTelemetry {
	if len(rows) == 0 {
		return nil
	}
	out := make([]NodeTelemetry, len(rows))
	for i, row := range rows {
		out[i] = cloneNodeTelemetry(row)
	}
	return out
}

func cloneNodeTelemetry(row NodeTelemetry) NodeTelemetry {
	if row.OpenInboundConns != nil {
		v := *row.OpenInboundConns
		row.OpenInboundConns = &v
	}
	row.FlowSummaries = append([]flowcount.FlowSummary(nil), row.FlowSummaries...)
	return row
}

// freshestRow returns the instance's row from the most recently received
// fresh node report (ties broken by node ID). An instance can appear in two
// nodes' fresh reports during a move or a drain; every flow lookup reads the
// same row so the total, the inbound count and the summaries agree. The
// caller holds c.mu.
func (c *NodeTelemetryCache) freshestRow(instanceID string, now time.Time) (NodeTelemetry, bool) {
	var (
		best         NodeTelemetry
		bestReceived time.Time
		bestNode     string
		found        bool
	)
	for nodeID, entry := range c.nodes {
		if now.Sub(entry.lastSeen) > TelemetryFreshness {
			continue
		}
		for _, row := range entry.rows {
			if row.InstanceID != instanceID {
				continue
			}
			if !found || entry.lastSeen.After(bestReceived) || (entry.lastSeen.Equal(bestReceived) && nodeID < bestNode) {
				best, bestReceived, bestNode, found = row, entry.lastSeen, nodeID, true
			}
			break
		}
	}
	return best, found
}

// LookupOpenConns returns the freshest compute-side conntrack count for an
// instance. A miss means the node report is absent or stale, or the node
// could not read conntrack; callers should use their safe fallback rather
// than treating a zero as authoritative.
func (c *NodeTelemetryCache) LookupOpenConns(instanceID string, now time.Time) (int64, bool) {
	if c == nil || instanceID == "" {
		return 0, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	row, ok := c.freshestRow(instanceID, now)
	if !ok || row.OpenConnsUnavailable {
		return 0, false
	}
	return row.OpenConns, true
}

// LookupOpenInboundConns returns the freshest compute-side count of flows a
// peer opened toward an instance, from the same row LookupOpenConns reads.
// found reports a fresh row for the instance; known reports that its node
// split the count by direction. A fresh row from an older node, or from a
// node whose conntrack read failed, is found but not known.
func (c *NodeTelemetryCache) LookupOpenInboundConns(instanceID string, now time.Time) (value int64, found, known bool) {
	if c == nil || instanceID == "" {
		return 0, false, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	row, ok := c.freshestRow(instanceID, now)
	if !ok {
		return 0, false, false
	}
	if row.OpenConnsUnavailable || row.OpenInboundConns == nil {
		return 0, true, false
	}
	return *row.OpenInboundConns, true, true
}

// LookupInflightRequests returns a fresh per-instance request count and the
// scheduler-local receipt timestamp. Using the receipt clock lets rollout
// draining reject a pre-handoff zero without trusting cross-node clock sync.
func (c *NodeTelemetryCache) LookupInflightRequests(instanceID string, now time.Time) (inflight int64, receivedAt time.Time, ok bool) {
	if c == nil || instanceID == "" {
		return 0, time.Time{}, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	var (
		bestInflight int64
		bestReceived time.Time
		found        bool
	)
	for _, entry := range c.nodes {
		if now.Sub(entry.lastSeen) > TelemetryFreshness {
			continue
		}
		for _, row := range entry.rows {
			if row.InstanceID == instanceID && (!found || entry.lastSeen.After(bestReceived)) {
				bestInflight = row.InflightRequests
				bestReceived = entry.lastSeen
				found = true
			}
		}
	}
	return bestInflight, bestReceived, found
}

// LookupFlowSummaries returns the freshest bounded endpoint summaries for an
// instance. A fresh report with no summaries is a successful empty result;
// callers should use the boolean to distinguish it from a stale/missing row.
func (c *NodeTelemetryCache) LookupFlowSummaries(instanceID string, now time.Time) ([]flowcount.FlowSummary, bool) {
	if c == nil || instanceID == "" {
		return nil, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	row, ok := c.freshestRow(instanceID, now)
	if !ok {
		return nil, false
	}
	return append([]flowcount.FlowSummary(nil), row.FlowSummaries...), true
}

// NodeTelemetryWithNode is the flattened cache view used by the stats
// projection; keeping node identity here avoids duplicating it per wire row.
type NodeTelemetryWithNode struct {
	NodeID    string
	SampledAt time.Time
	Telemetry NodeTelemetry
}

// TelemetrySink is the schedd-side callback used by ReportCapacity. It keeps
// the gRPC package independent of the cache implementation.
type TelemetrySink func(nodeID string, sampledAt, receivedAt time.Time, rows []NodeTelemetry) error

// NodeUsageCache keeps the bulk database fallback bounded when vmmd has not
// published a fresh capacity sample yet. It is deliberately short-lived: the
// live capacity stream is authoritative during steady state, while this cache
// only bridges startup and transient publisher gaps.
type NodeUsageCache struct {
	mu          sync.RWMutex
	refreshedAt time.Time
	used        map[string]int64
}

const NodeUsageFreshness = 1 * time.Second

func NewNodeUsageCache() *NodeUsageCache {
	return &NodeUsageCache{used: make(map[string]int64)}
}

// Lookup returns a complete cached answer only when every requested node is
// represented. Zero-valued nodes are stored explicitly, so an aggregate query
// that returns no row still has a cache entry.
func (c *NodeUsageCache) Lookup(nodeIDs []string, now time.Time) (map[string]int64, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if now.Sub(c.refreshedAt) > NodeUsageFreshness {
		return nil, false
	}
	out := make(map[string]int64, len(nodeIDs))
	for _, id := range nodeIDs {
		used, ok := c.used[id]
		if !ok {
			return nil, false
		}
		out[id] = used
	}
	return out, true
}

// Replace records a bulk answer, including explicit zeros for nodes omitted
// by SQL's GROUP BY aggregate.
func (c *NodeUsageCache) Replace(nodeIDs []string, used map[string]int64, now time.Time) {
	if c == nil {
		return
	}
	next := make(map[string]int64, len(nodeIDs))
	for _, id := range nodeIDs {
		next[id] = used[id]
	}
	c.mu.Lock()
	c.used = next
	c.refreshedAt = now
	c.mu.Unlock()
}
