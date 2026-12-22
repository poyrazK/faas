package sched_test

// adr: 20261128180407 amendment 3 — a restarted schedd takes back the warm
// snapshots its nodes can still restore, deletes the stale ones so prewarm
// captures them again at once, and asks again later about a node that did not
// answer. A slot has no record while its objects are being rewritten, and two
// nodes' captures of one shape never share objects.

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type warmStore struct {
	mu        sync.Mutex
	rows      map[string]agentstore.SandboxWarmSnapshot
	deleteErr error
}

func (s *warmStore) failDeletes(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deleteErr = err
}

func newWarmStore() *warmStore {
	return &warmStore{rows: map[string]agentstore.SandboxWarmSnapshot{}}
}

func (s *warmStore) SandboxWarmSnapshots(_ context.Context, limit int) ([]agentstore.SandboxWarmSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []agentstore.SandboxWarmSnapshot
	for _, r := range s.rows {
		if len(out) < limit {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *warmStore) SaveSandboxWarmSnapshot(_ context.Context, w agentstore.SandboxWarmSnapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows[w.NodeID+w.CaptureID] = w
	return nil
}

func (s *warmStore) DeleteSandboxWarmSnapshot(_ context.Context, nodeID, captureID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deleteErr != nil {
		return s.deleteErr
	}
	delete(s.rows, nodeID+captureID)
	return nil
}

func (s *warmStore) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.rows)
}

// backingRouter answers the backing check per storage key; "current" unless
// told otherwise. onCapture runs while a capture writes its objects.
type backingRouter struct {
	*snapRouter
	verdicts  map[string]sched.SnapshotBackingVerdict
	checkErr  error
	checks    int
	onCapture func()
}

func (r *backingRouter) SnapshotBackingCurrent(_ context.Context, _ string, snap sched.SnapshotRef, baseKey string) (sched.SnapshotBackingVerdict, string, error) {
	r.checks++
	if r.checkErr != nil {
		return sched.SnapshotBackingUnknown, "", r.checkErr
	}
	if snap.StorageKey == "" || snap.VMStateStorageKey == "" || snap.FCVersion == "" || baseKey != "base/agent-base.ext4" {
		return sched.SnapshotBackingStale, "incomplete request", nil
	}
	if v, ok := r.verdicts[snap.StorageKey]; ok {
		return v, "", nil
	}
	return sched.SnapshotBackingCurrent, "", nil
}

func (r *backingRouter) CaptureSandboxSnapshot(ctx context.Context, nodeID string, spec sched.SandboxSpec, namespace, captureID string) (*sched.AgentRunSnapshot, error) {
	if r.onCapture != nil {
		r.onCapture()
	}
	return r.snapRouter.CaptureSandboxSnapshot(ctx, nodeID, spec, namespace, captureID)
}

// warmFleet is two agent nodes and their store; start is a schedd process.
type warmFleet struct {
	t     *testing.T
	state *state.MemStore
	warm  *warmStore
}

func newWarmFleet(t *testing.T) *warmFleet {
	t.Helper()
	store := state.NewMemStore()
	for _, name := range []string{"agents-1", "agents-2"} {
		if _, err := store.UpsertComputeNode(context.Background(), state.ComputeNode{Name: name, TargetURL: "tcp://" + name + ":50051",
			VPCPUs: 20, MemMB: 64000, MaxConcurrency: 200, AdmissionCeilingMB: 47600, VCPUBudget: 40, Active: true}); err != nil {
			t.Fatal(err)
		}
	}
	return &warmFleet{t: t, state: store, warm: newWarmStore()}
}

func (f *warmFleet) start() (*sched.AgentRunner, *backingRouter) {
	f.t.Helper()
	ledger := sched.NewNodeLedger()
	engine, err := sched.NewEngine(context.Background(), f.state, ledger, nil, nil, "", nil)
	if err != nil {
		f.t.Fatal(err)
	}
	router := &backingRouter{snapRouter: &snapRouter{agentRouter: &agentRouter{ledger: ledger}}, verdicts: map[string]sched.SnapshotBackingVerdict{}}
	runner, err := sched.NewAgentRunner(engine, router, sched.AgentRunConfig{BaseKey: "base/agent-base.ext4", LayerKey: "layer/agent.ext4",
		SandboxLayerKey: "base/sandbox-layer-v1-amd64.ext4", Nodes: []string{"agents-1", "agents-2"}, SandboxSnapshots: true,
		SandboxPrewarm:       []sched.SandboxPrewarmShape{{RAMMB: 1024, VCPU: 1, Network: api.SandboxNetworkRegistries}},
		SandboxSnapshotStore: f.warm})
	if err != nil {
		f.t.Fatal(err)
	}
	return runner, router
}

