package sched_test

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/sched/flowcount"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

func TestNodeRegistryRefreshAndRemove(t *testing.T) {
	node := state.ComputeNode{ID: "node-a", Name: "a", Active: true}
	reg := sched.NewNodeRegistry([]state.ComputeNode{node})
	if got := len(reg.Snapshot()); got != 1 {
		t.Fatalf("initial snapshot length = %d, want 1", got)
	}
	node.TargetURL = "tcp://node-a:8080"
	reg.Refresh(node)
	if got := reg.Snapshot()[0].TargetURL; got != node.TargetURL {
		t.Fatalf("refreshed target = %q, want %q", got, node.TargetURL)
	}
	node.Active = false
	reg.Refresh(node)
	if got := len(reg.Snapshot()); got != 0 {
		t.Fatalf("inactive refresh length = %d, want 0", got)
	}
	reg.Refresh(state.ComputeNode{ID: "node-a", Active: true})
	reg.Remove("node-a")
	if got := len(reg.Snapshot()); got != 0 {
		t.Fatalf("removed snapshot length = %d, want 0", got)
	}
}

// adr: 208 — request draining uses fresh scheduler-receipt timestamps and the
// freshest per-instance in-flight sample, independent of source clock skew.
func TestNodeTelemetryCacheReplacesAsOneBatchAndExpires(t *testing.T) {
	cache := sched.NewNodeTelemetryCache()
	base := time.Unix(100, 0)
	sourceSample := base.Add(-time.Hour)
	resident := int64(128 << 20)
	cache.Replace("node-a", sourceSample, base, []sched.NodeTelemetry{{InstanceID: "vm-1", ResidentBytes: &resident, InflightRequests: 3}})

	rows := cache.Snapshot(base.Add(time.Second))
	if len(rows) != 1 || rows[0].NodeID != "node-a" || rows[0].Telemetry.InstanceID != "vm-1" {
		t.Fatalf("snapshot = %+v, want one node-a/vm-1 row", rows)
	}
	rows = cache.Snapshot(base.Add(sched.TelemetryFreshness + time.Nanosecond))
	if len(rows) != 0 {
		t.Fatalf("expired snapshot length = %d, want 0", len(rows))
	}
	if got, ok := cache.LookupOpenConns("vm-1", base.Add(time.Second)); !ok || got != 0 {
		t.Fatalf("fresh open-conns lookup = (%d, %v), want (0, true)", got, ok)
	}
	if _, ok := cache.LookupOpenConns("vm-1", base.Add(sched.TelemetryFreshness+time.Nanosecond)); ok {
		t.Fatal("stale open-conns lookup unexpectedly hit")
	}
	if inflight, receivedAt, ok := cache.LookupInflightRequests("vm-1", base.Add(time.Second)); !ok || inflight != 3 || !receivedAt.Equal(base) {
		t.Fatalf("fresh in-flight lookup = (%d, %v, %v), want (3, %v, true)", inflight, receivedAt, ok, base)
	}
	if _, _, ok := cache.LookupInflightRequests("vm-1", base.Add(sched.TelemetryFreshness+time.Nanosecond)); ok {
		t.Fatal("stale in-flight lookup unexpectedly hit")
	}
	newerReceipt := base.Add(500 * time.Millisecond)
	cache.Replace("node-b", sourceSample, newerReceipt, []sched.NodeTelemetry{{InstanceID: "vm-1", InflightRequests: 1}})
	if inflight, receivedAt, ok := cache.LookupInflightRequests("vm-1", base.Add(time.Second)); !ok || inflight != 1 || !receivedAt.Equal(newerReceipt) {
		t.Fatalf("duplicate in-flight lookup = (%d, %v, %v), want freshest (1, %v, true)", inflight, receivedAt, ok, newerReceipt)
	}
	if summaries, ok := cache.LookupFlowSummaries("vm-1", base.Add(time.Second)); !ok || summaries != nil {
		t.Fatalf("fresh empty flow lookup = (%v, %v), want (nil, true)", summaries, ok)
	}
}

