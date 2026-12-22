package state_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

// checkPlatformTenantPlanChanges runs the ADR-20261219084814 store
// contract: ranks are unique per account, a tenant has one pending change,
// a new change cancels it, and a due change is claimed once per lease.
func checkPlatformTenantPlanChanges(t *testing.T, ctx context.Context, st state.Store, accountID string) {
	t.Helper()
	plans := st.(state.PlatformTenantPlanStore)
	changes := st.(state.PlatformTenantPlanChangeStore)
	rank := func(n int) *int { return &n }
	small, err := plans.CreatePlatformTenantPlan(ctx, state.PlatformTenantPlan{AccountID: accountID, Name: "small", Currency: "USD", SelfServeRank: rank(1)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := plans.CreatePlatformTenantPlan(ctx, state.PlatformTenantPlan{AccountID: accountID, Name: "dup", Currency: "USD", SelfServeRank: rank(1)}); !errors.Is(err, state.ErrPlatformTenantPlanRankTaken) {
		t.Fatalf("duplicate rank = %v", err)
	}
	if _, err := plans.CreatePlatformTenantPlan(ctx, state.PlatformTenantPlan{AccountID: accountID, Name: "fee", Currency: "USD", SelfServeRank: rank(3),
		BaseFeeMillicentsPerMonth: 100}); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("ranked fee without proration = %v", err)
	}
	if got, err := plans.GetPlatformTenantPlan(ctx, accountID, small.ID); err != nil || got.SelfServeRank == nil || *got.SelfServeRank != 1 {
		t.Fatalf("ranked plan = %+v, %v", got, err)
	}
	tenant, _, err := st.(state.PlatformTenantStore).CreatePlatformTenant(ctx, accountID, "changes", "Changes", 100)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	due := now.Add(time.Hour)
	down := state.PlatformTenantPlanChange{AccountID: accountID, TenantID: tenant.ID, PlanID: small.ID,
		Kind: state.PlatformTenantPlanChangeDowngrade, Via: state.PlatformTenantPlanChangeViaAPI, EffectiveAt: due}
	first, err := changes.RecordPlatformTenantPlanChange(ctx, down)
	if err != nil || first.Status != state.PlatformTenantPlanChangePending {
		t.Fatalf("downgrade = %+v, %v", first, err)
	}
	second, err := changes.RecordPlatformTenantPlanChange(ctx, down)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := changes.PendingPlatformTenantPlanChange(ctx, accountID, tenant.ID)
	if err != nil || pending.ID != second.ID {
		t.Fatalf("pending = %+v, %v; want the second", pending, err)
	}
	if n, err := changes.CountPlatformTenantPlanChangesSince(ctx, accountID, tenant.ID, now.Add(-time.Minute)); err != nil || n != 2 {
		t.Fatalf("count = %d, %v", n, err)
	}
	if _, err := changes.ClaimDuePlatformTenantPlanChange(ctx, now, time.Minute); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("claim before due = %v", err)
	}
	claimed, err := changes.ClaimDuePlatformTenantPlanChange(ctx, due, time.Minute)
	if err != nil || claimed.ID != second.ID {
		t.Fatalf("claim = %+v, %v", claimed, err)
	}
	if _, err := changes.ClaimDuePlatformTenantPlanChange(ctx, due, time.Minute); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("claim inside the lease = %v", err)
	}
	if err := changes.ResolvePlatformTenantPlanChange(ctx, claimed.ID, state.PlatformTenantPlanChangeApplied); err != nil {
		t.Fatal(err)
	}
	if err := changes.ResolvePlatformTenantPlanChange(ctx, claimed.ID, state.PlatformTenantPlanChangeApplied); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("second resolve = %v", err)
	}
	if _, err := changes.PendingPlatformTenantPlanChange(ctx, accountID, tenant.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("pending after resolve = %v", err)
	}
	if _, err := changes.RecordPlatformTenantPlanChange(ctx, down); err != nil {
		t.Fatal(err)
	}
	if err := changes.CancelPendingPlatformTenantPlanChange(ctx, accountID, tenant.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := changes.PendingPlatformTenantPlanChange(ctx, accountID, tenant.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("pending after cancel = %v", err)
	}
	up := down
	up.Kind, up.EffectiveAt = state.PlatformTenantPlanChangeUpgrade, now
	if got, err := changes.RecordPlatformTenantPlanChange(ctx, up); err != nil || got.Status != state.PlatformTenantPlanChangeApplied {
		t.Fatalf("upgrade = %+v, %v", got, err)
	}
}

// adr: 20261219084814
func TestMemStorePlatformTenantPlanChanges(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	accountID, _ := seedConsumerKeyAccountApp(t, ctx, store)
	checkPlatformTenantPlanChanges(t, ctx, store, accountID)
}

// adr: 20261219084814
func TestPgStorePlatformTenantPlanChanges(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)
	accountID, _ := seedConsumerKeyAccountApp(t, ctx, store)
	checkPlatformTenantPlanChanges(t, ctx, store, accountID)
}
