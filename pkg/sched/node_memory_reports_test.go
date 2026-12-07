// adr: 909, 20261101091815 — each node's own scheduler publishes the node's
// measured memory, and peers admit, place and handle pressure by it.
package sched_test

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestNodeMemoryReportsPublishTheOwnNodeAndServePeers(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	local, err := store.ComputeNodeByName(ctx, state.DefaultLocalNodeName)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := store.CreateComputeNode(ctx, state.ComputeNode{Name: "peer", AdmissionCeilingMB: 8000, VCPUBudget: 24, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	e := sched.XNewEngine(t, store, &sched.FakeVMM{}, &sched.FakeNotifier{}, "1.10.0").WithOwnerNodeID(local.ID)
	e.EnableNodeMemoryReports(func(nodeID string, at time.Time) (int, int, time.Time, bool) {
		return 900, 2, at, nodeID == local.ID
	})
	now := time.Now()
	if err := store.UpsertNodeMemoryReport(ctx, state.NodeMemoryReport{NodeID: peer.ID, MeasuredMB: 3000, FrozenInstances: 7, MeasuredAt: now}); err != nil {
		t.Fatal(err)
	}
	e.ReportNodeMemory(ctx, now)

	reports, err := store.NodeMemoryReports(ctx, now.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	published := false
	for _, r := range reports {
		published = published || r.NodeID == local.ID && r.MeasuredMB == 900 && r.FrozenInstances == 2
	}
	if !published {
		t.Fatalf("reports = %+v, missing this scheduler's own node", reports)
	}
	if r, ok := e.PeerNodeMemory(peer.ID, now); !ok || r.MeasuredMB != 3000 {
		t.Fatalf("PeerNodeMemory(peer) = %+v, %v; want the published 3000 MB", r, ok)
	}
	if _, ok := e.PeerNodeMemory(local.ID, now); ok {
		t.Fatal("the own node was served as a peer; it is measured locally")
	}
	stale := now.Add(time.Duration(api.NodeMemoryPeerMaxAgeSeconds)*time.Second + time.Second)
	if _, ok := e.PeerNodeMemory(peer.ID, stale); ok {
		t.Fatal("a stale peer report was served")
	}
	// FrozenMaxPerNode counts every owner's frozen VMs on the node.
	if got := e.NodeFrozenCount(peer.ID); got != 7 {
		t.Fatalf("NodeFrozenCount(peer) = %d, want the report's 7", got)
	}
}

// Placement on a node without a vmmd report (a peer, or a stream gap) used the
// node's bookings against 100% of its ceiling. With a measured basis it uses
// what Admit uses, still bounded by the bookings' overcommit cap.
func TestPlacementOnAnUnreportedNodeUsesItsMeasurement(t *testing.T) {
	e := sched.XNewEngine(t, state.NewMemStore(), &sched.FakeVMM{}, &sched.FakeNotifier{}, "1.10.0")
	node := state.ComputeNode{ID: "peer", AdmissionCeilingMB: 8000}
	if got := e.UnreportedNodeUsedMB(node, 9000); got != 9000 {
		t.Fatalf("without a measurement used = %d, want the 9000 MB bookings", got)
	}
	asOf := time.Now()
	e.Ledger().EnableMeasuredAdmission(func(nodeID string) (int, time.Time, bool) {
		return 2000, asOf, nodeID == "peer"
	})
	// 9000 MB booked is 1000 MB into the overcommit allowance.
	if got := e.UnreportedNodeUsedMB(node, 9000); got != 2000 {
		t.Fatalf("measured used = %d, want the 2000 MB measurement", got)
	}
	// 7000 MB short of the overcommit cap: the cap binds.
	allowance := int64(8000 * (api.MeasuredAdmissionMaxOvercommitPercent - 100) / 100)
	if got := e.UnreportedNodeUsedMB(node, allowance+7000); got != 7000 {
		t.Fatalf("near the cap used = %d, want 7000", got)
	}
}

// adr: 20261205174347 §4 amendment 1 — a node's scheduler publishes each VM's
// charge, so a peer admitting sandbox sessions onto the node charges them
// their measured memory rather than ram_mb + 8.
func TestNodeVMChargeReportsPublishAndServePeers(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	local, err := store.ComputeNodeByName(ctx, state.DefaultLocalNodeName)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := store.CreateComputeNode(ctx, state.ComputeNode{Name: "peer", AdmissionCeilingMB: 8000, VCPUBudget: 24, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	chargedAt := now.Add(-time.Second)
	e := sched.XNewEngine(t, store, &sched.FakeVMM{}, &sched.FakeNotifier{}, "1.10.0").WithOwnerNodeID(local.ID)
	e.EnableNodeMemoryReports(func(nodeID string, at time.Time) (int, int, time.Time, bool) {
		return 900, 0, at, nodeID == local.ID
	})
	// The local reading has no VMs on this node yet: a nil map.
	e.EnableNodeVMChargeReports(func(nodeID string, _ time.Time) (map[string]float64, time.Time, bool) {
		return nil, chargedAt, nodeID == local.ID
	})
	e.ReportNodeMemory(ctx, now)
	reports, err := store.NodeMemoryReports(ctx, now.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range reports {
		if r.NodeID == local.ID && (r.VMChargeMB == nil || !r.VMChargeAt.Equal(chargedAt)) {
			t.Fatalf("own report VM charges = %#v at %v; want an empty set at %v", r.VMChargeMB, r.VMChargeAt, chargedAt)
		}
	}

	if err := store.UpsertNodeMemoryReport(ctx, state.NodeMemoryReport{NodeID: peer.ID, MeasuredMB: 3000, MeasuredAt: now,
		VMChargeMB: map[string]float64{"sandbox-a": 78}, VMChargeAt: chargedAt}); err != nil {
		t.Fatal(err)
	}
	e.ReportNodeMemory(ctx, now)
	if mb, at, ok := e.PeerVMCharge(peer.ID, now); !ok || mb["sandbox-a"] != 78 || !at.Equal(chargedAt) {
		t.Fatalf("PeerVMCharge(peer) = %v, %v, %v; want sandbox-a at 78 MB", mb, at, ok)
	}
	if _, _, ok := e.PeerVMCharge(local.ID, now); ok {
		t.Fatal("the own node's VM charges were served as a peer's; they are read locally")
	}
	stale := chargedAt.Add(time.Duration(api.NodeMemoryPeerMaxAgeSeconds)*time.Second + time.Second)
	if _, _, ok := e.PeerVMCharge(peer.ID, stale); ok {
		t.Fatal("stale peer VM charges were served")
	}

	// A previous scheduler upserts a fresh measurement without the columns,
	// leaving the old charges behind: their own time ages them out.
	later := now.Add(time.Duration(api.NodeMemoryPeerMaxAgeSeconds)*time.Second + 2*time.Second)
	if err := store.UpsertNodeMemoryReport(ctx, state.NodeMemoryReport{NodeID: peer.ID, MeasuredMB: 3100, MeasuredAt: later,
		VMChargeMB: map[string]float64{"sandbox-a": 78}, VMChargeAt: chargedAt}); err != nil {
		t.Fatal(err)
	}
	e.ReportNodeMemory(ctx, later)
	if _, ok := e.PeerNodeMemory(peer.ID, later); !ok {
		t.Fatal("the fresh peer measurement was not served")
	}
	if _, _, ok := e.PeerVMCharge(peer.ID, later); ok {
		t.Fatal("VM charges older than the peer limit were served beside a fresh measurement")
	}

	// A peer that publishes none.
	if err := store.UpsertNodeMemoryReport(ctx, state.NodeMemoryReport{NodeID: peer.ID, MeasuredMB: 3200, MeasuredAt: later.Add(time.Second)}); err != nil {
		t.Fatal(err)
	}
	e.ReportNodeMemory(ctx, later.Add(time.Second))
	if _, _, ok := e.PeerVMCharge(peer.ID, later.Add(time.Second)); ok {
		t.Fatal("a peer without VM charges was served some")
	}
}
