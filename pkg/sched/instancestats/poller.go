package instancestats

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

// DefaultStatsInterval is the per-Tick cadence (issue #170 / PR-A).
// 200 ms = 5 Hz; the 250 ms spike-capture acceptance gate in issue
// #170's metal test passes at one or two ticks. A future #172 config
// knob (StatsInterval) will plumb this through cmd/schedd without
// touching the Reader API.
const DefaultStatsInterval = 200 * time.Millisecond

// statsCallTimeout bounds one node's Stats read, so a slow or dead vmmd
// costs a sweep at most this long instead of the gRPC client's one-minute
// default.
const statsCallTimeout = 2 * time.Second

// DefaultFreshness is the staleness budget used by Reader's signal
// accessors. Rows remain available through snapshot accessors for
// diagnostics, but stale rows cannot drive reactive scaling.
const DefaultFreshness = 5 * time.Second

// Dialer is the per-tick per-node VMM transport factory. Mirrors
// pkg/sched.HeartbeatDialer (issue #120 / PR #122): the poller
// dials fresh per Tick and closes the VMM when the sweep is done,
// so vmmd conn churn is bounded by the dialer. cmd/schedd passes
// HeartbeatDialerFunc(deps.dialVMM) so the production closure
// (overlay.Dial) is reused bit-for-bit — no second dial primitive
// per call site.
type Dialer interface {
	Dial(ctx context.Context, targetURL string, tlsCfg *tls.Config) (sched.VMM, error)
}

// DialerFunc adapts an ordinary function to the Dialer interface.
// Same precedent as HeartbeatDialerFunc in pkg/sched/heartbeat.go.
type DialerFunc func(ctx context.Context, targetURL string, tlsCfg *tls.Config) (sched.VMM, error)

// Dial implements Dialer.
func (f DialerFunc) Dial(ctx context.Context, targetURL string, tlsCfg *tls.Config) (sched.VMM, error) {
	return f(ctx, targetURL, tlsCfg)
}

// StatsRouter is the cached, per-node Stats surface used by the owner-scoped
// autoscaling reader. Unlike Dialer, it does not create and close a transport
// on every sample: production wires the Engine's VMMRouter, which amortises one
// mTLS connection per compute node.
type StatsRouter interface {
	Stats(ctx context.Context, nodeID string) (*sched.StatsSnapshot, error)
}

// DiskPressureHandler is called once when an instance first reaches the full
// writable-filesystem threshold. The handler owns the lifecycle action (for
// example, destroy and cold-replace); returning an error leaves the pressure
// unacknowledged so the next sample retries it.
type DiskPressureHandler func(context.Context, InstanceStat, fcvm.DiskPressure) error

// EgressAbuseHandler is called once when an instance reaches an ADR-361
// egress abuse ceiling: destination fan-out (decision 6) or per-destination
// flood drops (decision 9). observed and limit are the signal's value and
// ceiling. The handler owns the lifecycle action; returning an error leaves
// the crossing unacknowledged so the next sample retries it.
type EgressAbuseHandler func(ctx context.Context, row InstanceStat, reason sched.EgressAbuseReason, observed, limit int64) error

// Poller is the periodic instance-stats worker. Mirrors
// pkg/sched.Heartbeat in shape: Tick does one full sweep; Run
// loops Tick on a fixed interval until ctx is done. Per-instance
// state lives in the Reader; the poller itself is stateless across
// ticks so process restart has no plumbing consequence.
type Poller struct {
	// rssHistory is each instance's recent resident memory for the ADR-909
	// charge; only the tick goroutine touches it.
	rssHistory *rssHistory
	// cpuHistory is each instance's recent CPU peaks for measured CPU
	// admission; only the tick goroutine touches it.
	cpuHistory *cpuHistory
	Interval   time.Duration
	Store      state.Store
	Dialer     Dialer
	TLS        *tls.Config
	Reader     *Reader
	Metrics    *wire.OpsMetrics
	Log        *slog.Logger
	Now        func() time.Time
	Freshness  time.Duration
	// Telemetry is the notification/stream-backed node observer cache. When
	// set, Tick only projects its local snapshot and never dials vmmd.
	Telemetry *sched.NodeTelemetryCache
	// NodeRegistry is the same notification-backed active-node snapshot used
	// by placement and heartbeat. Nil preserves the legacy store lookup.
	NodeRegistry *sched.NodeRegistry
	// OwnerNodeID scopes stream-backed telemetry to the instances this schedd
	// is authoritative for. Empty identifies a control-plane observer, which
	// must not report missing remote streams as owner failures.
	OwnerNodeID string
	// FleetStats enables the separate owner-scoped autoscaling view. Durable
	// rows are selected by app ownership (apps.node_id), then live stats are
	// fetched from the physical node through the cached VMM router. This is
	// intentionally separate from Telemetry: the local ReportCapacity stream
	// remains the authoritative source for metering and node diagnostics.
	FleetStats StatsRouter
	// Router serves the per-node sweep from cached vmmd clients when set.
	// Without it every tick dials each vmmd afresh: on the control-plane
	// schedd, which has no owner node and so no telemetry stream, that was a
	// new mTLS connection to every node five times a second, each logging
	// "unary gRPC call without deadline" (hunt #10, H10-84).
	Router StatsRouter
	// DiskPressureHandler turns a full guest writable filesystem into an
	// explicit lifecycle action. Nil keeps the poller observation-only.
	DiskPressureHandler DiskPressureHandler
	diskPressureMu      sync.Mutex
	diskPressureSeen    map[string]fcvm.DiskPressure
	// EgressAbuseHandler turns an egress abuse signal over its plan ceiling
	// into a lifecycle action. Nil keeps the poller observation-only.
	EgressAbuseHandler EgressAbuseHandler
	egressAbuseMu      sync.Mutex
	egressAbuseActed   map[string]struct{}
	// SandboxEgressAbuseHandler is EgressAbuseHandler for sandbox VMs, which
	// have no instances row (sandbox_egress.go).
	SandboxEgressAbuseHandler EgressAbuseHandler
	// SandboxEgressUsageHandler records sandbox VMs' transmitted bytes
	// (ADR-20261214155209 amendment 5); nil records nothing.
	SandboxEgressUsageHandler SandboxEgressUsageHandler
	sandboxEgressUsage        sandboxEgressUsageState
	// enforce runs enforcement actions off the tick (offloop.go); nil runs
	// them inline.
	enforce EnforcementDispatch
	// pauses feeds PauseLedger from a worker, in tick order (offloop.go).
	pauses pauseQueue
	// CPUSaturationHandler queues automatic CPU captures of instances held
	// at their CPU quota (ADR-1155). Nil keeps the poller observation-only.
	CPUSaturationHandler CPUSaturationHandler
	cpuSaturation        cpuEpisodes
	// CPUAbuseHandler acts on instances pinned at their CPU quota for
	// api.CPUAbuseSustainedAfter (ADR-20261112120603). Nil disables it.
	CPUAbuseHandler CPUAbuseHandler
	cpuAbuse        cpuEpisodes
	// PauseLedger records the quiet pauses each node reports for billing
	// (ADR-20261023171905). Nil leaves the ledger untouched.
	PauseLedger *PauseLedger
	// sidecarMBs caches each live deployment's sidecar RAM slice (nil means
	// no sidecars). A deployment's sidecars are written once at creation and
	// never updated, so an entry stays valid until the deployment leaves the
	// instance list, when it is dropped. Only Tick touches it.
	sidecarMBs map[string][]int
	// resident caches the node's resident instance list for the telemetry
	// path (ADR 20261102205122). Only Tick touches it.
	resident residentList
}

