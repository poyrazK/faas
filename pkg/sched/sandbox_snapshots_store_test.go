package sched_test

// adr: 20261128180407 amendment 3 — recorded warm snapshots survive a schedd
// restart once their node confirms them; one not confirmed yet is neither
// used nor captured over; a retired one's objects go after a grace, under
// keys no other capture has, and its row only after them; schedds never both
// capture a slot; and unused, foreign-CPU and orphaned ones are retired.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type warmRow struct {
	agentstore.SandboxWarmSnapshot
	state   string
	changed time.Time
}

// warmStore is agentstore.Store's contract in memory. ahead moves its clock.
type warmStore struct {
	mu    sync.Mutex
	rows  map[string]*warmRow
	ahead time.Duration
}

func (s *warmStore) SandboxWarmSnapshots(_ context.Context, limit int) ([]agentstore.SandboxWarmSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []agentstore.SandboxWarmSnapshot
	for _, r := range s.rows {
		if r.state == "ready" {
			out = append(out, r.SandboxWarmSnapshot)
		}
	}
	slices.SortFunc(out, func(a, b agentstore.SandboxWarmSnapshot) int { return b.LastUsedAt.Compare(a.LastUsedAt) })
	return out[:min(len(out), limit)], nil
}

func (s *warmStore) BeginSandboxWarmSnapshot(_ context.Context, w agentstore.SandboxWarmSnapshot) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.rows {
		if r.SlotID != w.SlotID || r.state == "deleting" {
			continue
		}
		if r.state == "capturing" || r.DriveKey == w.DriveKey {
			return false, nil
		}
		r.state, r.changed = "deleting", time.Now()
	}
	s.rows[w.CaptureID] = &warmRow{SandboxWarmSnapshot: w, state: "capturing", changed: time.Now()}
	return true, nil
}

func (s *warmStore) FinishSandboxWarmSnapshot(_ context.Context, id, fc string, mem int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.rows[id]
	if r == nil || r.state != "capturing" {
		return false, nil
	}
	r.state, r.FCVersion, r.MemBytes, r.LastUsedAt = "ready", fc, mem, time.Now()
	return true, nil
}

func (s *warmStore) RetireSandboxWarmSnapshot(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.rows[id]; r != nil && r.state != "deleting" {
		r.state, r.changed = "deleting", time.Now()
	}
	return nil
}

func (s *warmStore) TouchSandboxWarmSnapshot(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.rows[id]; r != nil {
		r.LastUsedAt = time.Now()
	}
	return nil
}

func (s *warmStore) RetiredSandboxWarmSnapshots(_ context.Context, abandoned, grace time.Duration, limit int) ([]agentstore.SandboxWarmSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().Add(s.ahead)
	var out []agentstore.SandboxWarmSnapshot
	for _, r := range s.rows {
		if r.state == "capturing" && now.Sub(r.changed) > abandoned {
			r.state, r.changed = "deleting", now
		}
		if r.state == "deleting" && now.Sub(r.changed) >= grace && len(out) < limit {
			out = append(out, r.SandboxWarmSnapshot)
		}
	}
	return out, nil
}

func (s *warmStore) DeleteSandboxWarmSnapshot(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.rows[id]; r != nil && r.state == "deleting" {
		delete(s.rows, id)
	}
	return nil
}

func (s *warmStore) count(state string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, r := range s.rows {
		if r.state == state {
			n++
		}
	}
	return n
}

// each edits every row.
func (s *warmStore) each(edit func(*warmRow)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.rows {
		edit(r)
	}
}

// backingRouter answers the backing check per storage key, "current" unless
// told otherwise.
type backingRouter struct {
	*snapRouter
	checkMu   sync.Mutex
	verdicts  map[string]sched.SnapshotBackingVerdict
	checkErr  error
	checked   []string
	deleteErr error
}

func (r *backingRouter) SnapshotBackingCurrent(_ context.Context, node string, snap sched.SnapshotRef, baseKey string) (sched.SnapshotBackingVerdict, string, error) {
	r.checkMu.Lock()
	defer r.checkMu.Unlock()
	r.checked = append(r.checked, snap.StorageKey)
	if r.checkErr != nil {
		return sched.SnapshotBackingUnknown, "", r.checkErr
	}
	if node == "" || snap.VMStateStorageKey == "" || snap.FCVersion == "" || snap.MemBytes == 0 || baseKey == "" {
		return sched.SnapshotBackingStale, "incomplete request", nil
	}
	if v, ok := r.verdicts[snap.StorageKey]; ok {
		return v, "", nil
	}
	return sched.SnapshotBackingCurrent, "", nil
}

