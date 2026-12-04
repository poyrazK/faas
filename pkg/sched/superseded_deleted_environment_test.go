// adr: 198 — a superseded revision stops serving; its hot instances release
// their serving slots instead of waiting for the idle timeout.
// spec: §6 — schedd owns the instance state machine, one owner per app.

package sched_test

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

// goneEnvironmentStore fails the runtime scaling read of one deployment, as
// the read fails once that deployment's environment branch is deleted.
type goneEnvironmentStore struct {
	MemStore   *state.MemStore
	deployment *string
}

func (s goneEnvironmentStore) RuntimeScalingStateForDeployment(ctx context.Context, accountID, appID, deploymentID string) (state.RuntimeScalingState, error) {
	if deploymentID == *s.deployment {
		return state.RuntimeScalingState{}, state.ErrConflict
	}
	return s.MemStore.RuntimeScalingStateForDeployment(ctx, accountID, appID, deploymentID)
}

// TestRunReaperDrainsSupersededRevisionOfDeletedEnvironment reproduces prod
// 2026-12-02: deleting an environment branch superseded its deployment, but
// the reaper resolved the deployment's runtime policy before checking it was
// superseded. With the environment gone that read failed (state: conflict),
// the instance was marked policy-unavailable, and it stayed running on every
// tick. A superseded deployment needs no policy: its instances drain.
func TestRunReaperDrainsSupersededRevisionOfDeletedEnvironment(t *testing.T) {
	mem := state.NewMemStore()
	_, app, _ := sched.SeedApp(t, mem, api.PlanFree, 128, 1)
	var gone string
	store := statetest.NewMem(goneEnvironmentStore{MemStore: mem, deployment: &gone})
	vmm := &sched.FakeVMM{}
	e := sched.XNewEngine(t, store, vmm, &sched.FakeNotifier{}, "1.10.0")
	gone, instanceID := supersedeHotRevision(t, mem, e, app)

	// Inside the Free idle timeout: idleness alone would keep it resident.
	now := time.Now().Add(time.Second)
	loop := sched.NewLoop(nil, e, sched.TestLog()).WithClock(func() time.Time { return now })
	loop.RunReaper(context.Background())

	if got := instanceState(t, mem, instanceID); got != string(state.StateParked) {
		t.Fatalf("instance state after reaper = %q, want parked", got)
	}
}