// residentListMaxAge bounds how long the telemetry path reuses its node's
// resident instance list. The list is reread sooner when the node's telemetry
// reports an instance the list does not hold, so a new VM is joined at once; a
// VM that left keeps its row for at most this long, and a missing sample
// already keeps an instance's recent charge (ADR 20261101091815).
const residentListMaxAge = time.Second

// residentList is the telemetry path's cached resident instance list: read
// at, the IDs it holds, and the IDs the node reported that it did not hold
// when it was read (a VM being destroyed, or one without a live row), which
// do not force another read before it ages out.
type residentList struct {
	at        time.Time
	instances []state.Instance
	ids       map[string]struct{}
	unlisted  map[string]struct{}
}

// residentInstances returns the node's resident instances and whether they
// were just read: the cached list while it is younger than residentListMaxAge
// and the node reports no instance it does not know, else a fresh read.
func (p *Poller) residentInstances(ctx context.Context, reader state.ResidentInstancesOnNodeReader, snapshot []sched.NodeTelemetryWithNode, now time.Time) ([]state.Instance, bool, error) {
	cached := p.resident
	if cached.ids != nil && !now.Before(cached.at) && now.Sub(cached.at) < residentListMaxAge && !cached.missing(snapshot, p.OwnerNodeID) {
		return append([]state.Instance(nil), cached.instances...), false, nil
	}
	instances, err := reader.ListResidentInstancesOnNode(ctx, p.OwnerNodeID)
	if err != nil {
		return nil, false, err
	}
	fresh := residentList{at: now, instances: instances, ids: make(map[string]struct{}, len(instances)), unlisted: map[string]struct{}{}}
	for _, in := range instances {
		fresh.ids[in.ID] = struct{}{}
	}
	for _, row := range snapshot {
		if id := row.Telemetry.InstanceID; row.NodeID == p.OwnerNodeID && id != "" {
			if _, ok := fresh.ids[id]; !ok {
				fresh.unlisted[id] = struct{}{}
			}
		}
	}
	p.resident = fresh
	return append([]state.Instance(nil), instances...), true, nil
}

// missing reports whether the node's telemetry holds an instance the list
// does not, beyond those it already lacked when read.
func (r residentList) missing(snapshot []sched.NodeTelemetryWithNode, nodeID string) bool {
	for _, row := range snapshot {
		id := row.Telemetry.InstanceID
		if row.NodeID != nodeID || id == "" {
			continue
		}
		if _, ok := r.ids[id]; ok {
			continue
		}
		if _, ok := r.unlisted[id]; !ok {
			return true
		}
	}
	return false
}

// WithTelemetry switches the poller to the persistent node telemetry stream.
// It takes effect only with WithOwnerNodeID: the stream exists only on the
// multi-node path.
func (p *Poller) WithTelemetry(cache *sched.NodeTelemetryCache) *Poller {
	if p != nil {
		p.Telemetry = cache
	}
	return p
}

// WithNodeRegistry removes the per-tick ActiveComputeNodes query from the
// production observer path.
func (p *Poller) WithNodeRegistry(reg *sched.NodeRegistry) *Poller {
	if p != nil {
		p.NodeRegistry = reg
	}
	return p
}

func (p *Poller) WithOwnerNodeID(nodeID string) *Poller {
	if p != nil {
		p.OwnerNodeID = nodeID
	}
	return p
}

// WithStatsRouter serves the per-node sweep from router's cached clients
// instead of a fresh Dialer connection per node and tick.
func (p *Poller) WithStatsRouter(router StatsRouter) *Poller {
	if p != nil {
		p.Router = router
	}
	return p
}

// WithFleetStats switches this poller to the app-owner view used by scaling
// policy consumers. A second local poller continues to project the host's
// ReportCapacity stream for metering, so enabling this mode cannot duplicate
// or reassign billing telemetry.
func (p *Poller) WithFleetStats(router StatsRouter, ownerNodeID string) *Poller {
	if p != nil {
		p.FleetStats = router
		p.OwnerNodeID = ownerNodeID
	}
	return p
}

// WithPauseLedger records every node report's quiet pauses in ledger
// (ADR-20261023171905).
func (p *Poller) WithPauseLedger(ledger *PauseLedger) *Poller {
	p.PauseLedger = ledger
	return p
}

// WithDiskPressureHandler enables full-disk enforcement. The callback is
// invoked outside the reader's snapshot publication path and is retried when
// it returns an error.
func (p *Poller) WithDiskPressureHandler(handler DiskPressureHandler) *Poller {
	if p != nil {
		p.DiskPressureHandler = handler
	}
	return p
}

