package meter_test

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/meter"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261109153000 — the spend alert reads what the month is billed,
// egress included, not the compute overage alone.
func TestMonthToDateSpendCountsLiveEgress(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	acct := makeBillableAccount(t, ctx, store, api.PlanHobby)
	now := time.Now().UTC()
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	// The plan's whole compute allowance (no compute overage) and 2 GiB of
	// egress, two cents past Hobby's allowance in the test provider.
	if err := store.AppendUsage(ctx, acct.ID, "app", "instance", monthStart, api.IncludedMBSeconds(api.PlanHobby), 0, 0, 0, 2<<30, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	electEgressOverage(t, ctx, store, acct.ID)
	completeUsageThrough(t, ctx, store, now)

	compute, err := store.CurrentMonthOverageCents(ctx, acct.ID)
	if err != nil || compute != 0 {
		t.Fatalf("compute overage = %d, %v; want 0", compute, err)
	}
	provider := &combinedOverageProvider{recordingEgressProvider: recordingEgressProvider{mode: billing.MeterDeliveryLive}}
	got, err := meter.MonthToDateSpendCents(ctx, store, provider, acct, now)
	if err != nil {
		t.Fatal(err)
	}
	if got != 2 {
		t.Fatalf("month spend = %d cents, want the 2 cents of egress", got)
	}
	if got, err := meter.MonthToDateSpendCents(ctx, store, nil, acct, now); err != nil || got != 0 {
		t.Fatalf("month spend without a provider = %d, %v; want 0", got, err)
	}
}

// adr: 20261122132055 §8 amendment 2 — the month's spend and the spend cap
// count the delivered live paused sandbox storage charge, a part cent as a
// whole one; shadow rows and pending reservations are not spend.
func TestMonthToDateSpendCountsSandboxStorage(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	acct := makeBillableAccount(t, ctx, store, api.PlanPro)
	now := time.Now().UTC()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	for _, p := range []state.SandboxStorageBillingProgress{
		{Provider: "polar", AccountID: acct.ID, PeriodStart: month, Mode: state.ObjectStorageDeliveryLive, DeliveredMillicents: 4001, PendingMillicents: 9000},
		{Provider: "polar", AccountID: acct.ID, PeriodStart: month, Mode: state.ObjectStorageDeliveryShadow, DeliveredMillicents: 90000},
	} {
		if _, err := store.SaveSandboxStorageBillingProgress(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := meter.SpendCapSandboxStorageCents(ctx, store, acct.ID, now); err != nil || got != 5 {
		t.Fatalf("sandbox storage spend = %d, %v; want 5 cents (4001 millicents rounded up)", got, err)
	}
	completeUsageThrough(t, ctx, store, now)
	if got, err := meter.MonthToDateSpendCents(ctx, store, nil, acct, now); err != nil || got != 5 {
		t.Fatalf("month spend = %d, %v; want the 5 cents of sandbox storage", got, err)
	}
}
