// adr: 20261122132055 §8 amendment 2 — paused sandbox storage and object
// storage are stepped under one overage cap, each reserving the other's live
// charge so they never spend the same headroom.
package billing

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestSandboxAndObjectStorageShareTheOverageCap(t *testing.T) {
	ctx := t.Context()
	period := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	store := state.NewMemStore()
	acct, err := store.CreateAccount(ctx, "sbx-cap@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	// No compute or egress: the 10-cent cap is 10000 millicents for storage.
	store.SetOverageCapCentsForTest(acct.ID, 10)
	save := func(p state.SandboxStorageBillingProgress) {
		t.Helper()
		if _, err := store.SaveSandboxStorageBillingProgress(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.SaveObjectStorageBillingProgress(ctx, state.ObjectStorageBillingProgress{Provider: "polar", AccountID: acct.ID,
		PeriodStart: period, Mode: state.ObjectStorageDeliveryLive, DeliveredMillicents: 3000, PendingMillicents: 1000}); err != nil {
		t.Fatal(err)
	}
	// Shadow and last month's sandbox rows reserve nothing.
	save(state.SandboxStorageBillingProgress{Provider: "polar", AccountID: acct.ID, PeriodStart: period,
		Mode: state.ObjectStorageDeliveryShadow, DeliveredMillicents: 50000})
	save(state.SandboxStorageBillingProgress{Provider: "polar", AccountID: acct.ID, PeriodStart: period.AddDate(0, -1, 0),
		Mode: state.ObjectStorageDeliveryLive, DeliveredMillicents: 50000})

	end := period.AddDate(0, 1, 0)
	// Sandbox storage keeps clear of object storage's delivered and pending
	// 4000: 6000 is left of 10000.
	if got, err := SandboxStorageChargeWithinCap(ctx, store, nil, acct, period, end, 9000); err != nil || got != 6000 {
		t.Fatalf("sandbox charge within cap = %d (%v), want 6000", got, err)
	}
	if got, err := SandboxStorageChargeWithinCap(ctx, store, nil, acct, period, end, 5000); err != nil || got != 5000 {
		t.Fatalf("sandbox charge under the cap = %d (%v), want it in full", got, err)
	}

	// Object storage keeps clear of sandbox storage's live 2500.
	save(state.SandboxStorageBillingProgress{Provider: "polar", AccountID: acct.ID, PeriodStart: period,
		Mode: state.ObjectStorageDeliveryLive, DeliveredMillicents: 2000, PendingMillicents: 500})
	if got, err := objectStorageChargeWithinCap(ctx, store, nil, acct, period, end, 9000); err != nil || got != 7500 {
		t.Fatalf("object storage charge within cap = %d (%v), want 7500", got, err)
	}
}
