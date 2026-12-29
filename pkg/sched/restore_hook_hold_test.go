// adr: 20261115113000 amendment 2026-12-29 — an after_restore hook that keeps
// rejecting restores holds back the recapture of its snapshot.

package sched_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestRestoreHookHoldFor(t *testing.T) {
	for n, want := range map[int]time.Duration{
		0: 0, 1: 0, 2: 0, 3: 15 * time.Minute, 4: 30 * time.Minute, 5: time.Hour,
		6: 2 * time.Hour, 7: 4 * time.Hour, 8: 6 * time.Hour, 9: 6 * time.Hour, 10000: 6 * time.Hour,
	} {
		if got := sched.RestoreHookHoldFor(n); got != want {
			t.Errorf("hold after %d rejections = %v, want %v", n, got, want)
		}
	}
}

// hookVisits drives an app through visits: a wake, a park, and the refresher.
type hookVisits struct {
	*refreshFixture
	app state.App
	dep state.Deployment
	now time.Time
}

func newHookVisits(t *testing.T) *hookVisits {
	t.Helper()
	f := newRefreshFixture(t)
	// One node, so every wake, park and recapture meets the same snapshot.
	nodes, err := f.store.ListComputeNodes(f.ctx, false)
	if err != nil {
		t.Fatalf("ListComputeNodes: %v", err)
	}
	for _, n := range nodes {
		if n.ID != f.nodeA.ID {
			if err := f.store.SetComputeNodeActive(f.ctx, n.ID, false); err != nil {
				t.Fatalf("SetComputeNodeActive: %v", err)
			}
		}
	}
	v := &hookVisits{refreshFixture: f, now: time.Now()}
	clock := func() time.Time { return v.now }
	f.engine.XSetNow(clock)
	f.refresher.XSetNow(clock)
	var ins state.Instance
	v.app, v.dep, ins = f.usedInstance(t, f.nodeA.ID)
	if err := f.engine.Park(f.ctx, ins.ID); err != nil {
		t.Fatalf("Park: %v", err)
	}
	v.drain(t)
	return v
}

// drain runs the due recaptures and records each capture's snapshot row, as
// imaged does.
func (v *hookVisits) drain(t *testing.T) {
	t.Helper()
	before := v.captures()
	v.refresher.DrainCleanRecaptures(v.ctx)
	if v.captures() != before {
		v.snapshotRow(t)
	}
}

func (v *hookVisits) snapshotRow(t *testing.T) {
	t.Helper()
	row, err := v.store.CreateSnapshot(v.ctx, state.Snapshot{
		DeploymentID: v.dep.ID, Tier: state.SnapshotTierInit, FCVersion: "1.10.0", MemBytes: 256 << 20,
		StorageKey: state.SnapshotCaptureMemKey(v.dep.ID, state.SnapshotTierInit, uuid.NewString()),
	})
	if err != nil {
		t.Fatalf("CreateSnapshot: %v", err)
	}
	if err := v.store.RecordSnapshotOrigin(v.ctx, row.ID, v.nodeA.ID); err != nil {
		t.Fatalf("RecordSnapshotOrigin: %v", err)
	}
}

func (v *hookVisits) visit(t *testing.T) sched.WakeResult {
	t.Helper()
	res, err := v.engine.Wake(v.ctx, v.app.ID, "", "", sched.TriggerGateway)
	if err != nil {
		t.Fatalf("Wake: %v", err)
	}
	if err := v.engine.Park(v.ctx, res.InstanceID); err != nil {
		t.Fatalf("Park: %v", err)
	}
	v.drain(t)
	return res
}

func (v *hookVisits) captures() int {
	_, snaps, _ := v.boots.XBootCounts()
	return snaps
}

// rejectUntilHeld makes the hook reject the free recaptures and one more.
func (v *hookVisits) rejectUntilHeld(t *testing.T) {
	t.Helper()
	v.boots.SetRestoreHookRejects(true)
	for i := 1; i <= api.RestoreHookFreeRecaptures; i++ {
		before := v.captures()
		v.visit(t)
		if got := v.captures() - before; got != 1 {
			t.Fatalf("rejection %d: captures = %d, want an immediate recapture", i, got)
		}
	}
	before := v.captures()
	v.visit(t)
	if got := v.captures() - before; got != 0 {
		t.Fatalf("captures after the last free rejection = %d, want the recapture held", got)
	}
	if n := v.refresher.PendingCleanRecaptures(); n != 1 {
		t.Fatalf("pending recaptures = %d, want the held one", n)
	}
}

