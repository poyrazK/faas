package sched

// Measured charge of agent run VMs on agent nodes (ADR-20261027090015 §3,
// schedd agent_measured_charge, needs measured admission). Agent run VMs
// have no instances row, so the node measurement never includes them; the
// ledger adds each one:
//
//   - Charge. A run counts against the measured ceiling at
//     api.AgentChargeMB: the larger of its latest memory sample and its
//     version's p95 private peak, at least api.AgentChargeFloorMB, plus
//     8 MB, capped at ram_mb + 8. A run the latest sample cannot have seen
//     is charged its peak from its first second.
//   - Reservation. It books api.AgentReservationMB + 8 against the ADR-909
//     overcommit bound, Σ(reservation + 8) ≤ 2 × ceiling.
//   - Without a fresh measurement the node falls back to reservations, and
//     every agent run counts at ram_mb + 8 again (agentDiscountMB).
//
// A version without history (Request.AgentPeakMB 0) books and is charged
// ram_mb + 8, the plan rule. memory.max stays ram_mb + 8: only admission
// changes. The thaw headroom waits for compress-on-wait (step 5), the only
// way a run's memory falls below its charge.

import (
	"fmt"
	"math"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// AgentMemory reports the memory (MB, memory.current) of each VM on a node
// that the latest instance stats sample read, and when that sample was
// taken. ok is false when no fresh sample exists.
type AgentMemory func(nodeID string) (mb map[string]float64, asOf time.Time, ok bool)

// EnableAgentMeasuredCharge charges agent run VMs their measured memory
// (ADR-20261027090015 §3). It applies only while measured admission is on.
func (l *NodeLedger) EnableAgentMeasuredCharge(src AgentMemory) {
	l.mu.Lock()
	l.agentMemory = src
	l.mu.Unlock()
}

func (l *NodeLedger) agentChargeOn_locked() bool { return l.measured != nil && l.agentMemory != nil }

// EnableSandboxMeasuredCharge charges sandbox sessions their guest memory
// (ADR-20261205174347 §4): src reports each VM's charge (vmmd
// charge_bytes). It applies only while measured admission is on, and
// independently of agent measured charge.
func (l *NodeLedger) EnableSandboxMeasuredCharge(src AgentMemory) {
	l.mu.Lock()
	l.sandboxMemory = src
	l.mu.Unlock()
}

func (l *NodeLedger) sandboxChargeOn_locked() bool {
	return l.measured != nil && l.sandboxMemory != nil
}

// measuredChargeFor_locked is whether an agent run VM, a sandbox session
// when sandbox is set, is charged measured memory rather than ram_mb + 8.
// A session without sandbox measured charge falls back to agent measured
// charge, as before it existed.
func (l *NodeLedger) measuredChargeFor_locked(sandbox bool) bool {
	return (sandbox && l.sandboxChargeOn_locked()) || l.agentChargeOn_locked()
}

// agentBooking_locked is what a request books in residentRAM, and what an
// agent run books below ram_mb + 8.
func (l *NodeLedger) agentBooking_locked(r Request) (book, discount int) {
	full := r.admissionMB()
	switch {
	case r.Kind != KindAgentRun:
		return full, 0
	case r.Sandbox && l.sandboxChargeOn_locked():
		book = min(api.BillableRAMMB(api.SandboxReservationMB(r.RAMMB)), full)
	case l.agentChargeOn_locked():
		book = min(api.BillableRAMMB(api.AgentReservationMB(r.RAMMB, r.AgentPeakMB)), full)
	default:
		return full, 0
	}
	return book, full - book
}

// agentSamples is one read of a node's agent VM memory for measuredUsed_locked.
type agentSamples struct {
	on   bool
	mb   map[string]float64
	asOf time.Time
	ok   bool
	// sandbox is the node's per-VM guest memory for sandbox sessions, read
	// only with sandbox measured charge on.
	sandbox *agentSamples
}

func (l *NodeLedger) agentSamples_locked(nodeID string) agentSamples {
	var s agentSamples
	if l.agentChargeOn_locked() {
		mb, asOf, ok := l.agentMemory(nodeID)
		s = agentSamples{on: true, mb: mb, asOf: asOf, ok: ok}
	}
	if l.sandboxChargeOn_locked() {
		mb, asOf, ok := l.sandboxMemory(nodeID)
		s.sandbox = &agentSamples{on: true, mb: mb, asOf: asOf, ok: ok}
	}
	return s
}

// sample is the instance's latest reading, NaN when the sample is missing,
// stale or older than the instance's admission.
func (s agentSamples) sample(instance string, e *reservation) float64 {
	if mb, seen := s.mb[instance]; s.ok && seen && !e.admittedAt.After(s.asOf) {
		return mb
	}
	return math.NaN()
}

// charge is what an agent run counts in the node's measured figure: its
// reservation when measured charge is off, its measured charge when on.
func (s agentSamples) charge(instance string, e *reservation) int {
	if e.sandbox && s.sandbox != nil {
		return s.sandbox.sandboxCharge(instance, e)
	}
	if !s.on {
		return e.admissionMB
	}
	return api.AgentChargeMB(e.agentRAMMB, e.agentPeakMB, s.sample(instance, e))
}

// sandboxCharge is a session's charge under sandbox measured charge: its
// sampled guest memory; the start charge while its VM may still be booting
// (admitted after the sample, or within SandboxStartChargeGraceSec before
// it); and ram_mb + 8 when the samples are stale or have missed it for
// longer, since the node measurement never includes it.
func (s agentSamples) sandboxCharge(instance string, e *reservation) int {
	full := api.BillableRAMMB(e.agentRAMMB)
	if !s.ok {
		return full
	}
	if mb, seen := s.mb[instance]; seen && !e.admittedAt.After(s.asOf) {
		return api.SandboxChargeMB(e.agentRAMMB, mb)
	}
	if s.asOf.Sub(e.admittedAt) <= time.Duration(api.SandboxStartChargeGraceSec)*time.Second {
		return api.SandboxChargeMB(e.agentRAMMB, math.NaN())
	}
	return full
}

// SandboxPlacementTerms is what the placement chooser must use for a
// session so it agrees with Admit (ADR-20261205174347 §4): the session's
// start charge in place of ram_mb + 8, against a ceiling
// SandboxThawHeadroomPercent lower. ok is false unless r is a session under
// sandbox measured charge.
func (l *NodeLedger) SandboxPlacementTerms(r Request) (chargeMB, headroomPercent int, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if r.Kind != KindAgentRun || !r.Sandbox || !l.sandboxChargeOn_locked() {
		return 0, 0, false
	}
	return api.SandboxChargeMB(r.RAMMB, math.NaN()), api.SandboxThawHeadroomPercent, true
}

// agentRAMHeadroom_locked admits an agent run under measured charge. Its
// charge must fit under the ceiling with the node's measured figure, and
// its reservation within the overcommit bound.
func (l *NodeLedger) agentRAMHeadroom_locked(r Request, node *nodeReservation, ceiling int) error {
	measured, _ := l.measuredUsed_locked(r.NodeID)
	charge := api.AgentChargeMB(r.RAMMB, r.AgentPeakMB, math.NaN())
	limit, what := ceiling, "per-node admission ceiling"
	if r.Sandbox && l.sandboxChargeOn_locked() {
		// Frozen and squeezed sessions grow back when they resume, with
		// no admission: new sessions leave them room (ADR-20261205174347
		// §4).
		charge = api.SandboxChargeMB(r.RAMMB, math.NaN())
		if _, _, fresh := l.sandboxMemory(r.NodeID); !fresh {
			// Stale samples would never see it: charge it as they do.
			charge = api.BillableRAMMB(r.RAMMB)
		}
		limit = ceiling * (100 - api.SandboxThawHeadroomPercent) / 100
		what = "sandbox session limit below the per-node admission ceiling"
	}
	if measured+charge > limit {
		return explainAdmission(api.ErrCapacity(fmt.Sprintf(
			"RAM headroom: node %q measured %d MB + %d MB charged exceeds the %d MB %s",
			r.NodeID, measured, charge, limit, what)), resourceBlocker("node_ram", "ram_mb", int64(charge)))
	}
	book, _ := l.agentBooking_locked(r)
	bound := ceiling * api.MeasuredAdmissionMaxOvercommitPercent / 100
	if reserved := node.residentRAM - node.frozenRAM; reserved+book > bound {
		return explainAdmission(api.ErrCapacity(fmt.Sprintf(
			"RAM headroom: node %q reservations %d MB + %d MB booked exceed the %d MB overcommit bound",
			r.NodeID, reserved, book, bound)), resourceBlocker("node_ram", "ram_mb", int64(book)))
	}
	return nil
}
