package instancestats

import (
	"context"

	"github.com/onebox-faas/faas/pkg/sched"
)

// ADR-20261112121456 amendment 2: vmmd reports every VM's ADR-361 egress
// signals, but the app rows of a tick are joined with instances rows, which
// sandbox VMs do not have. These rows carry the sandbox VMs' signals alone.

// WithSandboxEgressAbuseHandler enables egress abuse enforcement for sandbox
// VMs. handler gets a row with the VM's instance, node and egress signals. It
// is called on every tick that finds the VM over a ceiling, so it must ignore
// a signal it already acted on; StopSandboxForEgressAbuse does.
func (p *Poller) WithSandboxEgressAbuseHandler(handler EgressAbuseHandler) *Poller {
	if p != nil {
		p.SandboxEgressAbuseHandler = handler
	}
	return p
}

func sandboxEgressRow(nodeID, instanceID string, newDst *int64, newDstLimit int64, flood *int64, floodLimit int64) (InstanceStat, bool) {
	if _, ok := sched.SandboxIDOfInstance(instanceID); !ok {
		return InstanceStat{}, false
	}
	row := InstanceStat{InstanceID: instanceID, NodeID: nodeID}
	if newDst != nil && *newDst >= 0 {
		row.EgressNewDstPerMin, row.EgressNewDstLimitPerMin, row.EgressFanoutValid = *newDst, newDstLimit, true
	}
	if flood != nil && *flood >= 0 {
		row.EgressFloodDropsPerMin, row.EgressFloodDropsLimitPerMin, row.EgressFloodValid = *flood, floodLimit, true
	}
	return row, true
}

func sandboxEgressRowsFromTelemetry(snapshot []sched.NodeTelemetryWithNode) []InstanceStat {
	var rows []InstanceStat
	for _, cached := range snapshot {
		in := cached.Telemetry
		if row, ok := sandboxEgressRow(cached.NodeID, in.InstanceID, in.EgressNewDestinationsPerMin, in.EgressNewDestinationsLimitPerMin,
			in.EgressFloodDropsPerMin, in.EgressFloodDropsLimitPerMin); ok {
			rows = append(rows, row)
		}
	}
	return rows
}

func sandboxEgressRowsFromStats(nodeID string, snap *sched.StatsSnapshot) []InstanceStat {
	if snap == nil {
		return nil
	}
	var rows []InstanceStat
	for _, in := range snap.Instances {
		if row, ok := sandboxEgressRow(nodeID, in.InstanceID, in.EgressNewDestinationsPerMin, in.EgressNewDestinationsLimitPerMin,
			in.EgressFloodDropsPerMin, in.EgressFloodDropsLimitPerMin); ok {
			rows = append(rows, row)
		}
	}
	return rows
}

// enforceSandboxEgressAbuse calls SandboxEgressAbuseHandler for each sandbox
// VM over an egress abuse ceiling.
func (p *Poller) enforceSandboxEgressAbuse(ctx context.Context, rows []InstanceStat) {
	if p == nil || p.SandboxEgressAbuseHandler == nil {
		return
	}
	for _, row := range rows {
		reason, observed, limit, exceeded := EgressAbuseExceeded(row)
		if !exceeded {
			continue
		}
		p.runEnforcement("egress/"+row.InstanceID, func() {
			if err := p.SandboxEgressAbuseHandler(ctx, row, reason, observed, limit); err != nil && p.Log != nil {
				p.Log.Warn("instance stats: sandbox egress abuse handler failed", "instance_id", row.InstanceID,
					"reason", reason, "observed", observed, "limit", limit, "err", err)
			}
		})
	}
}
