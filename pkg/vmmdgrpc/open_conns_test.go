package vmmdgrpc

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/sched/flowcount"
	"github.com/onebox-faas/faas/pkg/state"
)

type hostIPVMM struct {
	vmmStubBase
	hosts map[string]string
}

func (v hostIPVMM) SnapshotLiveHostIPs() map[string]string { return v.hosts }

type openConnsCounter struct {
	warmed int
	counts map[string]int64
}

type flowTelemetryCounter struct {
	openConnsCounter
	summaries map[string][]flowcount.FlowSummary
}

func (c *flowTelemetryCounter) Snapshot(_ context.Context, instanceID string) ([]flowcount.FlowSummary, error) {
	return append([]flowcount.FlowSummary(nil), c.summaries[instanceID]...), nil
}

func (c *openConnsCounter) Warm(_ context.Context, instances []state.Instance) error {
	c.warmed = len(instances)
	return nil
}

func (c *openConnsCounter) Open(_ context.Context, instanceID string) (int64, error) {
	return c.counts[instanceID], nil
}

func TestServerOpenConnsUsesComputeHostSnapshot(t *testing.T) {
	counter := &openConnsCounter{counts: map[string]int64{"vm-1": 3, "vm-2": 1}}
	server := &Server{
		vmm:         hostIPVMM{hosts: map[string]string{"vm-1": "10.100.0.2", "vm-2": "10.100.0.3"}},
		flowCounter: counter,
	}

	got := server.openConns(context.Background())
	if counter.warmed != 2 {
		t.Fatalf("Warm received %d instances, want 2", counter.warmed)
	}
	if got["vm-1"] != 3 || got["vm-2"] != 1 {
		t.Fatalf("open-conns = %#v, want vm-1=3 vm-2=1", got)
	}
}

type inboundConnsCounter struct {
	openConnsCounter
	inbound map[string]int64
}

func (c *inboundConnsCounter) OpenInbound(_ context.Context, instanceID string) (int64, error) {
	return c.inbound[instanceID], nil
}

// ADR-20261107122928 amendment 10: a reader that splits by direction fills
// the inbound count for every instance with a total; one that does not
// leaves it absent so schedd keeps the total.
func TestServerFlowTelemetryInboundSplit(t *testing.T) {
	hosts := hostIPVMM{hosts: map[string]string{"vm-1": "10.100.0.2", "vm-2": "10.100.0.3"}}
	split := &inboundConnsCounter{
		openConnsCounter: openConnsCounter{counts: map[string]int64{"vm-1": 4, "vm-2": 2}},
		inbound:          map[string]int64{"vm-2": 1},
	}
	got := (&Server{vmm: hosts, flowCounter: split}).flowTelemetry(context.Background())
	if v, ok := got.inboundConns["vm-1"]; !ok || v != 0 {
		t.Fatalf("vm-1 inbound = %d (present %v), want 0 present", v, ok)
	}
	if got.inboundConns["vm-2"] != 1 {
		t.Fatalf("vm-2 inbound = %d, want 1", got.inboundConns["vm-2"])
	}

	plain := &openConnsCounter{counts: map[string]int64{"vm-1": 4}}
	got = (&Server{vmm: hosts, flowCounter: plain}).flowTelemetry(context.Background())
	if len(got.inboundConns) != 0 {
		t.Fatalf("inbound without a split = %#v, want none", got.inboundConns)
	}
}

type failingWarmCounter struct{ openConnsCounter }

func (c *failingWarmCounter) Warm(context.Context, []state.Instance) error {
	return errors.New("conntrack: exec failed")
}

// Spec §17 G7: a failed conntrack read is reported as unmeasured (wired, no
// counts), so Stats can mark open_conns unavailable instead of a real zero.
// A vmmd without a reader is not wired and keeps the old meaning.
func TestServerFlowTelemetryFailedReadIsUnmeasured(t *testing.T) {
	hosts := hostIPVMM{hosts: map[string]string{"vm-1": "10.100.0.2"}}
	got := (&Server{vmm: hosts, flowCounter: &failingWarmCounter{}}).flowTelemetry(context.Background())
	if !got.wired {
		t.Fatal("failed read: want wired (measurement attempted)")
	}
	if _, measured := got.openConns["vm-1"]; measured {
		t.Fatalf("failed read: vm-1 measured as %d, want unmeasured", got.openConns["vm-1"])
	}
	if (&Server{vmm: hosts}).flowTelemetry(context.Background()).wired {
		t.Fatal("no reader: want not wired")
	}
	ok := (&Server{vmm: hosts, flowCounter: &openConnsCounter{counts: map[string]int64{"vm-1": 0}}}).flowTelemetry(context.Background())
	if v, measured := ok.openConns["vm-1"]; !ok.wired || !measured || v != 0 {
		t.Fatalf("successful read: wired %v measured %v value %d, want a real zero", ok.wired, measured, v)
	}
}

// adr: 127 — the vmmd Stats seam preserves OpenConns while exposing the
// optional bounded endpoint snapshot from the same conntrack warm.
func TestServerFlowTelemetryIncludesBoundedSummaries(t *testing.T) {
	counter := &flowTelemetryCounter{
		openConnsCounter: openConnsCounter{counts: map[string]int64{"vm-1": 3}},
		summaries: map[string][]flowcount.FlowSummary{
			"vm-1": {{InstanceID: "vm-1", Protocol: "tcp", RemoteIP: "203.0.113.10", RemotePort: 443, State: "ESTABLISHED", Direction: "outbound", Count: 2}},
		},
	}
	server := &Server{
		vmm:         hostIPVMM{hosts: map[string]string{"vm-1": "10.100.0.2"}},
		flowCounter: counter,
	}

	got := server.flowTelemetry(context.Background())
	if got.openConns["vm-1"] != 3 {
		t.Fatalf("open-conns = %#v, want vm-1=3", got.openConns)
	}
	rows := got.summaries["vm-1"]
	if len(rows) != 1 || rows[0].RemoteIP != "203.0.113.10" || rows[0].Count != 2 {
		t.Fatalf("flow summaries = %#v, want one outbound summary", rows)
	}
}
