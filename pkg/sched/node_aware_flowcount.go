package sched

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/sched/flowcount"
	"github.com/onebox-faas/faas/pkg/state"
)

// NodeAwareFlowCounter prefers the compute-side conntrack count transported
// in NodeTelemetryCache and falls back to the local reader for single-box
// deployments or during a telemetry gap. This keeps the reaper's existing
// fail-open contract while making the split-box decision based on the node
// that actually owns the VM.
type NodeAwareFlowCounter struct {
	telemetry *NodeTelemetryCache
	fallback  FlowCounter
	now       func() time.Time
}

// NewNodeAwareFlowCounter composes the remote telemetry cache with the
// existing local FlowCounter. A nil fallback is valid and returns zero on a
// cache miss, matching the legacy no-op behavior.
func NewNodeAwareFlowCounter(telemetry *NodeTelemetryCache, fallback FlowCounter) *NodeAwareFlowCounter {
	return &NodeAwareFlowCounter{telemetry: telemetry, fallback: fallback, now: time.Now}
}

// Warm primes the local reader only for instances that lack fresh compute-side
// telemetry. Split-box deployments normally have a complete ReportCapacity
// batch, so they avoid an unnecessary conntrack walk on the control plane.
func (c *NodeAwareFlowCounter) Warm(ctx context.Context, instances []state.Instance) error {
	if c == nil || c.fallback == nil {
		return nil
	}
	now := time.Now()
	if c.now != nil {
		now = c.now()
	}
	covered := make(map[string]struct{})
	for _, row := range c.telemetry.Snapshot(now) {
		// A node that could not read conntrack does not cover its
		// instances: the local reader measures them where it can.
		if row.Telemetry.OpenConnsUnavailable {
			continue
		}
		covered[row.Telemetry.InstanceID] = struct{}{}
	}
	missing := make([]state.Instance, 0, len(instances))
	for _, instance := range instances {
		if _, ok := covered[instance.ID]; !ok {
			missing = append(missing, instance)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	warmer, ok := c.fallback.(interface {
		Warm(context.Context, []state.Instance) error
	})
	if !ok {
		return nil
	}
	return warmer.Warm(ctx, missing)
}

// Open returns remote compute telemetry when fresh, then delegates to the
// local fallback. Both paths retain the reaper's fail-open behavior.
func (c *NodeAwareFlowCounter) Open(ctx context.Context, instanceID string) (int64, error) {
	if c == nil {
		return 0, nil
	}
	now := time.Now()
	if c.now != nil {
		now = c.now()
	}
	if value, ok := c.telemetry.LookupOpenConns(instanceID, now); ok {
		return value, nil
	}
	if c.fallback != nil {
		return c.fallback.Open(ctx, instanceID)
	}
	return 0, nil
}

// errInboundUnknown reports that the instance's node does not split open
// flows by direction; callers use the total instead.
var errInboundUnknown = errors.New("sched: open flows not split by direction")

// OpenInbound returns the flows a peer opened toward the instance, from
// fresh compute telemetry first and then the local reader. An error means
// the direction is unknown (an older node, or a reader without the split);
// the caller then uses Open's total, which is today's behaviour.
func (c *NodeAwareFlowCounter) OpenInbound(ctx context.Context, instanceID string) (int64, error) {
	if c == nil {
		return 0, errInboundUnknown
	}
	now := time.Now()
	if c.now != nil {
		now = c.now()
	}
	if value, found, known := c.telemetry.LookupOpenInboundConns(instanceID, now); found {
		if !known {
			return 0, errInboundUnknown
		}
		return value, nil
	}
	if counter, ok := c.fallback.(flowcount.InboundCounter); ok {
		return counter.OpenInbound(ctx, instanceID)
	}
	return 0, errInboundUnknown
}

// Snapshot returns remote bounded flow detail when fresh and falls back to
// the local reader for single-box deployments or telemetry gaps. The optional
// method keeps older FlowCounter implementations source-compatible.
func (c *NodeAwareFlowCounter) Snapshot(ctx context.Context, instanceID string) ([]flowcount.FlowSummary, error) {
	if c == nil {
		return nil, nil
	}
	now := time.Now()
	if c.now != nil {
		now = c.now()
	}
	if c.telemetry != nil {
		if rows, ok := c.telemetry.LookupFlowSummaries(instanceID, now); ok {
			return rows, nil
		}
	}
	if snapshotter, ok := c.fallback.(flowcount.Snapshotter); ok {
		return snapshotter.Snapshot(ctx, instanceID)
	}
	return nil, nil
}
