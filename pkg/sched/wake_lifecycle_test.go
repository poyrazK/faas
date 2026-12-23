// spec: §6.3 — a parked app's wake must recheck the owner after boot.
package sched_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

type holdAfterPublicationStore struct {
	MemStore *state.MemStore
}

// Earlier holds are rejected by runtime publication itself. Change the
// owner after that check, just before the coordinator verifies the wake.
func (s *holdAfterPublicationStore) PublishOwnedInstanceRuntime(ctx context.Context, p state.RuntimeInstancePublication) (state.Instance, error) {
	ins, err := s.MemStore.PublishOwnedInstanceRuntime(ctx, p)
	if err != nil {
		return state.Instance{}, err
	}
	_, err = s.MemStore.SetAccountAbuseHold(ctx, p.AccountID, state.AccountAbuseHoldOperator, time.Now())
	return ins, err
}

func TestEnsureWakeOwnerHeldAfterPublication(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	_, app, _ := sched.SeedApp(t, store, api.PlanPro, 256, 5)
	parked := state.AppEvictedCold
	if _, err := store.UpdateApp(ctx, app.ID, state.UpdateAppParams{Status: &parked}); err != nil {
		t.Fatal(err)
	}
	held := statetest.NewMem(&holdAfterPublicationStore{MemStore: store})
	vmm := &sched.FakeVMM{}
	engine := sched.XNewEngine(t, held, vmm, &sched.FakeNotifier{}, "1.10.0")
	out, err := engine.EnsureWake(ctx, app.ID, sched.TriggerGateway)
	var problem *api.Problem
	if out.Instance != nil || !errors.Is(err, sched.ErrPermanentWake) || !errors.As(err, &problem) || problem.Code != api.CodeAccountAbuseHold {
		t.Fatalf("held wake returned instance %v, error %v", out.Instance, err)
	}
	instances, err := store.ListInstancesForApp(ctx, app.ID)
	if err != nil || len(instances) != 1 || instances[0].State != string(state.StateStopped) {
		t.Fatalf("instances = %+v, err = %v, want one stopped instance", instances, err)
	}
	// ADR-361 forbids keeping a restorable snapshot of an abuse-held VM.
	if destroyed, snapshots := *vmm.Destroys(), *vmm.Snapshots(); destroyed != 1 || snapshots != 0 {
		t.Fatalf("destroys = %d, snapshots = %d, want 1 and 0", destroyed, snapshots)
	}
}
