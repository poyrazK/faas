// adr: 20261219120000 — a candidate under hosting verification is not a lost
// prime handoff.
package sched_test

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

// TestPrimeRecoveryLeavesAVerifyingCandidateAlone: a deployment that went
// live-bound without a snapshot stays snapshotting while imaged retries its
// public smoke, for longer than the recovery grace. Recovery must not start
// another prime for it: a new attempt would make the activation imaged is
// verifying stale, and it would never be promoted.
func TestPrimeRecoveryLeavesAVerifyingCandidateAlone(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	_, app, dep := sched.SeedApp(t, store, api.PlanHobby, 256, 2)
	if err := store.SetDeploymentRootfs(ctx, dep.ID, "/layers/test.ext4", "layers/test.ext4", 1024); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentSuperseded(ctx, dep.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PrepareDeploymentRollback(ctx, app.ID, dep.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateDeploymentHostingVerification(ctx, dep.ID, state.HostingVerificationUpdate{
		Action: state.HostingVerificationBegin, At: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("begin hosting verification: %v", err)
	}
	engine := sched.XNewEngine(t, store, &sched.FakeVMM{}, &sched.FakeNotifier{}, "1.10.0")
	loop := sched.NewLoop(nil, engine, sched.TestLog()).WithClock(func() time.Time { return time.Now().Add(3 * time.Minute) })
	for range 3 {
		loop.RunPrimeRecovery(ctx)
		loop.WaitPrimes()
	}
	instances, err := store.ListInstancesForApp(ctx, app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(instances) != 0 {
		t.Fatalf("recovery primed a candidate under hosting verification: %+v", instances)
	}
}