// adr: 127 — persistent node telemetry must retain flow details without
// exposing the cache's backing slice to callers.
func TestNodeTelemetryCacheCopiesFlowSummaries(t *testing.T) {
	cache := sched.NewNodeTelemetryCache()
	now := time.Unix(150, 0)
	rows := []sched.NodeTelemetry{{
		InstanceID: "vm-1",
		FlowSummaries: []flowcount.FlowSummary{{
			InstanceID: "vm-1", Protocol: "tcp", RemoteIP: "203.0.113.10", RemotePort: 443, Count: 1,
		}},
	}}
	cache.Replace("node-a", now, now, rows)
	rows[0].FlowSummaries[0].RemoteIP = "mutated"

	snapshot := cache.Snapshot(now)
	if len(snapshot) != 1 || len(snapshot[0].Telemetry.FlowSummaries) != 1 {
		t.Fatalf("snapshot = %#v, want one flow summary", snapshot)
	}
	if got := snapshot[0].Telemetry.FlowSummaries[0].RemoteIP; got != "203.0.113.10" {
		t.Fatalf("cached remote IP = %q, want original value", got)
	}
	snapshot[0].Telemetry.FlowSummaries[0].RemoteIP = "mutated-again"
	if got := cache.Snapshot(now)[0].Telemetry.FlowSummaries[0].RemoteIP; got != "203.0.113.10" {
		t.Fatalf("cache-backed remote IP = %q after snapshot mutation, want original value", got)
	}
	flowRows, ok := cache.LookupFlowSummaries("vm-1", now)
	if !ok || len(flowRows) != 1 || flowRows[0].RemoteIP != "203.0.113.10" {
		t.Fatalf("flow lookup = (%+v, %v), want one defensive summary", flowRows, ok)
	}
	flowRows[0].RemoteIP = "mutated-by-lookup"
	if got := cache.Snapshot(now)[0].Telemetry.FlowSummaries[0].RemoteIP; got != "203.0.113.10" {
		t.Fatalf("cache-backed remote IP = %q after lookup mutation, want original value", got)
	}
}

func TestNodeUsageCacheRequiresCompleteSnapshot(t *testing.T) {
	cache := sched.NewNodeUsageCache()
	now := time.Unix(200, 0)
	cache.Replace([]string{"a", "b"}, map[string]int64{"a": 10}, now)
	if _, ok := cache.Lookup([]string{"a", "c"}, now); ok {
		t.Fatal("partial cache unexpectedly satisfied a request for an unseen node")
	}
	got, ok := cache.Lookup([]string{"a", "b"}, now.Add(500*time.Millisecond))
	if !ok || got["a"] != 10 || got["b"] != 0 {
		t.Fatalf("complete cache = (%v, %v), want a=10,b=0", got, ok)
	}
	if _, ok := cache.Lookup([]string{"a", "b"}, now.Add(sched.NodeUsageFreshness+time.Nanosecond)); ok {
		t.Fatal("expired usage cache unexpectedly returned a hit")
	}
}

type countingNodeUsageStore struct {
	MemStore    *state.MemStore
	activeCalls int
	bulkCalls   int
	singleCalls int
}

func (s *countingNodeUsageStore) ActiveComputeNodes(ctx context.Context) ([]state.ComputeNode, error) {
	s.activeCalls++
	return s.MemStore.ActiveComputeNodes(ctx)
}

func (s *countingNodeUsageStore) ComputeNodeUsedMB(ctx context.Context, nodeID string) (int64, error) {
	s.singleCalls++
	return s.MemStore.ComputeNodeUsedMB(ctx, nodeID)
}

func (s *countingNodeUsageStore) ComputeNodeUsedMBByNode(ctx context.Context, nodeIDs []string) (map[string]int64, error) {
	s.bulkCalls++
	return s.MemStore.ComputeNodeUsedMBByNode(ctx, nodeIDs)
}

