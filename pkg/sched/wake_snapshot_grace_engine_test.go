package sched_test

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261123170000 amendment 2 — a gateway wake that cold-boots because
// its deployment has no usable snapshot reports snapshot_grace, so the
// gateway keeps it out of the platform wake SLO while the snapshot is made
// again.
func TestWakeReportsSnapshotGraceOnAColdBootAwaitingItsSnapshot(t *testing.T) {
	f := newRefreshFixture(t)
	app, _, ins := f.usedInstance(t, f.nodeA.ID)
	if err := f.store.UpdateInstanceStateToTerminal(f.ctx, ins.ID, string(state.StateStopped), time.Now().UTC()); err != nil {
		t.Fatalf("stop the used instance: %v", err)
	}
	res, err := f.engine.Wake(f.ctx, app.ID, "", "", sched.TriggerGateway)
	if err != nil {
		t.Fatalf("Wake: %v", err)
	}
	if cold, _, _ := f.boots.XBootCounts(); cold != 1 {
		t.Fatalf("cold boots = %d, want the wake to cold-boot", cold)
	}
	if !res.SnapshotGrace {
		t.Fatal("first cold boot without a usable snapshot: SnapshotGrace = false, want true")
	}
}