// 2026-12-29: an app whose database was deleted answered 503 to every
// after_restore call and got a new snapshot after each visit.
func TestRestoreHookHold_StopsTheRecaptureLoop(t *testing.T) {
	v := newHookVisits(t)
	v.rejectUntilHeld(t)

	before := v.captures()
	for range 5 {
		res := v.visit(t)
		if res.Method != vmmdpb.WakeMethod_WAKE_COLD_BOOT || !res.SnapshotGrace {
			t.Fatalf("held visit: method %v, snapshot grace %v; want a cold boot outside the platform wake SLO", res.Method, res.SnapshotGrace)
		}
	}
	if got := v.captures(); got != before {
		t.Fatalf("captures during the hold = %d, want none", got-before)
	}

	v.now = v.now.Add(api.RestoreHookHoldMin)
	v.drain(t)
	if got := v.captures() - before; got != 1 {
		t.Fatalf("captures after the hold = %d, want 1", got)
	}

	// The next rejection holds for twice as long.
	v.visit(t)
	v.now = v.now.Add(api.RestoreHookHoldMin)
	v.drain(t)
	if got := v.captures() - before; got != 1 {
		t.Fatalf("captures inside the longer hold = %d, want no more", got-1)
	}
}

func TestRestoreHookHold_ASuccessfulRestoreEndsIt(t *testing.T) {
	v := newHookVisits(t)
	v.rejectUntilHeld(t)
	v.now = v.now.Add(api.RestoreHookHoldMin)
	v.drain(t)

	v.boots.SetRestoreHookRejects(false)
	if res := v.visit(t); res.Method != vmmdpb.WakeMethod_WAKE_RESTORE {
		t.Fatalf("method = %v, want a restore", res.Method)
	}
	// The count starts over: the next rejections are recaptured at once.
	v.rejectUntilHeld(t)
}

func TestRestoreHookHold_ChangedVariableEndsIt(t *testing.T) {
	v := newHookVisits(t)
	v.rejectUntilHeld(t)
	before := v.captures()
	if err := v.store.UpsertAppEnv(v.ctx, v.app.AccountID, v.app.ID, "DATABASE_HOST", "db.example.com"); err != nil {
		t.Fatalf("UpsertAppEnv: %v", err)
	}
	v.boots.SetRestoreHookRejects(false)
	if res := v.visit(t); res.Method != vmmdpb.WakeMethod_WAKE_COLD_BOOT {
		t.Fatalf("method = %v, want a cold boot", res.Method)
	}
	if got := v.captures() - before; got != 1 {
		t.Fatalf("captures after the change = %d, want an immediate recapture", got)
	}
	if res := v.visit(t); res.Method != vmmdpb.WakeMethod_WAKE_RESTORE {
		t.Fatalf("method after the recapture = %v, want a restore", res.Method)
	}
}

// A burst restores one snapshot into several instances: one failed attempt.
func TestRestoreHookHold_ABurstCountsOnce(t *testing.T) {
	v := newHookVisits(t)
	started := time.Now()
	if n := v.engine.XRejectRestores(v.dep.ID, started, 8); n != 1 {
		t.Fatalf("rejections after a burst of 8 = %d, want 1", n)
	}
	if n := v.engine.XRejectRestores(v.dep.ID, time.Now().Add(time.Second), 1); n != 2 {
		t.Fatalf("rejections after a later restore = %d, want 2", n)
	}
}

// Inherited secrets are only named in the inputs; the fence covers their
// values.
func TestRestoreHookInputs(t *testing.T) {
	in := state.RuntimeConfigInputs{InheritedSecretKeys: []string{"DATABASE_URL"}, Boundary: time.Unix(1, 0)}
	moved := in
	moved.Boundary = time.Unix(2, 0)
	if sched.RestoreHookInputs("a", in) != sched.RestoreHookInputs("a", moved) {
		t.Error("a moved boundary alone changed the inputs")
	}
	if sched.RestoreHookInputs("a", in) == sched.RestoreHookInputs("b", in) {
		t.Error("a changed inherited secret value kept the inputs")
	}
}