// WithEgressAbuseHandler enables egress abuse enforcement (ADR-361
// decisions 6 and 9). Like the disk-pressure handler it runs outside
// snapshot publication and is retried when it returns an error.
func (p *Poller) WithEgressAbuseHandler(handler EgressAbuseHandler) *Poller {
	if p != nil {
		p.EgressAbuseHandler = handler
	}
	return p
}

// NewPoller builds a Poller with sensible defaults applied to
// zero-valued fields. Callers should set Store / Dialer / Reader
// / Metrics; the rest have safe defaults (200 ms interval, real
// time.Now, real slog default logger).
func NewPoller(store state.Store, dialer Dialer, tlsCfg *tls.Config, reader *Reader, metrics *wire.OpsMetrics, log *slog.Logger) *Poller {
	if log == nil {
		log = slog.Default()
	}
	return &Poller{
		Interval:  DefaultStatsInterval,
		Store:     store,
		Dialer:    dialer,
		TLS:       tlsCfg,
		Reader:    reader,
		Metrics:   metrics,
		Log:       log,
		Now:       time.Now,
		Freshness: DefaultFreshness,
	}
}

// TickInterval returns the poller's interval. pkg/sched.Loop's
// WithInstanceStats option needs this to size its ticker.
func (p *Poller) TickInterval() time.Duration {
	if p.Interval <= 0 {
		return DefaultStatsInterval
	}
	return p.Interval
}

// Run blocks until ctx is done, ticking on the configured
// interval. The first Tick is invoked before the ticker fires so
// the first sample lands at t=0 (time.NewTicker does not fire
// immediately; this is a documented correction to the heartbeat
// loop's "first sample at t=Interval" behaviour, see issue #120).
func (p *Poller) Run(ctx context.Context) error {
	if err := p.Tick(ctx); err != nil && !errors.Is(err, context.Canceled) {
		// First-tick failure is logged but does not abort the
		// loop — partial sweeps are still useful, and the next
		// tick has a fresh chance.
		p.Log.Warn("instance stats first tick failed", "err", err)
	}
	t := time.NewTicker(p.TickInterval())
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			if err := p.Tick(ctx); err != nil && !errors.Is(err, context.Canceled) {
				p.Log.Warn("instance stats tick failed", "err", err)
			}
		}
	}
}

