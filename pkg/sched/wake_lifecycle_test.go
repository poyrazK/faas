// spec: §6.3 — a parked app's wake must recheck the owner after boot.
package sched_test

import (
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestEnsureWakeOwnerHeldDuringBoot(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	acct, app, _ := sched.SeedApp(t, store, api.PlanPro, 256, 5)
	parked := state.AppEvictedCold
	if _, err := store.UpdateApp(ctx, app.ID, state.UpdateAppParams{Status: &parked}); err != nil {
		t.Fatal(err)
	}
	vmm := &sched.FakeVMM{}
	vmm.SetColdBootHook(func() {
		if _, err := store.SetAccountAbuseHold(ctx, acct.ID, state.AccountAbuseHoldOperator, time.Now()); err != nil {
			t.Errorf("set hold: %v", err)
		}
	})
	engine := sched.XNewEngine(t, store, vmm, &sched.FakeNotifier{}, "1.10.0")
	out, err := engine.EnsureWake(ctx, app.ID, sched.TriggerGateway)
	var problem *api.Problem
	if out.Instance != nil || !errors.Is(err, sched.ErrPermanentWake) || !errors.As(err, &problem) || problem.Code != api.CodeAccountAbuseHold {
		t.Fatalf("held wake returned instance %v, error %v", out.Instance, err)
	}
	instances, err := store.ListInstancesForApp(ctx, app.ID)
	if err != nil || len(instances) != 1 || instances[0].State != string(state.StateParked) {
		t.Fatalf("instances = %+v, err = %v, want one parked instance", instances, err)
	}
}
