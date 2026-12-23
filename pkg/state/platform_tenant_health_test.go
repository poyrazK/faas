package state_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPlatformTenantHealthMem(t *testing.T) {
	platformTenantHealth(t, state.NewMemStore(), context.Background())
}

func TestPlatformTenantHealthPG(t *testing.T) {
	s, ctx := pgStore(t)
	platformTenantHealth(t, s, ctx)
}

// ADR-20261220191127 §2: the current score round-trips with both views,
// event days survive a save that leaves them nil, each UTC day keeps its
// latest score, and another account reads nothing.
func platformTenantHealth(t *testing.T, st state.Store, ctx context.Context) {
	acct, err := st.CreateAccount(ctx, "tenant-health@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	tenant, _, err := st.(state.PlatformTenantStore).CreatePlatformTenant(ctx, acct.ID, "health", "Health", 100)
	if err != nil {
		t.Fatal(err)
	}
	hs := st.(state.PlatformTenantHealthStore)
	if _, err := hs.PlatformTenantHealth(ctx, acct.ID, tenant.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("health before the first score = %v, want ErrNotFound", err)
	}
	day1 := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	eventDay := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	drop := int64(60)
	first := state.PlatformTenantHealth{AccountID: acct.ID, TenantID: tenant.ID, ComputedAt: day1, BandEventDay: &eventDay,
		PublishedBand: api.CustomerHealthAtRisk,
		Owner: api.CustomerHealth{Score: 55, Band: api.CustomerHealthAtRisk, Reasons: []api.CustomerHealthReason{
			{Code: api.CustomerHealthReasonUsageDown, Points: 30, Observed: &drop},
			{Code: api.CustomerHealthReasonNegativeMargin, Points: 15, Private: true}}},
		Tenant: api.CustomerHealth{Score: 70, Band: api.CustomerHealthHealthy, Reasons: []api.CustomerHealthReason{
			{Code: api.CustomerHealthReasonUsageDown, Points: 30, Observed: &drop}}}}
	if err := hs.SavePlatformTenantHealth(ctx, first); err != nil {
		t.Fatal(err)
	}
	got, err := hs.PlatformTenantHealth(ctx, acct.ID, tenant.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Owner.Score != 55 || got.Owner.Band != api.CustomerHealthAtRisk || len(got.Owner.Reasons) != 2 || !got.Owner.Reasons[1].Private ||
		got.Owner.Reasons[0].Observed == nil || *got.Owner.Reasons[0].Observed != 60 ||
		got.Tenant.Score != 70 || len(got.Tenant.Reasons) != 1 || !got.ComputedAt.Equal(day1) ||
		got.BandEventDay == nil || !got.BandEventDay.Equal(eventDay) || got.DropEventDay != nil ||
		got.PublishedBand != api.CustomerHealthAtRisk {
		t.Fatalf("health = %+v", got)
	}

	// Later the same day: the day's point takes the latest score, and the
	// event day and published band are kept.
	later := first
	later.ComputedAt, later.BandEventDay, later.PublishedBand = day1.Add(5*time.Hour), nil, ""
	later.Owner = api.CustomerHealth{Score: 35, Band: api.CustomerHealthCritical, Reasons: []api.CustomerHealthReason{}}
	if err := hs.SavePlatformTenantHealth(ctx, later); err != nil {
		t.Fatal(err)
	}
	if got, _ = hs.PlatformTenantHealth(ctx, acct.ID, tenant.ID); got.Owner.Score != 35 || got.BandEventDay == nil || !got.BandEventDay.Equal(eventDay) ||
		got.PublishedBand != api.CustomerHealthAtRisk {
		t.Fatalf("after a later save health = %+v", got)
	}
	next := later
	next.ComputedAt = day1.Add(24 * time.Hour)
	next.Owner = api.CustomerHealth{Score: 90, Band: api.CustomerHealthHealthy, Reasons: []api.CustomerHealthReason{}}
	if err := hs.SavePlatformTenantHealth(ctx, next); err != nil {
		t.Fatal(err)
	}
	days, err := hs.PlatformTenantHealthDays(ctx, acct.ID, tenant.ID, day1.Add(-48*time.Hour))
	if err != nil || len(days) != 2 || days[0].Score != 35 || days[1].Score != 90 || !days[0].Day.Equal(eventDay) {
		t.Fatalf("days = %+v, %v", days, err)
	}
	if days, _ := hs.PlatformTenantHealthDays(ctx, acct.ID, tenant.ID, day1.Add(24*time.Hour)); len(days) != 1 {
		t.Fatalf("days since the second day = %+v", days)
	}

	other, err := st.CreateAccount(ctx, "tenant-health-other@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hs.PlatformTenantHealth(ctx, other.ID, tenant.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("another account read the health: %v", err)
	}
	if days, _ := hs.PlatformTenantHealthDays(ctx, other.ID, tenant.ID, day1.Add(-48*time.Hour)); len(days) != 0 {
		t.Fatalf("another account read the days: %+v", days)
	}

	if n, err := hs.PrunePlatformTenantHealthDays(ctx, day1.Add(24*time.Hour)); err != nil || n != 1 {
		t.Fatalf("prune = %d, %v", n, err)
	}
}