// Tick performs one full sweep: list the active-node snapshot, list live
// instances, and project either the local persistent telemetry cache, the
// owner-scoped cached-router view, or the legacy fresh-dial path into
// InstanceStat rows. Per-node failures remain partial and non-fatal.
func (p *Poller) Tick(ctx context.Context) error {
	started := p.now()
	var nodes []state.ComputeNode
	if p.NodeRegistry != nil {
		nodes = p.NodeRegistry.Snapshot()
	} else {
		var err error
		nodes, err = p.Store.ActiveComputeNodes(ctx)
		if err != nil {
			return err
		}
	}
	var instances []state.Instance
	var err error
	// listFresh is false when the telemetry path reused its cached list; the
	// missing-telemetry count is then skipped, since a VM that left within
	// the list's age has no sample by design.
	listFresh := true
	var telemetrySnapshot []sched.NodeTelemetryWithNode
	if p.FleetStats != nil && p.OwnerNodeID != "" {
		// The owner listing follows app ownership, not physical placement:
		// an owner's app may have instances on any active node. Only live
		// instances have stats, so terminal history stays in Postgres.
		instances, err = p.Store.ListLiveInstancesByNodeID(ctx, p.OwnerNodeID)
	} else if onNode, ok := p.Store.(state.ResidentInstancesOnNodeReader); ok && p.Telemetry != nil && p.OwnerNodeID != "" {
		// The local stream covers only this node: read its resident
		// instances, not the fleet's (ADR 20261102072403), and at most once a
		// second unless the stream reports a new one (ADR 20261102205122).
		telemetrySnapshot = p.Telemetry.Snapshot(started)
		instances, listFresh, err = p.residentInstances(ctx, onNode, telemetrySnapshot, started)
	} else {
		instances, err = p.Store.ListAllInstances(ctx)
	}
	if err != nil {
		return err
	}
	if p.FleetStats == nil && p.Telemetry != nil && p.OwnerNodeID != "" {
		local := instances[:0]
		for _, instance := range instances {
			if instance.NodeID == p.OwnerNodeID {
				local = append(local, instance)
			}
		}
		instances = local
	}
	// Group instances by node for the join.
	byNode := make(map[string][]state.Instance, len(nodes))
	for _, in := range instances {
		if in.NodeID == "" {
			continue
		}
		byNode[in.NodeID] = append(byNode[in.NodeID], in)
	}
	sidecarByDeploy := p.deploymentSidecarMBs(ctx, instances)
	if p.FleetStats != nil {
		rows, rolled, bridgeMB, vms := p.tickFleet(ctx, nodes, byNode, sidecarByDeploy)
		p.Reader.Replace(rows)
		p.publishMemoryShadowWithBridges(instances, rows, bridgeMB, started)
		p.publishVMMemory(vms, started)
		p.publishQuietPaused(rows, started)
		p.publishMeasuredCPU(rows, started)
		p.observePauses(ctx, rows, p.now())
		if p.Metrics != nil {
			p.Metrics.ReplaceInstanceStats(rolled, p.now().Sub(started))
		}
		return nil
	}
	// Production uses the persistent vmmd→schedd capacity stream. The stream
	// updates one complete batch per node; this local projection can continue at
	// the existing 200 ms cadence without opening any per-node connections.
	// vmmd publishes that stream only when it has a node name, so a single-box
	// schedd (no owner node) reads vmmd Stats directly. Projecting its empty
	// cache would hide every in-flight request from the idle reaper.
	if p.Telemetry != nil && p.OwnerNodeID != "" {
		if telemetrySnapshot == nil {
			telemetrySnapshot = p.Telemetry.Snapshot(p.now())
		}
		rows, rolled := p.decodeTelemetrySnapshot(telemetrySnapshot, instances, sidecarByDeploy)
		if p.Metrics != nil && listFresh && len(rows) < len(instances) {
			for nodeID := range telemetryMissingNodes(instances, rows) {
				p.Metrics.InstanceStatsPartialError(nodeID)
			}
		}
		p.Reader.Replace(rows)
		p.publishMemoryShadowWithBridges(instances, rows, p.Telemetry.InstanceBridgeMB(p.now()), started)
		p.publishVMMemory(vmSamplesFromTelemetry(telemetrySnapshot), started)
		p.publishQuietPaused(rows, started)
		p.publishMeasuredCPU(rows, started)
		p.publishCPUPressure(p.Telemetry.CPUPressure(p.now()), started)
		p.observePauses(ctx, rows, p.now())
		p.enforceDiskPressure(ctx, rows)
		p.enforceEgressAbuse(ctx, rows)
		p.enforceSandboxEgressAbuse(ctx, sandboxEgressRowsFromTelemetry(telemetrySnapshot))
		p.recordSandboxEgressUsage(ctx, sandboxEgressUsageFromTelemetry(telemetrySnapshot), p.now())
		p.watchCPUSaturation(ctx, rows)
		p.watchCPUAbuse(ctx, rows)
		if p.Metrics != nil {
			p.Metrics.ReplaceInstanceStats(rolled, p.now().Sub(started))
		}
		return nil
	}
	rows := make([]InstanceStat, 0, len(instances))
	rolled := make([]wire.InstanceStatRow, 0, len(instances))
	bridgeMB := make(map[string]int)
	pressure := make(map[string]sched.NodeCPUPressure)
	var vms []vmSample
	var sandboxRows []InstanceStat
	var sandboxUsage []SandboxEgressUsage
	for _, node := range nodes {
		nodeRows, nodeRolled, snap := p.tickNode(ctx, node, byNode[node.ID], sidecarByDeploy)
		rows = append(rows, nodeRows...)
		rolled = append(rolled, nodeRolled...)
		if nodeBridge := snapshotBridgeMB(snap); nodeBridge > 0 {
			bridgeMB[node.ID] = nodeBridge
		}
		snapshotCPUPressure(pressure, node.ID, snap)
		vms = append(vms, vmSamplesFromStats(node.ID, snap)...)
		sandboxRows = append(sandboxRows, sandboxEgressRowsFromStats(node.ID, snap)...)
		sandboxUsage = append(sandboxUsage, sandboxEgressUsageFromStats(node.ID, snap)...)
	}
	// Replace is atomic; readers see either the previous snapshot
	// or the next, never a torn mix.
	p.Reader.Replace(rows)
	p.publishMemoryShadowWithBridges(instances, rows, bridgeMB, started)
	p.publishVMMemory(vms, started)
	p.publishQuietPaused(rows, started)
	p.publishMeasuredCPU(rows, started)
	p.publishCPUPressure(pressure, started)
	p.observePauses(ctx, rows, p.now())
	p.enforceDiskPressure(ctx, rows)
	p.enforceEgressAbuse(ctx, rows)
	p.enforceSandboxEgressAbuse(ctx, sandboxRows)
	p.recordSandboxEgressUsage(ctx, sandboxUsage, p.now())
	p.watchCPUSaturation(ctx, rows)
	p.watchCPUAbuse(ctx, rows)
	// Metrics rollup: max CPU / sum RSS / sum inflight per
	// (app, node). The wire side collapses NaN for absent
	// values; instancestats passes NaN through so the rollup
	// excludes them.
	if p.Metrics != nil {
		p.Metrics.ReplaceInstanceStats(rolled, p.now().Sub(started))
	}
	return nil
}

// enforceDiskPressure emits one action per transition into Full. It keeps the
// state in the poller rather than durable instance rows because pressure is a
// live guest signal and must be re-evaluated after a schedd restart.
func (p *Poller) enforceDiskPressure(ctx context.Context, rows []InstanceStat) {
	if p == nil || p.DiskPressureHandler == nil {
		return
	}
	p.diskPressureMu.Lock()
	if p.diskPressureSeen == nil {
		p.diskPressureSeen = make(map[string]fcvm.DiskPressure, len(rows))
	}
	seen := make(map[string]struct{}, len(rows))
	actions := make([]InstanceStat, 0)
	for _, row := range rows {
		if !row.DiskValid || row.InstanceID == "" {
			continue
		}
		pressure := row.DiskPressure
		if pressure == fcvm.DiskPressureUnknown {
			pressure = fcvm.ClassifyDiskPressure(row.DiskUsedBytes, row.DiskCapacityBytes)
		}
		seen[row.InstanceID] = struct{}{}
		previous := p.diskPressureSeen[row.InstanceID]
		if pressure != fcvm.DiskPressureFull || previous == fcvm.DiskPressureFull {
			p.diskPressureSeen[row.InstanceID] = pressure
			continue
		}
		actions = append(actions, row)
	}
	for instanceID := range p.diskPressureSeen {
		if _, ok := seen[instanceID]; !ok {
			delete(p.diskPressureSeen, instanceID)
		}
	}
	p.diskPressureMu.Unlock()
	for _, row := range actions {
		p.runEnforcement("disk/"+row.InstanceID, func() {
			if err := p.DiskPressureHandler(ctx, row, fcvm.DiskPressureFull); err != nil {
				if p.Log != nil {
					p.Log.Warn("instance stats: disk pressure handler failed", "instance_id", row.InstanceID, "pressure", fcvm.DiskPressureFull.String(), "err", err)
				}
				return
			}
			p.diskPressureMu.Lock()
			if p.diskPressureSeen != nil {
				p.diskPressureSeen[row.InstanceID] = fcvm.DiskPressureFull
			}
			p.diskPressureMu.Unlock()
		})
	}
}