// runSession runs one session of the prewarmed shape and reports whether it
// was given a snapshot.
func (f *warmFleet) runSession(runner *sched.AgentRunner, router *backingRouter) bool {
	f.t.Helper()
	if err := runner.RunSandbox(context.Background(), sandboxAdmission(), nil,
		sched.SandboxHooks{Booted: func(context.Context, sched.SandboxBooted) error { return nil }}, make(chan sched.SandboxControl)); err != nil {
		f.t.Fatal(err)
	}
	return router.lastSpec().Snapshot != nil
}

func TestWarmSandboxSnapshotsSurviveARestart(t *testing.T) {
	ctx := context.Background()
	fleet := newWarmFleet(t)
	runner, router := fleet.start()
	router.onCapture = func() {
		if n := fleet.warm.count(); n > len(router.captures()) {
			t.Errorf("%d records while capture %d writes", n, len(router.captures()))
		}
	}
	if n := runner.PrewarmSandboxesOnce(ctx); n != 2 || fleet.warm.count() != 2 {
		t.Fatalf("captured %d, recorded %d; want both nodes", n, fleet.warm.count())
	}
	if caps := router.captures(); caps[0].captureID == caps[1].captureID {
		t.Fatal("two nodes captured one shape under the same objects")
	}

	runner, router = fleet.start()
	if restored, pending := runner.RestoreSandboxSnapshotSlots(ctx); restored != 2 || pending {
		t.Fatalf("restored %d, pending %v", restored, pending)
	}
	if n := runner.PrewarmSandboxesOnce(ctx); n != 0 {
		t.Fatalf("captured %d slots again after the restart", n)
	}
	if !fleet.runSession(runner, router) {
		t.Fatal("the first session after a restart cold-booted")
	}
	if restored, _ := runner.RestoreSandboxSnapshotSlots(ctx); restored != 0 || router.checks != 2 {
		t.Fatalf("held slots were checked again: restored %d, %d checks", restored, router.checks)
	}
}

func TestStaleWarmSandboxSnapshotsAreCapturedAgain(t *testing.T) {
	ctx := context.Background()
	fleet := newWarmFleet(t)
	runner, router := fleet.start()
	runner.PrewarmSandboxesOnce(ctx)
	stale := router.captures()[0]
	key := "snap/" + stale.namespace + "/captures/" + stale.captureID + "/v2/mem"

	runner, router = fleet.start()
	router.verdicts[key] = sched.SnapshotBackingStale
	if restored, pending := runner.RestoreSandboxSnapshotSlots(ctx); restored != 1 || pending {
		t.Fatalf("restored %d, pending %v", restored, pending)
	}
	if fleet.warm.count() != 1 || len(router.deleted) != 1 {
		t.Fatalf("%d records and deleted objects %v; want the stale slot gone", fleet.warm.count(), router.deleted)
	}
	if n := runner.PrewarmSandboxesOnce(ctx); n != 1 || router.captures()[0].node != stale.node || fleet.warm.count() != 2 {
		t.Fatalf("captured %d (%+v), %d records", n, router.captures(), fleet.warm.count())
	}
}

func TestWarmSandboxSnapshotsWaitForASilentNode(t *testing.T) {
	ctx := context.Background()
	fleet := newWarmFleet(t)
	runner, _ := fleet.start()
	runner.PrewarmSandboxesOnce(ctx)

	runner, router := fleet.start()
	router.checkErr = errors.New("node is starting")
	if restored, pending := runner.RestoreSandboxSnapshotSlots(ctx); restored != 0 || !pending || fleet.warm.count() != 2 {
		t.Fatalf("restored %d, pending %v, %d records", restored, pending, fleet.warm.count())
	}
	router.checkErr = nil
	if restored, pending := runner.RestoreSandboxSnapshotSlots(ctx); restored != 2 || pending {
		t.Fatalf("restored %d, pending %v once the nodes answered", restored, pending)
	}
}

// A session that cold-boots despite a snapshot drops the slot's record too,
// and a slot whose old record cannot be deleted is not captured over.
func TestDroppedWarmSandboxSnapshotIsForgotten(t *testing.T) {
	ctx := context.Background()
	fleet := newWarmFleet(t)
	runner, router := fleet.start()
	runner.PrewarmSandboxesOnce(ctx)
	fleet.warm.failDeletes(errors.New("database is away"))
	router.failRestore = true
	before := len(router.captures())
	if !fleet.runSession(runner, router) {
		t.Fatal("the session was offered no snapshot")
	}
	if n := runner.PrewarmSandboxesOnce(ctx); n != 0 || len(router.captures()) != before {
		t.Fatalf("captured over a recorded slot: %d", n)
	}
	// The cold session's own capture may still be giving up its claim.
	fleet.warm.failDeletes(nil)
	for deadline := time.Now().Add(5 * time.Second); len(router.captures()) == before; {
		if time.Now().After(deadline) {
			t.Fatal("the slot was never captured again")
		}
		runner.PrewarmSandboxesOnce(ctx)
	}
	if n := len(router.captures()); n != before+1 {
		t.Fatalf("%d captures of one dropped slot", n-before)
	}
}
