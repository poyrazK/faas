// adr: 20261107122928 — under measured admission, instances vmmd holds at the
// idle ladder's freeze level leave the cap on reservations, up to twice the
// ceiling, and the placement binding carries the same discount to the durable
// guard.
package sched_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
)

// fakeLadderFrozen is the instances a node last reported at the freeze level.
type fakeLadderFrozen struct {
	ids  map[string]struct{}
	asOf time.Time
	ok   bool
}

func (f *fakeLadderFrozen) read(string) (map[string]struct{}, time.Time, bool) {
	return f.ids, f.asOf, f.ok
}

func ladderIDs(n int) map[string]struct{} {
	ids := make(map[string]struct{}, n)
	for i := range n {
		ids[fmt.Sprintf("i%d", i)] = struct{}{}
	}
	return ids
}

func TestIdleLadderAdmissionLeavesTheFreezeLevelOutOfTheCap(t *testing.T) {
	m := &fakeMeasurement{mb: map[string]int{}}
	l, clock := newMeasuredLedger(m)
	refresh := func(admitted int) {
		m.mb["n1"], m.asOf, m.ok = admitted*260, clock.now(), true
	}
	admitted, err := admitUntilRefused(t, l, clock, refresh)
	capMB := measuredCeilingMB * api.MeasuredAdmissionMaxOvercommitPercent / 100
	if want := capMB / api.BillableRAMMB(1024); admitted != want || !strings.Contains(err.Error(), "beyond the overcommit allowance") {
		t.Fatalf("admitted %d (%v), want %d refused by the reservation cap", admitted, err, want)
	}
	ladder := &fakeLadderFrozen{ids: ladderIDs(4), asOf: clock.now(), ok: true}
	l.EnableIdleLadderAdmission(ladder.read)
	if got, want := l.ReservationDiscountMB("n1"), 4*api.BillableRAMMB(1024); got != want {
		t.Fatalf("discount = %d MB, want %d for four 1 GiB VMs at the freeze level", got, want)
	}
	more := 0
	for i := admitted; i < 100; i++ {
		clock.tick()
		refresh(i)
		clock.tick()
		if err := l.Admit(measuredScaleReq(i)); err != nil {
			break
		}
		more++
	}
	// 4 × 1032 MB left out of the cap fits four more 1 GiB VMs.
	if want := (capMB+4*api.BillableRAMMB(1024))/api.BillableRAMMB(1024) - admitted; more != want {
		t.Fatalf("admitted %d more with four VMs at the freeze level, want %d", more, (capMB+4*api.BillableRAMMB(1024))/api.BillableRAMMB(1024)-admitted)
	}
}

func TestIdleLadderDiscountRules(t *testing.T) {
	m := &fakeMeasurement{mb: map[string]int{}}
	l, clock := newMeasuredLedger(m)
	refresh := func(admitted int) {
		m.mb["n1"], m.asOf, m.ok = admitted*260, clock.now(), true
	}
	admitted, _ := admitUntilRefused(t, l, clock, refresh)
	ladder := &fakeLadderFrozen{ids: ladderIDs(admitted), asOf: clock.now(), ok: true}
	l.EnableIdleLadderAdmission(ladder.read)
	bound := measuredCeilingMB * api.IdleLadderReservationDiscountMaxPercent / 100
	if got, want := l.ReservationDiscountMB("n1"), min(admitted*api.BillableRAMMB(1024), bound); got != want {
		t.Fatalf("discount for %d VMs = %d MB, want %d", admitted, got, want)
	}
	// With all of them left out the node takes more, and once those reach the
	// freeze level too the discount stops at twice the ceiling.
	for i := admitted; i < 100; i++ {
		clock.tick()
		refresh(i)
		clock.tick()
		if err := l.Admit(measuredScaleReq(i)); err != nil {
			admitted = i
			break
		}
	}
	ladder.ids, ladder.asOf = ladderIDs(admitted), clock.now()
	if got, want := l.ReservationDiscountMB("n1"), bound; got != want {
		t.Fatalf("discount for %d VMs = %d MB, want the %d MB bound", admitted, got, want)
	}
	ladder.asOf = clock.now().Add(-time.Hour)
	if got := l.ReservationDiscountMB("n1"); got != 0 {
		t.Fatalf("discount from a sample older than the bookings = %d MB, want 0", got)
	}
	ladder.asOf, ladder.ok = clock.now(), false
	if got := l.ReservationDiscountMB("n1"); got != 0 {
		t.Fatalf("discount without a fresh sample = %d MB, want 0", got)
	}
	ladder.ok, m.ok = true, false
	if got := l.ReservationDiscountMB("n1"); got != 0 {
		t.Fatalf("discount without a fresh measurement = %d MB, want 0", got)
	}

	plain := sched.NewNodeLedger()
	plain.EnableIdleLadderAdmission(ladder.read)
	if got := plain.ReservationDiscountMB("n1"); got != 0 {
		t.Fatalf("discount without measured admission = %d MB, want 0", got)
	}
}

// Twenty 1 GiB apps leave room for only three sandbox bookings at the
// reservation cap. Once two apps reach L2, the fourth sandbox must fit in
// either order. Their measured memory still counts against thaw headroom.
func TestIdleLadderAdmissionMixedOrder(t *testing.T) {
	for _, order := range []string{"apps-first", "sandboxes-first"} {
		t.Run(order, func(t *testing.T) {
			m := &fakeMeasurement{mb: map[string]int{"n1": 0}, ok: true}
			l, clock := newMeasuredLedger(m)
			ladder := &fakeLadderFrozen{ids: ladderIDs(2), ok: true}
			samples := &fakeAgentMemory{mb: map[string]float64{}, ok: true}
			l.EnableIdleLadderAdmission(ladder.read)
			l.EnableSandboxMeasuredCharge(samples.read)
			refresh := func() {
				clock.tick()
				m.asOf, ladder.asOf, samples.asOf = clock.now(), clock.now(), clock.now()
				clock.tick()
			}
			apps := func() {
				for i := 0; i < 20; i++ {
					refresh()
					if err := l.Admit(measuredScaleReq(i)); err != nil {
						t.Fatalf("app %d: %v", i, err)
					}
					m.mb["n1"] += 100
				}
			}
			sandboxes := func() {
				for i := 0; i < 4; i++ {
					refresh()
					req := sandboxChargeReq(i, 1024)
					if err := l.Admit(req); err != nil {
						t.Fatalf("sandbox %d: %v", i, err)
					}
					samples.mb[req.Instance] = 256
				}
			}
			if order == "apps-first" {
				apps()
				sandboxes()
			} else {
				sandboxes()
				apps()
			}
			refresh()
			// Losing just the L2 sample restores the full reservation cap.
			ladder.ok = false
			next := sandboxChargeReq(4, 1024)
			if err := l.Admit(next); err == nil || !strings.Contains(err.Error(), "overcommit bound") {
				t.Fatalf("stale L2 sample: want reservation refusal, got %v", err)
			}
			ladder.ok = true
			m.mb["n1"] = measuredCeilingMB * (100 - api.SandboxThawHeadroomPercent) / 100
			if err := l.Admit(next); err == nil || !strings.Contains(err.Error(), "sandbox session limit") {
				t.Fatalf("full measured budget: want thaw headroom refusal, got %v", err)
			}
		})
	}
}