// EgressAbuseExceeded reports the first ADR-361 egress abuse signal that has
// reached its plan ceiling, with its observed value and ceiling. A signal
// without a ceiling never trips.
func EgressAbuseExceeded(row InstanceStat) (reason sched.EgressAbuseReason, observed, limit int64, exceeded bool) {
	if row.EgressFanoutValid && row.EgressNewDstLimitPerMin > 0 && row.EgressNewDstPerMin >= row.EgressNewDstLimitPerMin {
		return sched.EgressAbuseFanout, row.EgressNewDstPerMin, row.EgressNewDstLimitPerMin, true
	}
	if row.EgressFloodValid && row.EgressFloodDropsLimitPerMin > 0 && row.EgressFloodDropsPerMin >= row.EgressFloodDropsLimitPerMin {
		return sched.EgressAbuseFlood, row.EgressFloodDropsPerMin, row.EgressFloodDropsLimitPerMin, true
	}
	return "", 0, 0, false
}

// enforceEgressAbuse calls EgressAbuseHandler once per instance that crosses
// an egress abuse ceiling. An instance is re-armed when every signal drops
// back under its ceiling or it leaves the snapshot.
func (p *Poller) enforceEgressAbuse(ctx context.Context, rows []InstanceStat) {
	if p == nil || p.EgressAbuseHandler == nil {
		return
	}
	type action struct {
		row             InstanceStat
		reason          sched.EgressAbuseReason
		observed, limit int64
	}
	p.egressAbuseMu.Lock()
	if p.egressAbuseActed == nil {
		p.egressAbuseActed = make(map[string]struct{})
	}
	seen := make(map[string]struct{}, len(rows))
	var actions []action
	for _, row := range rows {
		if row.InstanceID == "" {
			continue
		}
		seen[row.InstanceID] = struct{}{}
		_, acted := p.egressAbuseActed[row.InstanceID]
		reason, observed, limit, exceeded := EgressAbuseExceeded(row)
		switch {
		case !exceeded:
			if row.EgressFanoutValid || row.EgressFloodValid {
				delete(p.egressAbuseActed, row.InstanceID)
			}
		case !acted:
			actions = append(actions, action{row: row, reason: reason, observed: observed, limit: limit})
		}
	}
	for instanceID := range p.egressAbuseActed {
		if _, ok := seen[instanceID]; !ok {
			delete(p.egressAbuseActed, instanceID)
		}
	}
	p.egressAbuseMu.Unlock()
	for _, a := range actions {
		p.runEnforcement("egress/"+a.row.InstanceID, func() {
			if err := p.EgressAbuseHandler(ctx, a.row, a.reason, a.observed, a.limit); err != nil {
				if p.Log != nil {
					p.Log.Warn("instance stats: egress abuse handler failed", "instance_id", a.row.InstanceID, "app_id", a.row.AppID,
						"reason", a.reason, "observed", a.observed, "limit", a.limit, "err", err)
				}
				return
			}
			p.egressAbuseMu.Lock()
			if p.egressAbuseActed != nil {
				p.egressAbuseActed[a.row.InstanceID] = struct{}{}
			}
			p.egressAbuseMu.Unlock()
		})
	}
}

// decodeTelemetrySnapshot joins a persistent node batch with durable instance
// state. App/deployment ownership remains sourced from schedd's store, while
// all vmmd measurements arrive together over ReportCapacity.
func (p *Poller) decodeTelemetrySnapshot(
	snapshot []sched.NodeTelemetryWithNode,
	instances []state.Instance,
	sidecarByDeploy map[string][]int,
) ([]InstanceStat, []wire.InstanceStatRow) {
	byID := make(map[string]state.Instance, len(instances))
	for _, instance := range instances {
		byID[instance.ID] = instance
	}
	rows := make([]InstanceStat, 0, len(snapshot))
	rolled := make([]wire.InstanceStatRow, 0, len(snapshot))
	for _, cached := range snapshot {
		in := cached.Telemetry
		if in.InstanceID == "" {
			continue
		}
		durable, ok := byID[in.InstanceID]
		if !ok {
			continue
		}
		row := InstanceStat{
			InstanceID:       in.InstanceID,
			NodeID:           cached.NodeID,
			AppID:            durable.AppID,
			InflightRequests: in.InflightRequests,
			QuietPaused:      in.QuietPaused,
			IdleLadderLevel:  in.IdleLadderLevel,
			Frozen:           in.Frozen,
			QuietPause:       in.QuietPause,
			CPU:              Unknown,
			RSS:              Unknown,
			// Preserve the vmmd report timestamp. Using the local
			// projection time here would make a stalled telemetry
			// stream look fresh to the autoscaler.
			SampledAt:  cached.SampledAt,
			SidecarMBs: sidecarByDeploy[durable.DeploymentID],
		}
		wireRow := wire.InstanceStatRow{
			AppID:            durable.AppID,
			NodeID:           cached.NodeID,
			InflightRequests: in.InflightRequests,
			CPUPct:           math.NaN(),
			RSSMB:            math.NaN(),
			CPUSeconds:       math.NaN(),
			ThrottledUsec:    math.NaN(),
		}
		if in.RequestCountTotal != nil && *in.RequestCountTotal >= 0 {
			row.RequestCountTotal = uint64(*in.RequestCountTotal)
			row.RequestCountValid = true
		}
		if in.CPUPct != nil {
			row.CPUPct = *in.CPUPct
			row.CPU = Valid
			wireRow.CPUPct = *in.CPUPct
		}
		if in.CPUSeconds != nil {
			row.CPUUsageUsec = uint64(*in.CPUSeconds * 1e6)
			row.CPUHour = *in.CPUSeconds / 3600.0
			wireRow.CPUSeconds = *in.CPUSeconds
		}
		if in.CPUThrottledSeconds != nil {
			wireRow.ThrottledUsec = *in.CPUThrottledSeconds * 1e6
		}
		if in.NetTxBytes != nil {
			row.TXBytes = uint64(*in.NetTxBytes)
			row.TX = Valid
		}
		if in.NetRxBytes != nil {
			row.RXBytes = uint64(*in.NetRxBytes)
			row.RX = Valid
		}
		if in.InternalTxBytes != nil && *in.InternalTxBytes >= 0 {
			row.InternalTXBytes = uint64(*in.InternalTxBytes)
			row.InternalTXValid = true
		}
		if in.DiskUsedBytes != nil && in.DiskCapacityBytes != nil &&
			*in.DiskUsedBytes >= 0 && *in.DiskCapacityBytes > 0 &&
			*in.DiskUsedBytes <= *in.DiskCapacityBytes {
			row.DiskUsedBytes = *in.DiskUsedBytes
			row.DiskCapacityBytes = *in.DiskCapacityBytes
			row.DiskValid = true
			row.DiskPressure = fcvm.ClassifyDiskPressure(row.DiskUsedBytes, row.DiskCapacityBytes)
		}
		if in.EgressNewDestinationsPerMin != nil && *in.EgressNewDestinationsPerMin >= 0 {
			row.EgressNewDstPerMin = *in.EgressNewDestinationsPerMin
			row.EgressNewDstLimitPerMin = in.EgressNewDestinationsLimitPerMin
			row.EgressFanoutValid = true
		}
		if in.EgressFloodDropsPerMin != nil && *in.EgressFloodDropsPerMin >= 0 {
			row.EgressFloodDropsPerMin = *in.EgressFloodDropsPerMin
			row.EgressFloodDropsLimitPerMin = in.EgressFloodDropsLimitPerMin
			row.EgressFloodValid = true
		}
		if in.ResidentBytes != nil {
			mib := float64(*in.ResidentBytes) / float64(1024*1024)
			row.RSSMB = mib
			row.RSS = Valid
			wireRow.RSSMB = mib
		}
		if !in.LastRequestAt.IsZero() {
			row.LastRequestAt = in.LastRequestAt
		} else {
			row.LastRequestAt = durable.LastRequestAt
		}
		rows = append(rows, row)
		rolled = append(rolled, wireRow)
	}
	return rows, rolled
}

