// adr: 909 — shadow mode sums today's reservations and the measured charges
// over the instances invariant 2 counts, per node.
package instancestats

import (
	"math"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestMemoryShadow(t *testing.T) {
	instances := []state.Instance{
		{ID: "a", NodeID: "n1", State: string(state.StateRunning), RAMMB: 1024},
		{ID: "b", NodeID: "n1", State: string(state.StateWarm), RAMMB: 512},
		{ID: "c", NodeID: "n1", State: string(state.StateParked), RAMMB: 1024},
		{ID: "d", NodeID: "n2", State: string(state.StateRunning), RAMMB: 256},
		{ID: "e", NodeID: "", State: string(state.StateRunning), RAMMB: 256},
	}
	rows := []InstanceStat{
		{InstanceID: "a", RSSMB: 200},
		{InstanceID: "b", RSSMB: math.NaN()},
		{InstanceID: "c", RSSMB: 100},
	}
	got := memoryShadow(instances, rows, nil)
	want := map[string]NodeMemoryShadow{
		// a: 1032 reserved, 250 measured; b: no sample, 520 both; c parked.
		"n1": {ReservedMB: 1032 + 520, MeasuredMB: 250 + 520},
		// d: no row at all books the full reservation.
		"n2": {ReservedMB: 264, MeasuredMB: 264},
	}
	if len(got) != len(want) {
		t.Fatalf("nodes = %v, want %v", got, want)
	}
	for node, w := range want {
		if got[node] != w {
			t.Errorf("%s = %+v, want %+v", node, got[node], w)
		}
	}
}

// adr: 20261031143521 — a frozen instance is charged with the frozen floor
// (8 MB), a running one with the measured floor (64 MB).
func TestMemoryShadowChargesFrozenInstancesTheirFrozenFloor(t *testing.T) {
	instances := []state.Instance{
		{ID: "frozen", NodeID: "n1", State: string(state.StateFrozen), RAMMB: 1024},
		{ID: "running", NodeID: "n1", State: string(state.StateRunning), RAMMB: 1024},
	}
	rows := []InstanceStat{{InstanceID: "frozen", RSSMB: 4}, {InstanceID: "running", RSSMB: 4}}
	got := memoryShadow(instances, rows, nil)
	if want := 10 + 80; got["n1"].MeasuredMB != want {
		t.Fatalf("measured = %d MB, want %d (a compressed frozen VM at 10, a running one at 80)", got["n1"].MeasuredMB, want)
	}
}

func TestReaderMeasuredMB(t *testing.T) {
	r := NewReader()
	now := time.Unix(1_800_000_000, 0)
	if _, _, ok := r.MeasuredMB("n1", now); ok {
		t.Fatal("measurement before the first tick")
	}
	p := &Poller{Reader: r}
	p.publishMemoryShadow([]state.Instance{
		{ID: "a", NodeID: "n1", State: string(state.StateRunning), RAMMB: 1024},
	}, []InstanceStat{{InstanceID: "a", RSSMB: 200}}, now)
	maxAge := time.Duration(api.MeasuredAdmissionSampleMaxAgeMillis) * time.Millisecond
	cases := []struct {
		name   string
		node   string
		at     time.Time
		wantMB int
		wantOK bool
	}{
		{"fresh", "n1", now.Add(maxAge), 250, true},
		{"stale", "n1", now.Add(maxAge + time.Millisecond), 0, false},
		{"unmeasured node", "n2", now, 0, false},
	}
	for _, tc := range cases {
		mb, asOf, ok := r.MeasuredMB(tc.node, tc.at)
		if mb != tc.wantMB || ok != tc.wantOK || (ok && !asOf.Equal(now)) {
			t.Errorf("%s: MeasuredMB = %d, %v, %v; want %d, %v, %v", tc.name, mb, asOf, ok, tc.wantMB, now, tc.wantOK)
		}
	}
}

// adr: 20261031190030 — a frozen instance is charged its latest sample: a
// running one keeps the window's p95, but the memory a compression frees from
// a paused VM reached admission only ten minutes later.
func TestFrozenInstancesSkipThePeakHold(t *testing.T) {
	r := NewReader()
	p := &Poller{Reader: r}
	t0 := time.Unix(1_800_000_000, 0)
	tick := func(at time.Time, runningMB, frozenMB float64) {
		p.publishMemoryShadow([]state.Instance{
			{ID: "a", NodeID: "n1", State: string(state.StateRunning), RAMMB: 1024},
			{ID: "b", NodeID: "n1", State: string(state.StateFrozen), RAMMB: 1024},
		}, []InstanceStat{{InstanceID: "a", RSSMB: runningMB}, {InstanceID: "b", RSSMB: frozenMB}}, at)
	}
	tick(t0, 400, 400)
	at := t0.Add(2 * time.Duration(api.MeasuredChargeSampleSeconds) * time.Second)
	tick(at, 100, 40) // b was compressed
	// a: the p95 of 400 and 100 is 400, x1.25 = 500. b: 40 x 1.25 = 50.
	if mb, _, ok := r.MeasuredMB("n1", at); !ok || mb != 500+50 {
		t.Fatalf("MeasuredMB = %d, %v; want 550", mb, ok)
	}
}

// adr: 20261107122928 — amendment 1: an instance vmmd holds compressed at
// the idle ladder's L3 or L4 is charged its latest sample like a frozen one,
// and its L2 frozen-floor charge; once it resumes, the window's p95 is back.
func TestCompressedLadderInstancesSkipThePeakHold(t *testing.T) {
	r := NewReader()
	p := &Poller{Reader: r}
	t0 := time.Unix(1_800_000_000, 0)
	tick := func(at time.Time, mb float64, level int32) {
		p.publishMemoryShadow([]state.Instance{
			{ID: "a", NodeID: "n1", State: string(state.StateRunning), RAMMB: 1024},
		}, []InstanceStat{{InstanceID: "a", RSSMB: mb, IdleLadderLevel: level}}, at)
	}
	step := time.Duration(api.MeasuredChargeSampleSeconds) * time.Second
	tick(t0, 400, 0)
	at := t0.Add(2 * step)
	tick(at, 100, api.IdleLadderFreezeLevel)
	// L2 alone keeps the window's p95: 400 x 1.25 = 500.
	if mb, _, ok := r.MeasuredMB("n1", at); !ok || mb != 500 {
		t.Fatalf("at L2 MeasuredMB = %d, %v; want 500", mb, ok)
	}
	at = at.Add(2 * step)
	tick(at, 100, api.IdleLadderColdLevel)
	// L3: its latest sample, 100 x 1.25 = 125.
	if mb, _, ok := r.MeasuredMB("n1", at); !ok || mb != 125 {
		t.Fatalf("at L3 MeasuredMB = %d, %v; want 125", mb, ok)
	}
	at = at.Add(2 * step)
	tick(at, 120, 0)
	// Resumed: the window's p95 (400) again.
	if mb, _, ok := r.MeasuredMB("n1", at); !ok || mb != 500 {
		t.Fatalf("after the resume MeasuredMB = %d, %v; want 500", mb, ok)
	}
}

// adr: 20261101091815 — an instance that misses samples keeps its recent
// charge for MeasuredChargeHoldSeconds instead of its full reservation, so a
// stream gap does not refuse every wake on a node booked past its ceiling; the
// report counts the node's frozen instances.
func TestMissedSamplesHoldTheRecentCharge(t *testing.T) {
	r := NewReader()
	p := &Poller{Reader: r}
	instances := []state.Instance{
		{ID: "a", NodeID: "n1", State: string(state.StateRunning), RAMMB: 1024},
		{ID: "f", NodeID: "n1", State: string(state.StateFrozen), RAMMB: 1024},
	}
	t0 := time.Unix(1_800_000_000, 0)
	p.publishMemoryShadow(instances, []InstanceStat{{InstanceID: "a", RSSMB: 400}, {InstanceID: "f", RSSMB: 40}}, t0)
	gap := t0.Add(10 * time.Second)
	p.publishMemoryShadow(instances, nil, gap) // no samples this tick
	// a: 400 x 1.25 = 500; f: 40 x 1.25 = 50.
	if mb, frozen, _, ok := r.MemoryReport("n1", gap); !ok || mb != 550 || frozen != 1 {
		t.Fatalf("during the gap MemoryReport = %d MB, %d frozen, %v; want 550, 1", mb, frozen, ok)
	}
	late := t0.Add(time.Duration(api.MeasuredChargeHoldSeconds+1) * time.Second)
	p.publishMemoryShadow(instances, nil, late)
	// Past the hold both book their full 1032 MB reservation.
	if mb, _, _, ok := r.MemoryReport("n1", late); !ok || mb != 2*1032 {
		t.Fatalf("after the hold MemoryReport = %d MB, %v; want 2064", mb, ok)
	}
}

// adr: 20261017 connection survival, §2 memory (the ADR-909 amendment):
// a node's instance bridges add to its measured charge and reserve nothing.
func TestMemoryShadowChargesInstanceBridges(t *testing.T) {
	instances := []state.Instance{{ID: "a", NodeID: "n1", State: string(state.StateRunning), RAMMB: 1024}}
	rows := []InstanceStat{{InstanceID: "a", RSSMB: 200}}
	got := memoryShadow(instances, rows, map[string]int{"n1": 40, "n2": 12, "": 9, "n3": -5})
	if got["n1"] != (NodeMemoryShadow{ReservedMB: 1032, MeasuredMB: 250 + 40}) {
		t.Fatalf("n1 = %+v", got["n1"])
	}
	if got["n2"] != (NodeMemoryShadow{MeasuredMB: 12}) {
		t.Fatalf("n2 (bridges only) = %+v", got["n2"])
	}
	if _, ok := got[""]; ok {
		t.Fatal("charged bridges to no node")
	}
	if _, ok := got["n3"]; ok {
		t.Fatal("charged a negative bridge sample")
	}
}

// adr: 20261107122928 — an instance vmmd holds at the idle ladder's freeze
// level is charged with the frozen floor (8 MB); one held at quiet pause, or
// running, keeps the measured floor (64 MB). Its sample is still the window's
// charge, because a request resumes it without admission.
func TestMemoryShadowChargesIdleLadderFreezeTheFrozenFloor(t *testing.T) {
	instances := []state.Instance{
		{ID: "l2", NodeID: "n1", State: string(state.StateRunning), RAMMB: 1024},
		{ID: "l1", NodeID: "n1", State: string(state.StateRunning), RAMMB: 1024},
		{ID: "l2-unsampled", NodeID: "n1", State: string(state.StateRunning), RAMMB: 256},
	}
	rows := []InstanceStat{
		{InstanceID: "l2", RSSMB: 20, QuietPaused: true, IdleLadderLevel: api.IdleLadderFreezeLevel},
		{InstanceID: "l1", RSSMB: 20, QuietPaused: true, IdleLadderLevel: 1},
		{InstanceID: "l2-unsampled", RSSMB: math.NaN(), QuietPaused: true, IdleLadderLevel: api.IdleLadderFreezeLevel},
	}
	got := memoryShadow(instances, rows, nil)["n1"]
	// l2: ceil(max(20, 8) × 1.25) = 25; l1: ceil(max(20, 64) × 1.25) = 80;
	// a missing sample books the full reservation either way.
	want := api.FrozenChargeMB(1024, 20) + api.MeasuredChargeMB(1024, 20) + api.BillableRAMMB(256)
	if got.MeasuredMB != want || got.MeasuredMB != 25+80+264 {
		t.Fatalf("measured = %d MB, want %d", got.MeasuredMB, want)
	}
	if got.Frozen != 0 {
		t.Fatalf("frozen = %d, want 0: a ladder freeze is not a schedd freeze", got.Frozen)
	}
}

// adr: 20261027090015 — the reader keeps every VM's memory sample, agent run
// VMs without an instances row included, for agent measured charge.
func TestReaderVMMemory(t *testing.T) {
	r := NewReader()
	now := time.Unix(1_800_000_000, 0)
	p := &Poller{Reader: r}
	nan := math.NaN()
	p.publishVMMemory([]vmSample{{node: "n1", instance: "a", resident: 200, charge: nan},
		{node: "n1", instance: "agent-r1", resident: 310, charge: nan},
		{node: "n1", instance: "agent-r2", resident: nan, charge: nan}}, now)
	mb, asOf, ok := r.VMMemory("n1", now)
	if !ok || !asOf.Equal(now) || len(mb) != 2 || mb["a"] != 200 || mb["agent-r1"] != 310 {
		t.Fatalf("VMMemory = %v, %v, %v", mb, asOf, ok)
	}
	if mb, _, ok := r.VMMemory("n2", now); !ok || len(mb) != 0 {
		t.Fatalf("an unsampled node reports %v, %v", mb, ok)
	}
	if _, _, ok := r.VMMemory("n1", now.Add(time.Duration(api.MeasuredAdmissionSampleMaxAgeMillis+1)*time.Millisecond)); ok {
		t.Fatal("a stale sample was reported fresh")
	}
}

// adr: 20261205174347 — VMCharge is each VM's guest memory without host page
// cache, read from the capacity stream for VMs with no instances row too
// (sandbox sessions), and memory.current where an older vmmd reports none.
func TestReaderVMCharge(t *testing.T) {
	mib := func(n int64) *int64 { b := n << 20; return &b }
	r := NewReader()
	now := time.Unix(1_800_000_000, 0)
	p := &Poller{Reader: r}
	p.publishVMMemory(vmSamplesFromTelemetry([]sched.NodeTelemetryWithNode{
		{NodeID: "n1", Telemetry: sched.NodeTelemetry{InstanceID: "sandbox-s1", ResidentBytes: mib(990), ChargeBytes: mib(540)}},
		{NodeID: "n1", Telemetry: sched.NodeTelemetry{InstanceID: "sandbox-old", ResidentBytes: mib(700)}},
		{NodeID: "n1", Telemetry: sched.NodeTelemetry{InstanceID: "sandbox-unread"}},
		{NodeID: "n2", Telemetry: sched.NodeTelemetry{InstanceID: "sandbox-s2", ResidentBytes: mib(300), ChargeBytes: mib(52)}},
	}), now)
	charge, asOf, ok := r.VMCharge("n1", now)
	if !ok || !asOf.Equal(now) || len(charge) != 2 || charge["sandbox-s1"] != 540 || charge["sandbox-old"] != 700 {
		t.Fatalf("VMCharge(n1) = %v, %v, %v; want s1 540 (no page cache), old 700 (memory.current)", charge, asOf, ok)
	}
	if mb, _, _ := r.VMMemory("n1", now); mb["sandbox-s1"] != 990 {
		t.Fatalf("VMMemory(n1) = %v, want memory.current 990", mb)
	}
	if charge, _, _ := r.VMCharge("n2", now); charge["sandbox-s2"] != 52 {
		t.Fatalf("VMCharge(n2) = %v", charge)
	}
	if _, _, ok := r.VMCharge("n1", now.Add(time.Duration(api.MeasuredAdmissionSampleMaxAgeMillis+1)*time.Millisecond)); ok {
		t.Fatal("a stale sample was reported fresh")
	}

	// A VM two nodes' batches list, as during a move, counts once, on the
	// node whose batch is newest.
	p.publishVMMemory(vmSamplesFromTelemetry([]sched.NodeTelemetryWithNode{
		{NodeID: "n1", SampledAt: now.Add(-time.Second), Telemetry: sched.NodeTelemetry{InstanceID: "agent-moved", ResidentBytes: mib(500), ChargeBytes: mib(400)}},
		{NodeID: "n2", SampledAt: now, Telemetry: sched.NodeTelemetry{InstanceID: "agent-moved", ResidentBytes: mib(300), ChargeBytes: mib(200)}},
	}), now)
	if c1, _, _ := r.VMCharge("n1", now); len(c1) != 0 {
		t.Fatalf("the moved VM still counts on its old node: %v", c1)
	}
	if c2, _, _ := r.VMCharge("n2", now); c2["agent-moved"] != 200 {
		t.Fatalf("VMCharge(n2) = %v, want the moved VM at 200", c2)
	}

	p.publishVMMemory(vmSamplesFromStats("n3", &sched.StatsSnapshot{Instances: []sched.VMInstanceStat{
		{InstanceID: "sandbox-s3", ResidentBytes: mib(400), ChargeBytes: mib(120)},
	}}), now)
	if charge, _, _ := r.VMCharge("n3", now); charge["sandbox-s3"] != 120 {
		t.Fatalf("VMCharge(n3) from Stats = %v", charge)
	}
}