func TestPlacementUsesRegistryAndOneBulkUsageRead(t *testing.T) {
	base := state.NewMemStore()
	store := &countingNodeUsageStore{MemStore: base}
	second, err := base.CreateComputeNode(context.Background(), state.ComputeNode{
		Name:               "node-b",
		TargetURL:          "tcp://10.0.0.2:50051",
		VPCPUs:             8,
		MemMB:              8192,
		MaxConcurrency:     4,
		AdmissionCeilingMB: 4096,
		Active:             true,
	})
	if err != nil {
		t.Fatalf("CreateComputeNode: %v", err)
	}
	nodes, err := base.ActiveComputeNodes(context.Background())
	if err != nil {
		t.Fatalf("ActiveComputeNodes: %v", err)
	}
	engine, err := sched.NewEngine(context.Background(), statetest.NewMem(store), sched.NewNodeLedger(), nil, nil, "", nil)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	engine.WithNodeRegistry(sched.NewNodeRegistry(nodes))
	if _, err := engine.ChoosePlacementLocked(context.Background(), sched.Request{RAMMB: 1}); err != nil {
		t.Fatalf("choosePlacementLocked: %v", err)
	}
	if store.activeCalls != 0 {
		t.Fatalf("ActiveComputeNodes calls = %d, want 0 with registry", store.activeCalls)
	}
	if store.bulkCalls != 1 {
		t.Fatalf("bulk usage calls = %d, want 1", store.bulkCalls)
	}
	if store.singleCalls != 0 {
		t.Fatalf("single usage calls = %d, want 0", store.singleCalls)
	}
	if second.ID == "" {
		t.Fatal("created node has empty id")
	}
}

// Spec §17 G7: an instance in two nodes' fresh reports (a move or a drain)
// reads every flow value from the most recently received row, so the total
// and the inbound count never mix nodes.
func TestNodeTelemetryFlowLookupsReadTheNewestRow(t *testing.T) {
	cache := sched.NewNodeTelemetryCache()
	base := time.Unix(1_000, 0)
	oldIn, newIn := int64(0), int64(3)
	cache.Replace("node-old", base, base, []sched.NodeTelemetry{{InstanceID: "vm-1", OpenConns: 9, OpenInboundConns: &oldIn}})
	cache.Replace("node-new", base.Add(time.Second), base.Add(time.Second), []sched.NodeTelemetry{{InstanceID: "vm-1", OpenConns: 4, OpenInboundConns: &newIn}})
	now := base.Add(2 * time.Second)
	for i := 0; i < 20; i++ { // map order is random; every read must agree
		if got, ok := cache.LookupOpenConns("vm-1", now); !ok || got != 4 {
			t.Fatalf("LookupOpenConns = %d, %v; want the newer node's 4", got, ok)
		}
		if got, found, known := cache.LookupOpenInboundConns("vm-1", now); !found || !known || got != 3 {
			t.Fatalf("LookupOpenInboundConns = %d, %v, %v; want the newer node's 3", got, found, known)
		}
	}
}

// A node that could not read conntrack reports its zero as unavailable: the
// total is a miss (the caller falls back) and the inbound split is unknown.
func TestNodeTelemetryUnavailableOpenConnsIsNotAZero(t *testing.T) {
	cache := sched.NewNodeTelemetryCache()
	base := time.Unix(2_000, 0)
	cache.Replace("node-a", base, base, []sched.NodeTelemetry{{InstanceID: "vm-1", OpenConnsUnavailable: true}})
	if _, ok := cache.LookupOpenConns("vm-1", base); ok {
		t.Fatal("LookupOpenConns on an unavailable row: want a miss")
	}
	if _, found, known := cache.LookupOpenInboundConns("vm-1", base); !found || known {
		t.Fatalf("LookupOpenInboundConns on an unavailable row: found %v known %v, want found and unknown", found, known)
	}
}