// tickNode reads one node's Stats, through Router's cached client when
// set and otherwise over a fresh Dialer connection, and decodes the
// result into InstanceStat rows + wire rollup rows, returning the snapshot
// for its node-level readings. On failure it logs, increments the per-node
// error counter, and returns empty slices and a nil snapshot — the caller
// continues to the next node.
func (p *Poller) tickNode(ctx context.Context, node state.ComputeNode, siblings []state.Instance, sidecarByDeploy map[string][]int) ([]InstanceStat, []wire.InstanceStatRow, *sched.StatsSnapshot) {
	if p.Router == nil && p.Dialer == nil {
		return nil, nil, nil
	}
	callCtx, cancel := context.WithTimeout(ctx, statsCallTimeout)
	defer cancel()
	var snap *sched.StatsSnapshot
	var err error
	if p.Router != nil {
		snap, err = p.Router.Stats(callCtx, node.ID)
	} else {
		var vmm sched.VMM
		vmm, err = p.Dialer.Dial(callCtx, node.TargetURL, wire.ExpectPeerCN(p.TLS, node.Name))
		if err != nil {
			p.Log.Warn("instance stats dial failed", "node_id", node.ID, "err", err)
			if p.Metrics != nil {
				p.Metrics.InstanceStatsPartialError(node.ID)
			}
			return nil, nil, nil
		}
		defer func() { _ = vmm.Close() }()
		snap, err = vmm.Stats(callCtx)
	}
	if err != nil {
		p.Log.Warn("instance stats vmm.Stats failed", "node_id", node.ID, "err", err)
		if p.Metrics != nil {
			p.Metrics.InstanceStatsPartialError(node.ID)
		}
		return nil, nil, nil
	}
	rows, rolled := p.decodeStatsSnapshot(node, siblings, snap, sidecarByDeploy)
	return rows, rolled, snap
}

// snapshotBridgeMB is the node's instance bridge memory a Stats snapshot
// reports, in MiB.
func snapshotBridgeMB(snap *sched.StatsSnapshot) int {
	if snap == nil || snap.InstanceBridgeResidentBytes == nil {
		return 0
	}
	return sched.BytesToMiBCeil(*snap.InstanceBridgeResidentBytes)
}

// telemetryMissingNodes names the nodes whose stream left out a live instance.
// A waking or cold-booting row has no VM in vmmd's stats yet, so it is not
// missing: a worker's ~10 s cold boot alone counted ~50 partial errors a
// minute and took FaasScheddInstanceStatsPartialErrors to pending
// (production-us hunt #10, H10-138).
func telemetryMissingNodes(instances []state.Instance, rows []InstanceStat) map[string]struct{} {
	reported := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		reported[row.InstanceID] = struct{}{}
	}
	missing := make(map[string]struct{})
	for _, instance := range instances {
		switch state.State(instance.State) {
		case state.StateWaking, state.StateColdBooting:
			continue
		}
		if _, ok := reported[instance.ID]; !ok && instance.NodeID != "" {
			missing[instance.NodeID] = struct{}{}
		}
	}
	return missing
}

// deploymentSidecarMBs returns the sidecar RAM slice for every deployment in
// instances (issue #463 / ADR-070 / PR-C), reading Postgres only for a
// deployment this poller has not seen. Tick runs every 200 ms; re-reading
// each deployment on every tick was schedd's most frequent idle query on
// production-us (≥10/s). A failed lookup leaves the deployment absent, so
// admission falls back to the no-sidecar form and the next tick retries.
// Deployments that left the instance list are evicted.
func (p *Poller) deploymentSidecarMBs(ctx context.Context, instances []state.Instance) map[string][]int {
	out := make(map[string][]int)
	for _, in := range instances {
		if in.DeploymentID == "" {
			continue
		}
		if _, seen := out[in.DeploymentID]; seen {
			continue
		}
		if mbs, cached := p.sidecarMBs[in.DeploymentID]; cached {
			out[in.DeploymentID] = mbs
			continue
		}
		mbs, err := p.Store.DeploymentSidecarRAMs(ctx, in.DeploymentID)
		if err != nil {
			p.Log.Warn("instance stats: deployment sidecar RAM lookup failed",
				"deployment_id", in.DeploymentID, "err", err)
			continue
		}
		out[in.DeploymentID] = mbs
	}
	p.sidecarMBs = out
	return out
}

