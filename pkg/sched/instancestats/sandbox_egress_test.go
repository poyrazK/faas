package instancestats

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261112121456 amendment 2 — a sandbox VM has no instances row, so its
// signals reach their own handler on every tick over a ceiling, and never the
// app handler.
func TestPollerSandboxEgressAbuse(t *testing.T) {
	store := state.NewMemStore()
	_, node := seedTwoNodes(t, store)
	const vm = "sandbox-0b0f8a4e-6f0c-4c55-9f0e-8f0a2f6a7c11"
	sample := func(fanout, flood int64) *sched.StatsSnapshot {
		return &sched.StatsSnapshot{Instances: []sched.VMInstanceStat{
			{
				InstanceID: vm, EgressNewDestinationsPerMin: &fanout, EgressNewDestinationsLimitPerMin: 120,
				EgressFloodDropsPerMin: &flood, EgressFloodDropsLimitPerMin: 600,
			},
			{InstanceID: "agent-1", EgressNewDestinationsPerMin: ptrI64(9999), EgressNewDestinationsLimitPerMin: 120},
		}}
	}
	dialer := &statsFakeDialer{stats: map[string]*sched.StatsSnapshot{}}
	var calls []sched.EgressAbuseReason
	p := NewPoller(store, dialer, nil, NewReader(), nil, nilLogger()).
		WithEgressAbuseHandler(func(_ context.Context, row InstanceStat, _ sched.EgressAbuseReason, _, _ int64) error {
			t.Errorf("app handler called for %q", row.InstanceID)
			return nil
		}).
		WithSandboxEgressAbuseHandler(func(_ context.Context, row InstanceStat, reason sched.EgressAbuseReason, _, _ int64) error {
			if row.InstanceID != vm || row.NodeID != node.ID {
				t.Errorf("handler row = %+v, want %s on %s", row, vm, node.ID)
			}
			calls = append(calls, reason)
			return errors.New("logged, not fatal")
		})
	tick := func(snap *sched.StatsSnapshot, want ...sched.EgressAbuseReason) {
		t.Helper()
		dialer.mu.Lock()
		dialer.stats[node.TargetURL] = snap
		dialer.mu.Unlock()
		calls = nil
		if err := p.Tick(context.Background()); err != nil {
			t.Fatalf("Tick: %v", err)
		}
		if !slices.Equal(calls, want) {
			t.Fatalf("handler calls = %v, want %v", calls, want)
		}
	}
	tick(sample(10, 0))
	tick(sample(120, 0), sched.EgressAbuseFanout)
	tick(sample(300, 700), sched.EgressAbuseFanout)
	tick(sample(0, 700), sched.EgressAbuseFlood)
	tick(&sched.StatsSnapshot{})
}

func TestSandboxEgressRowsFromTelemetry(t *testing.T) {
	rows := sandboxEgressRowsFromTelemetry([]sched.NodeTelemetryWithNode{
		{NodeID: "n1", Telemetry: sched.NodeTelemetry{InstanceID: "sandbox-a", EgressNewDestinationsPerMin: ptrI64(5), EgressNewDestinationsLimitPerMin: 120}},
		{NodeID: "n1", Telemetry: sched.NodeTelemetry{InstanceID: "app-instance", EgressNewDestinationsPerMin: ptrI64(5)}},
	})
	if len(rows) != 1 || rows[0].InstanceID != "sandbox-a" || rows[0].NodeID != "n1" ||
		!rows[0].EgressFanoutValid || rows[0].EgressNewDstPerMin != 5 || rows[0].EgressNewDstLimitPerMin != 120 || rows[0].EgressFloodValid {
		t.Fatalf("rows = %+v, want only the sandbox with its fan-out sample", rows)
	}
}