func (r *backingRouter) DeleteSandboxSnapshot(ctx context.Context, nodeID string, snap *sched.AgentRunSnapshot) error {
	if r.deleteErr != nil {
		return r.deleteErr
	}
	return r.snapRouter.DeleteSandboxSnapshot(ctx, nodeID, snap)
}

func (r *backingRouter) deletedKeys() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.deleted...)
}

func captureKey(c capture) string {
	return "snap/" + c.namespace + "/captures/" + c.captureID + "/v2/mem"
}

// warmFleet is two agent nodes, their store and the recorded snapshots;
// start is a schedd process.
type warmFleet struct {
	t     *testing.T
	state *state.MemStore
	warm  *warmStore
}

func newWarmFleet(t *testing.T) *warmFleet {
	t.Helper()
	f := &warmFleet{t: t, state: state.NewMemStore(), warm: &warmStore{rows: map[string]*warmRow{}}}
	f.setCPU("cpu-1")
	return f
}

func (f *warmFleet) setCPU(model string) {
	f.t.Helper()
	for _, name := range []string{"agents-1", "agents-2"} {
		if _, err := f.state.UpsertComputeNode(context.Background(), state.ComputeNode{Name: name, TargetURL: "tcp://" + name + ":50051",
			VPCPUs: 20, MemMB: 64000, MaxConcurrency: 200, AdmissionCeilingMB: 47600, VCPUBudget: 40, Active: true, CPUModel: model}); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *warmFleet) start(prewarm ...sched.SandboxPrewarmShape) (*sched.AgentRunner, *backingRouter) {
	f.t.Helper()
	ledger := sched.NewNodeLedger()
	engine, err := sched.NewEngine(context.Background(), f.state, ledger, nil, nil, "", nil)
	if err != nil {
		f.t.Fatal(err)
	}
	router := &backingRouter{snapRouter: &snapRouter{agentRouter: &agentRouter{ledger: ledger}}, verdicts: map[string]sched.SnapshotBackingVerdict{}}
	runner, err := sched.NewAgentRunner(engine, router, sched.AgentRunConfig{BaseKey: "base/agent-base.ext4", LayerKey: "layer/agent.ext4",
		SandboxLayerKey: "base/sandbox-layer-v1-amd64.ext4", Nodes: []string{"agents-1", "agents-2"}, SandboxSnapshots: true,
		SandboxPrewarm: prewarm, SandboxSnapshotStore: f.warm})
	if err != nil {
		f.t.Fatal(err)
	}
	return runner, router
}

// warmShape is the shape of sandboxAdmission's sessions.
var warmShape = sched.SandboxPrewarmShape{RAMMB: 1024, VCPU: 1, Network: api.SandboxNetworkRegistries}

// prewarmed is a fleet whose first schedd captured warmShape on both nodes.
func prewarmed(t *testing.T) (*warmFleet, []capture) {
	t.Helper()
	fleet := newWarmFleet(t)
	runner, router := fleet.start(warmShape)
	if n := runner.PrewarmSandboxesOnce(context.Background()); n != 2 || fleet.warm.count("ready") != 2 {
		t.Fatalf("captured %d, recorded %d; want both nodes", n, fleet.warm.count("ready"))
	}
	return fleet, router.captures()
}

// runSession runs one session and returns the snapshot it was given.
func (f *warmFleet) runSession(runner *sched.AgentRunner, router *backingRouter) *sched.AgentRunSnapshot {
	f.t.Helper()
	if err := runner.RunSandbox(context.Background(), sandboxAdmission(), nil,
		sched.SandboxHooks{Booted: func(context.Context, sched.SandboxBooted) error { return nil }}, make(chan sched.SandboxControl)); err != nil {
		f.t.Fatal(err)
	}
	return router.lastSpec().Snapshot
}

func (f *warmFleet) settle(runner *sched.AgentRunner, wantRestored int, wantPending bool) {
	f.t.Helper()
	if restored, pending := runner.SettleSandboxSnapshots(context.Background()); restored != wantRestored || pending != wantPending {
		f.t.Fatalf("took back %d, pending %v; want %d, %v", restored, pending, wantRestored, wantPending)
	}
}

func TestWarmSandboxSnapshotsSurviveARestart(t *testing.T) {
	fleet, caps := prewarmed(t)
	if caps[0].captureID == caps[1].captureID {
		t.Fatal("two nodes captured one shape under the same objects")
	}
	runner, router := fleet.start(warmShape)
	fleet.settle(runner, 2, false)
	if n := runner.PrewarmSandboxesOnce(context.Background()); n != 0 {
		t.Fatalf("captured %d slots again after the restart", n)
	}
	if fleet.runSession(runner, router) == nil {
		t.Fatal("the first session after a restart cold-booted")
	}
	fleet.settle(runner, 0, false)
	if len(router.checked) != 2 {
		t.Fatalf("held slots were checked again: %v", router.checked)
	}
}

// A Docker shape is recorded as one: a restarted schedd takes back both it
// and the same machine's plain shape.
func TestWarmDockerSnapshotsSurviveARestart(t *testing.T) {
	docker := warmShape
	docker.Docker = true
	fleet := newWarmFleet(t)
	runner, _ := fleet.start(warmShape, docker)
	if n := runner.PrewarmSandboxesOnce(t.Context()); n != 4 || fleet.warm.count("ready") != 4 {
		t.Fatalf("captured %d, recorded %d; want both shapes on both nodes", n, fleet.warm.count("ready"))
	}
	runner, _ = fleet.start(warmShape, docker)
	fleet.settle(runner, 4, false)
	if n := runner.PrewarmSandboxesOnce(t.Context()); n != 0 {
		t.Fatalf("captured %d slots again after the restart", n)
	}
}

// A release that changes the base: the stale snapshot is captured again in
// the same pass, and its own objects, never the new capture's, go later.
func TestStaleWarmSandboxSnapshotsAreCapturedAgain(t *testing.T) {
	ctx := context.Background()
	fleet, caps := prewarmed(t)
	old := captureKey(caps[0])
	runner, router := fleet.start(warmShape)
	router.verdicts[old] = sched.SnapshotBackingStale
	fleet.settle(runner, 1, false)
	if n := runner.PrewarmSandboxesOnce(ctx); n != 1 || router.captures()[0].node != caps[0].node || captureKey(router.captures()[0]) == old {
		t.Fatalf("captured %d: %+v", n, router.captures())
	}
	if n := runner.ReapSandboxSnapshots(ctx); n != 0 {
		t.Fatal("objects were deleted while a session may still be restoring them")
	}
	fleet.warm.ahead = time.Hour
	router.deleteErr = errors.New("object store is away")
	if n := runner.ReapSandboxSnapshots(ctx); n != 0 || fleet.warm.count("deleting") != 1 {
		t.Fatalf("reaped %d, %d rows; want the row kept until its objects go", n, fleet.warm.count("deleting"))
	}
	router.deleteErr = nil
	if n := runner.ReapSandboxSnapshots(ctx); n != 1 || fleet.warm.count("deleting") != 0 || fleet.warm.count("ready") != 2 {
		t.Fatalf("reaped %d, %d ready", n, fleet.warm.count("ready"))
	}
	if keys := router.deletedKeys(); len(keys) != 1 || !strings.Contains(keys[0], old) {
		t.Fatalf("deleted %v, want only %s", keys, old)
	}
}

// A node that does not answer keeps its snapshots: they are not used, and not
// captured over by the prewarm pass that follows or by a cold session.
func TestWarmSandboxSnapshotsWaitForASilentNode(t *testing.T) {
	ctx := context.Background()
	fleet, _ := prewarmed(t)
	runner, router := fleet.start(warmShape)
	router.checkErr = errors.New("node is starting")
	fleet.settle(runner, 0, true)
	if n := runner.PrewarmSandboxesOnce(ctx); n != 0 || len(router.captures()) != 0 || fleet.warm.count("ready") != 2 {
		t.Fatalf("captured %d over unchecked slots, %d records", n, fleet.warm.count("ready"))
	}
	if fleet.runSession(runner, router) != nil {
		t.Fatal("a session was given an unchecked snapshot")
	}
	router.checkErr = nil
	fleet.settle(runner, 2, false)
	if len(router.captures()) != 0 {
		t.Fatal("the cold session captured over a recorded slot")
	}
}

// A failed restore retires its own capture only, and the slot is captured
// again under new keys.
func TestDroppedWarmSandboxSnapshotIsRetired(t *testing.T) {
	fleet, _ := prewarmed(t)
	runner, router := fleet.start(warmShape)
	fleet.settle(runner, 2, false)
	router.failRestore = true
	dropped := fleet.runSession(runner, router)
	if dropped == nil {
		t.Fatal("the session was offered no snapshot")
	}
	for deadline := time.Now().Add(5 * time.Second); fleet.warm.count("ready") != 2; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the slot was not captured again: %d ready", fleet.warm.count("ready"))
		}
	}
	if caps := router.captures(); len(caps) != 1 || captureKey(caps[0]) == dropped.StorageKey || fleet.warm.count("deleting") != 1 {
		t.Fatalf("captures %+v after dropping %s", caps, dropped.StorageKey)
	}
}