// tickFleet reads the physical nodes that currently host instances belonging
// to this app owner. Calls fan out concurrently and use VMMRouter's cached
// transports, so one slow node cannot serialize the owner's complete signal
// view or create a new mTLS connection on every autoscaling tick.
func (p *Poller) tickFleet(
	ctx context.Context,
	nodes []state.ComputeNode,
	byNode map[string][]state.Instance,
	sidecarByDeploy map[string][]int,
) ([]InstanceStat, []wire.InstanceStatRow, map[string]int, []vmSample) {
	type result struct {
		node     string
		rows     []InstanceStat
		rolled   []wire.InstanceStatRow
		bridgeMB int
		vms      []vmSample
	}
	wanted := 0
	for _, node := range nodes {
		if len(byNode[node.ID]) > 0 {
			wanted++
		}
	}
	if wanted == 0 {
		return nil, nil, nil, nil
	}

	results := make(chan result, wanted)
	var wg sync.WaitGroup
	for _, node := range nodes {
		siblings := byNode[node.ID]
		if len(siblings) == 0 {
			continue
		}
		node := node
		wg.Add(1)
		go func() {
			defer wg.Done()
			callCtx, cancel := context.WithTimeout(ctx, statsCallTimeout)
			defer cancel()
			snap, err := p.FleetStats.Stats(callCtx, node.ID)
			if err != nil {
				p.Log.Warn("instance stats fleet read failed", "node_id", node.ID, "err", err)
				if p.Metrics != nil {
					p.Metrics.InstanceStatsPartialError(node.ID)
				}
				results <- result{}
				return
			}
			rows, rolled := p.decodeStatsSnapshot(node, siblings, snap, sidecarByDeploy)
			results <- result{node: node.ID, rows: rows, rolled: rolled, bridgeMB: snapshotBridgeMB(snap),
				vms: vmSamplesFromStats(node.ID, snap)}
		}()
	}
	wg.Wait()
	close(results)

	var rows []InstanceStat
	var rolled []wire.InstanceStatRow
	var vms []vmSample
	bridgeMB := make(map[string]int)
	for got := range results {
		rows = append(rows, got.rows...)
		rolled = append(rolled, got.rolled...)
		vms = append(vms, got.vms...)
		if got.bridgeMB > 0 {
			bridgeMB[got.node] = got.bridgeMB
		}
	}
	return rows, rolled, bridgeMB, vms
}

