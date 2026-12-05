// adr: 20261205174347 — under sandbox measured charge a session books
// min(ram_mb, 256) + 8 and counts against the measured ceiling at its guest
// memory; new sessions stop 10% below the ceiling; invariant 2's bounds hold.
package sched_test

import (
	"fmt"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
)

func sandboxChargeReq(i, ramMB int) sched.Request {
	return sched.Request{Instance: fmt.Sprintf("sandbox-%d", i), Plan: api.PlanScale, RAMMB: ramMB, VCPU: 1, VCPUBudget: 100_000,
		NodeID: "n1", NodeCeilingMB: measuredCeilingMB, Kind: sched.KindAgentRun, Sandbox: true}
}

// admitSandboxes admits sessions until the ledger refuses one and returns
// how many it took.
func admitSandboxes(t *testing.T, l *sched.NodeLedger, clock *measuredClock, from, ramMB int) int {
	t.Helper()
	for i := 0; i < 1000; i++ {
		clock.tick()
		if err := l.Admit(sandboxChargeReq(from+i, ramMB)); err != nil {
			return i
		}
	}
	t.Fatal("the ledger never refused a sandbox session")
	return 0
}

func TestSandboxMeasuredCharge(t *testing.T) {
	limit := measuredCeilingMB * (100 - api.SandboxThawHeadroomPercent) / 100 // 7,733
	start := api.SandboxChargeMB(1024, -1)                                    // 264
	full := api.BillableRAMMB(1024)                                           // 1,032
	for _, tc := range []struct {
		name          string
		sandbox       bool
		staleSamples  bool
		agent         bool
		fresh         bool
		want          int
		wantBookedPer int
	}{
		// 29 x 264 <= 7,733 < 30 x 264.
		{name: "unsampled sessions are charged the start charge", sandbox: true, fresh: true, want: limit / start, wantBookedPer: 264},
		// 7 x 1,032 <= 7,733 < 8 x 1,032: stale samples charge the plan.
		{name: "stale samples charge the plan", sandbox: true, staleSamples: true, fresh: true, want: limit / full, wantBookedPer: 264},
		// 8 x 1,032 <= 8,593 < 9 x 1,032.
		{name: "switch off books the plan", fresh: true, want: measuredCeilingMB / full, wantBookedPer: full},
		// Agent measured charge alone charges a session as a run with no peak.
		{name: "agent charge alone charges the plan", agent: true, fresh: true, want: measuredCeilingMB / full, wantBookedPer: full},
		{name: "no fresh measurement counts the plan", sandbox: true, want: measuredCeilingMB / full, wantBookedPer: 264},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &fakeMeasurement{mb: map[string]int{"n1": 0}, ok: tc.fresh}
			l, clock := newMeasuredLedger(m)
			m.asOf = clock.now()
			if tc.sandbox {
				l.EnableSandboxMeasuredCharge((&fakeAgentMemory{ok: !tc.staleSamples, asOf: clock.now()}).read)
			}
			if tc.agent {
				l.EnableAgentMeasuredCharge((&fakeAgentMemory{}).read)
			}
			got := admitSandboxes(t, l, clock, 0, 1024)
			if got != tc.want {
				t.Fatalf("admitted %d sessions, want %d", got, tc.want)
			}
			if booked := l.ResidentRAMForNode("n1"); booked != got*tc.wantBookedPer {
				t.Fatalf("booked %d MB, want %d x %d", booked, got, tc.wantBookedPer)
			}
		})
	}
}

// Samples set each session's charge: a squeezed or compressed session counts
// its floor, a worked one its guest memory, so more sessions fit.
func TestSandboxMeasuredChargeFollowsSamples(t *testing.T) {
	m := &fakeMeasurement{mb: map[string]int{"n1": 0}, ok: true}
	l, clock := newMeasuredLedger(m)
	m.asOf = clock.now()
	samples := &fakeAgentMemory{mb: map[string]float64{}, ok: true}
	l.EnableSandboxMeasuredCharge(samples.read)
	for i := 0; i < 10; i++ {
		clock.tick()
		if err := l.Admit(sandboxChargeReq(i, 1024)); err != nil {
			t.Fatal(err)
		}
	}
	if used := l.AdmissionUsedMB("n1"); used != 10*264 {
		t.Fatalf("used %d MB, want ten start charges of 264", used)
	}
	clock.tick()
	samples.asOf = clock.now()
	for i := 0; i < 5; i++ {
		samples.mb[fmt.Sprintf("sandbox-%d", i)] = 20 // compressed: the floor
	}
	for i := 5; i < 10; i++ {
		samples.mb[fmt.Sprintf("sandbox-%d", i)] = 600.5 // worked
	}
	if used, want := l.AdmissionUsedMB("n1"), 5*72+5*609; used != want {
		t.Fatalf("used %d MB after the samples, want %d", used, want)
	}
	// (7,733 - 3,405) / 264 = 16.4: sixteen more fit.
	if got := admitSandboxes(t, l, clock, 100, 1024); got != 16 {
		t.Fatalf("admitted %d more sessions, want 16", got)
	}
	// A sample that cannot have seen a session leaves it at the start charge.
	clock.tick()
	samples.mb["sandbox-100"] = 10
	if used, want := l.AdmissionUsedMB("n1"), 5*72+5*609+16*264; used != want {
		t.Fatalf("a stale sample changed a newer session's charge: used %d MB, want %d", used, want)
	}
}