// A held deployment must not displace another one's recapture on its node.
func TestRestoreHookHold_OtherDeploymentKeepsItsRecapture(t *testing.T) {
	v := newHookVisits(t)
	v.rejectUntilHeld(t)
	v.refresher.RequestCleanRecapture(v.app.ID, "other", v.nodeA.ID)
	v.refresher.RequestCleanRecapture(v.app.ID, v.dep.ID, v.nodeA.ID)
	if n := v.refresher.PendingCleanRecaptures(); n != 2 {
		t.Fatalf("pending recaptures = %d, want both deployments'", n)
	}
}

// A request queued on another node is released with the hold.
func TestRestoreHookHold_EndingItReleasesEveryNode(t *testing.T) {
	v := newHookVisits(t)
	v.rejectUntilHeld(t)
	if err := v.store.SetComputeNodeActive(v.ctx, v.nodeB.ID, true); err != nil {
		t.Fatalf("SetComputeNodeActive: %v", err)
	}
	v.refresher.RequestCleanRecapture(v.app.ID, v.dep.ID, v.nodeB.ID)
	if err := v.store.UpsertAppEnv(v.ctx, v.app.AccountID, v.app.ID, "DATABASE_HOST", "db.example.com"); err != nil {
		t.Fatalf("UpsertAppEnv: %v", err)
	}
	v.visit(t)
	if n := v.refresher.PendingCleanRecaptures(); n != 0 {
		t.Fatalf("pending recaptures = %d, want both nodes' released", n)
	}
}

// A hold that ran out leaves the app without a snapshot until the recapture
// finds headroom; those cold boots are still the hook's doing.
func TestRestoreHookHold_GraceLastsUntilTheRecapture(t *testing.T) {
	v := newHookVisits(t)
	v.rejectUntilHeld(t)
	sched.XFillLedger(t, v.refresher, v.nodeA.ID, api.SnapshotRefreshMaxResidencyPercent)
	v.visit(t)
	v.now = v.now.Add(api.RestoreHookHoldMin)
	if res := v.visit(t); res.Method != vmmdpb.WakeMethod_WAKE_COLD_BOOT || !res.SnapshotGrace {
		t.Fatalf("visit after the hold: method %v, snapshot grace %v; want a cold boot outside the platform wake SLO", res.Method, res.SnapshotGrace)
	}
}

// The warm tier captures at the same park, so it waits too.
func TestRestoreHookHold_HoldsWarmCaptures(t *testing.T) {
	v := newHookVisits(t)
	v.rejectUntilHeld(t)
	on, none := true, 0
	if _, err := v.store.UpdateApp(v.ctx, v.app.ID, state.UpdateAppParams{
		SetWarmSnapshotEnabled: true, WarmSnapshotEnabled: &on, SetWarmSnapshotMinMs: true, WarmSnapshotMinMs: &none,
		SetWarmSnapshotMinRequests: true, WarmSnapshotMinRequests: &none,
	}); err != nil {
		t.Fatalf("UpdateApp: %v", err)
	}
	v.snapshotRow(t)
	park := func() int {
		t.Helper()
		before := v.boots.XWarmSnapshots()
		ins, err := v.store.CreateInstanceWithMode(v.ctx, v.app.ID, v.dep.ID, string(state.StateRunning), v.app.RAMMB, v.nodeA.ID, uuid.NewString(), string(state.InstanceModeNormal))
		if err != nil {
			t.Fatal(err)
		}
		if err := v.store.SetInstanceFrameworkReadyAt(v.ctx, ins.ID, time.Now().Add(-time.Minute)); err != nil {
			t.Fatal(err)
		}
		if err := v.engine.Park(v.ctx, ins.ID); err != nil {
			t.Fatalf("Park: %v", err)
		}
		return v.boots.XWarmSnapshots() - before
	}
	if n := park(); n != 0 {
		t.Fatalf("warm captures during the hold = %d, want none", n)
	}
	v.now = v.now.Add(api.RestoreHookHoldMin)
	if n := park(); n != 1 {
		t.Fatalf("warm captures after the hold = %d, want 1", n)
	}
}