func (p *Poller) decodeStatsSnapshot(
	node state.ComputeNode,
	siblings []state.Instance,
	snap *sched.StatsSnapshot,
	sidecarByDeploy map[string][]int,
) ([]InstanceStat, []wire.InstanceStatRow) {
	if snap == nil {
		return nil, nil
	}
	// Index durable sibling state by instance id for the join.
	// The poller uses state.Instance.LastRequestAt as the
	// fallback for LastRequestAt when the wire is zero or absent.
	sibByID := make(map[string]state.Instance, len(siblings))
	for _, in := range siblings {
		sibByID[in.ID] = in
	}
	now := p.now()
	rows := make([]InstanceStat, 0, len(snap.Instances))
	rolled := make([]wire.InstanceStatRow, 0, len(snap.Instances))
	for _, in := range snap.Instances {
		if in.InstanceID == "" {
			continue
		}
		durable, ok := sibByID[in.InstanceID]
		if !ok {
			// Wire reported an instance we have no
			// state for (e.g. concurrent destroy). Skip
			// rather than publish a row with empty
			// AppID — that would silently land in the
			// rollup with the wrong (app, node) tuple.
			continue
		}
		row := InstanceStat{
			InstanceID:       in.InstanceID,
			NodeID:           node.ID,
			AppID:            durable.AppID,
			InflightRequests: in.InflightRequests,
			QuietPaused:      in.QuietPaused,
			IdleLadderLevel:  in.IdleLadderLevel,
			Frozen:           in.Frozen,
			QuietPause:       in.QuietPause,
			CPU:              Unknown,
			RSS:              Unknown,
			SampledAt:        now,
			// Issue #463 / ADR-070 / PR-C: sidecar RAM slice
			// from the pre-loaded cache. Nil when the
			// deployment row has no sidecars or the lookup
			// failed — both collapse to the legacy no-sidecar
			// admission form on the meterd side.
			SidecarMBs: sidecarByDeploy[durable.DeploymentID],
		}
		if in.RequestCountTotal != nil && *in.RequestCountTotal >= 0 {
			row.RequestCountTotal = uint64(*in.RequestCountTotal)
			row.RequestCountValid = true
		}
		wireRow := wire.InstanceStatRow{
			AppID:            durable.AppID,
			NodeID:           node.ID,
			InflightRequests: in.InflightRequests,
			CPUPct:           math.NaN(),
			RSSMB:            math.NaN(),
			CPUSeconds:       math.NaN(),
			ThrottledUsec:    math.NaN(),
		}
		// CPU: the wire is a CPUPct *float64. PR-A treats
		// nil as the "absent this tick" sentinel — the
		// poller stamps Unknown and the wire rollup excludes
		// the row. There is no previous-sample baseline in
		// PR-A; cumulative-counter regression detection
		// (usage_usec going backwards) lives in PR-B's
		// Stats handler (it can correlate with a firecracker
		// rebuild on the vmmd side). PR-A's own contract is
		// narrower: nil → Unknown, non-nil → Valid.
		if in.CPUPct != nil {
			// The wire is DoubleValue: the wrapper is
			// nil when absent, populated when present.
			// vmmd emits CPUPct as a *float64 read by the
			// Stats handler from cgroupstats.Sample
			// (PR-A wire) or a future client-side rate
			// (post-#170 followup). Today the schedd
			// side receives CPUPct=nil because vmmd does
			// not populate it yet. We respect the
			// contract: nil → Unknown, non-nil → Valid.
			wireRow.CPUPct = *in.CPUPct
			row.CPUPct = *in.CPUPct
			row.CPU = Valid
		}
		// CPUSeconds (issue #279 / PR-B): cumulative
		// CPU-seconds from vmmd's cpustats cache. nil
		// means no baseline yet; we leave the wire field
		// as NaN so the rollup's regression-handling
		// branch does not see a bogus reading. Otherwise
		// we propagate the value verbatim: vmmd owns the
		// regression detection and resets the cache
		// baseline on cgroup recreation, so the wire is
		// always a valid cumulative value.
		if in.CPUSeconds != nil {
			wireRow.CPUSeconds = *in.CPUSeconds
			row.CPUUsageUsec = uint64(*in.CPUSeconds * 1e6)
			row.CPUHour = *in.CPUSeconds / 3600.0
		}
		// CpuThrottledSeconds (issue #301 / ADR-043): cumulative
		// CPU-throttled-seconds from vmmd's cpustats cache. nil
		// means no baseline yet — the poller leaves ThrottledUsec
		// at NaN so the rollup's regression-handling branch
		// excludes the row (matches the CPUSeconds contract).
		// Wire unit is seconds; the rollup converts to seconds
		// (× 1e6 → usec) for the cpuThrottleLastSeen baseline
		// comparison. Without this decode, the per-(account_id,
		// app_id) vmmd_cpu_throttle_seconds_total counter is
		// never fed (PR #390 review finding #2, ship-blocker).
		if in.CpuThrottledSeconds != nil {
			wireRow.ThrottledUsec = *in.CpuThrottledSeconds * 1e6
		}
		// NetTxBytes (ADR-046, step 7): per-tick byte delta
		// on root-side vethHost.rx_bytes from vmmd's
		// netstats cache. Wrapper so "absent" means "first
		// sample after cache reset OR cgroup regression
		// (veth recreation detected by netstats.Cache)" —
		// distinct from a real 0-byte delta. The poller
		// stamps TX=Unknown on absent; only meterd's
		// SampleAndRoll consumes this row (pkg/meter/
		// sampler.go, PR-2 fold-in). Future readers (the
		// reaper, the dashboard) can ignore it.
		//
		// The unsigned→signed cast on the wire cannot
		// produce a negative value: cmd/vmmd/network_poller.go
		// clamps `rx > math.MaxInt64` to math.MaxInt64 before
		// passing the reading into the cache. So `*in.NetTxBytes
		// < 0` is unreachable — the vmmd stream can only emit
		// nil (absent) or a non-negative int64. Treat any
		// absent wrapper as Unknown; present as Valid.
		if in.NetTxBytes != nil {
			row.TXBytes = uint64(*in.NetTxBytes)
			row.TX = Valid
		}
		// NetRxBytes (ADR-048): per-tick byte delta on
		// root-side vethHost.tx_bytes — mirror of NetTxBytes
		// on the ingress direction (root → guest). Same
		// unsigned→signed + nil-wrapper contract as egress:
		// vmmd clamps tx_bytes to math.MaxInt64 before
		// shipping, so the wrapper is only nil when the
		// netstats cache has regressed / never observed /
		// missed — the poller stamps RX=Unknown and the
		// meterd sampler (when wired) skips the row. The
		// wire field awaits `make proto` regen (PR-A commit
		// #2 follow-up); today NetRxBytes is always nil on
		// the typed wire mirror, RX stays Unknown, and the
		// sampler writes 0 to usage_minutes.net_rx_bytes
		// (safe under additive-merge).
		if in.NetRxBytes != nil {
			row.RXBytes = uint64(*in.NetRxBytes)
			row.RX = Valid
		}
		if in.InternalTxBytes != nil && *in.InternalTxBytes >= 0 {
			row.InternalTXBytes = uint64(*in.InternalTxBytes)
			row.InternalTXValid = true
		}
		if in.DiskUsedBytes != nil && in.DiskCapacityBytes != nil &&
			*in.DiskUsedBytes >= 0 && *in.DiskCapacityBytes > 0 &&
			*in.DiskUsedBytes <= *in.DiskCapacityBytes {
			row.DiskUsedBytes = *in.DiskUsedBytes
			row.DiskCapacityBytes = *in.DiskCapacityBytes
			row.DiskValid = true
			row.DiskPressure = fcvm.ClassifyDiskPressure(row.DiskUsedBytes, row.DiskCapacityBytes)
		}
		if in.EgressNewDestinationsPerMin != nil && *in.EgressNewDestinationsPerMin >= 0 {
			row.EgressNewDstPerMin = *in.EgressNewDestinationsPerMin
			row.EgressNewDstLimitPerMin = in.EgressNewDestinationsLimitPerMin
			row.EgressFanoutValid = true
		}
		if in.EgressFloodDropsPerMin != nil && *in.EgressFloodDropsPerMin >= 0 {
			row.EgressFloodDropsPerMin = *in.EgressFloodDropsPerMin
			row.EgressFloodDropsLimitPerMin = in.EgressFloodDropsLimitPerMin
			row.EgressFloodValid = true
		}
		// RSS: wire sends *int64. nil → Unknown; non-nil →
		// convert bytes → MiB.
		if in.ResidentBytes != nil {
			mib := float64(*in.ResidentBytes) / float64(1024*1024)
			wireRow.RSSMB = mib
			row.RSSMB = mib
			row.RSS = Valid
		}
		// LastRequestAt: prefer wire (PR-B will populate
		// from ActivityTracker); fall back to durable
		// state.Instance.LastRequestAt when the wire is
		// zero.
		switch {
		case !in.LastRequestAt.IsZero():
			row.LastRequestAt = in.LastRequestAt
		case !durable.LastRequestAt.IsZero():
			row.LastRequestAt = durable.LastRequestAt
		}
		rows = append(rows, row)
		rolled = append(rolled, wireRow)
	}
	return rows, rolled
}

// now returns the poller's wall clock. Defaults to time.Now so
// tests can inject a fake clock via Poller.Now.
func (p *Poller) now() time.Time {
	if p.Now == nil {
		return time.Now()
	}
	return p.Now()
}