// Agent runs that are not sessions keep agent measured charge when both are
// on; sessions take sandbox charge.
func TestSandboxChargeLeavesAgentRunsAlone(t *testing.T) {
	m := &fakeMeasurement{mb: map[string]int{"n1": 0}, ok: true}
	l, clock := newMeasuredLedger(m)
	m.asOf = clock.now()
	l.EnableAgentMeasuredCharge((&fakeAgentMemory{}).read)
	l.EnableSandboxMeasuredCharge((&fakeAgentMemory{ok: true, asOf: clock.now()}).read)
	clock.tick()
	if err := l.Admit(agentChargeReq(0, 2048, 300)); err != nil {
		t.Fatal(err)
	}
	clock.tick()
	if err := l.Admit(sandboxChargeReq(0, 2048)); err != nil {
		t.Fatal(err)
	}
	if used := l.AdmissionUsedMB("n1"); used != 308+264 {
		t.Fatalf("used %d MB, want the run's peak 308 + the session's start 264", used)
	}
	if booked := l.ResidentRAMForNode("n1"); booked != 458+264 {
		t.Fatalf("booked %d MB, want 458 + 264", booked)
	}
	l.Release("sandbox-0")
	m.ok = false
	if used := l.AdmissionUsedMB("n1"); used != api.BillableRAMMB(2048) {
		t.Fatalf("after the session left, without a measurement the run counts %d MB, want its plan", used)
	}
}

// A session the samples keep missing past SandboxStartChargeGraceSec (a
// stalled stream, a peer's node) is charged its plan: the node measurement
// never includes it.
func TestSandboxChargeMissedSessionCountsThePlan(t *testing.T) {
	m := &fakeMeasurement{mb: map[string]int{"n1": 0}, ok: true}
	l, clock := newMeasuredLedger(m)
	m.asOf = clock.now()
	samples := &fakeAgentMemory{mb: map[string]float64{}, ok: true, asOf: clock.now()}
	l.EnableSandboxMeasuredCharge(samples.read)
	clock.tick()
	if err := l.Admit(sandboxChargeReq(0, 1024)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < api.SandboxStartChargeGraceSec; i++ {
		clock.tick()
	}
	samples.asOf = clock.now() // the grace exactly
	if used := l.AdmissionUsedMB("n1"); used != 264 {
		t.Fatalf("within the grace a booting session counts %d MB, want 264", used)
	}
	clock.tick()
	samples.asOf = clock.now()
	if used, want := l.AdmissionUsedMB("n1"), api.BillableRAMMB(1024); used != want {
		t.Fatalf("a session missed past the grace counts %d MB, want its plan %d", used, want)
	}
}

// The placement chooser gets a session's start charge and the thaw headroom,
// so it never picks a node Admit refuses (ADR-20261205174347 §4).
func TestSandboxPlacementTerms(t *testing.T) {
	m := &fakeMeasurement{mb: map[string]int{"n1": 0}, ok: true}
	l, clock := newMeasuredLedger(m)
	m.asOf = clock.now()
	if _, _, ok := l.SandboxPlacementTerms(sandboxChargeReq(0, 1024)); ok {
		t.Fatal("terms reported with sandbox measured charge off")
	}
	l.EnableSandboxMeasuredCharge((&fakeAgentMemory{ok: true}).read)
	charge, headroom, ok := l.SandboxPlacementTerms(sandboxChargeReq(0, 1024))
	if !ok || charge != 264 || headroom != api.SandboxThawHeadroomPercent {
		t.Fatalf("terms = %d, %d, %v; want 264, %d, true", charge, headroom, ok, api.SandboxThawHeadroomPercent)
	}
	if _, _, ok := l.SandboxPlacementTerms(agentChargeReq(0, 1024, 0)); ok {
		t.Fatal("terms reported for an agent run that is not a session")
	}
}