// Two schedds: the second captures nothing the first holds, and takes the
// first's captures.
func TestScheddsShareWarmSandboxSnapshots(t *testing.T) {
	fleet, _ := prewarmed(t)
	other, router := fleet.start(warmShape)
	if n := other.PrewarmSandboxesOnce(context.Background()); n != 0 || len(router.captures()) != 0 {
		t.Fatalf("the second schedd captured %d held slots", n)
	}
	fleet.settle(other, 2, false)
	if fleet.runSession(other, router) == nil {
		t.Fatal("the second schedd cold-booted a recorded shape")
	}
}

func TestWarmSandboxSnapshotsRetire(t *testing.T) {
	old := func(r *warmRow) {
		r.LastUsedAt = time.Now().Add(-(api.SandboxWarmSnapshotUnusedDays*24 + 1) * time.Hour)
	}
	for _, tc := range []struct {
		name    string
		listed  bool
		arrange func(*warmFleet)
		ready   int
	}{
		{"unused", false, func(f *warmFleet) { f.warm.each(old) }, 0},
		{"unused but listed", true, func(f *warmFleet) { f.warm.each(old) }, 2},
		{"another CPU", true, func(f *warmFleet) { f.setCPU("cpu-2") }, 0},
		{"a template deleted while schedd was down", false, func(f *warmFleet) {
			f.warm.each(func(r *warmRow) { r.DriveID, r.AccountID = "apps/sbt-0123456789ab", "acct" })
		}, 0},
		{"an unused one of a node that is gone", false, func(f *warmFleet) {
			f.warm.each(func(r *warmRow) { old(r); r.NodeID = "gone" })
		}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			fleet, _ := prewarmed(t)
			tc.arrange(fleet)
			var list []sched.SandboxPrewarmShape
			if tc.listed {
				list = append(list, warmShape)
			}
			runner, router := fleet.start(list...)
			fleet.settle(runner, tc.ready, false)
			if got := fleet.warm.count("ready"); got != tc.ready {
				t.Fatalf("%d ready, want %d", got, tc.ready)
			}
			fleet.warm.ahead = time.Hour
			if n := runner.ReapSandboxSnapshots(ctx); n != 2-tc.ready || len(router.deletedKeys()) != 2-tc.ready {
				t.Fatalf("reaped %d, deleted %v", n, router.deletedKeys())
			}
		})
	}
}

// At the slot bound a new shape takes the place of an idle one, not of a
// shape in use.
func TestFullWarmSandboxSlotsMakeRoom(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		idle time.Duration
		want int
	}{{2 * time.Hour, 2}, {time.Minute, 0}} {
		fleet := newWarmFleet(t)
		nodes, err := fleet.state.ActiveComputeNodes(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for i := range api.SandboxWarmSnapshotsMax {
			id := fmt.Sprintf("%032x", i)
			fleet.warm.rows[id] = &warmRow{state: "ready", SandboxWarmSnapshot: agentstore.SandboxWarmSnapshot{CaptureID: id, SlotID: id,
				NodeID: nodes[0].ID, BaseKey: "base/agent-base.ext4", DriveID: "image-" + id, DriveKey: "image-" + id, VCPU: 1, RAMMB: 512,
				CPUMillicores: 1000, Network: "none", CPUPlatform: "cpu-1", StorageKey: "snap/x/captures/" + id + "/v2/mem",
				VMStateStorageKey: "snap/x/captures/" + id + "/v2/vmstate", FCVersion: "1", MemBytes: 1, LastUsedAt: time.Now().Add(-tc.idle)}}
		}
		runner, _ := fleet.start(warmShape)
		fleet.settle(runner, api.SandboxWarmSnapshotsMax, false)
		if n := runner.PrewarmSandboxesOnce(ctx); n != tc.want || fleet.warm.count("ready") != api.SandboxWarmSnapshotsMax {
			t.Fatalf("idle %s: captured %d, %d ready; want %d captured", tc.idle, n, fleet.warm.count("ready"), tc.want)
		}
	}
}
