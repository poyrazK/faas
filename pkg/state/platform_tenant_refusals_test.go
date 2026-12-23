package state_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPlatformTenantRefusalsMem(t *testing.T) {
	platformTenantRefusals(t, state.NewMemStore(), context.Background())
}

func TestPlatformTenantRefusalsPG(t *testing.T) {
	s, ctx := pgStore(t)
	platformTenantRefusals(t, s, ctx)
}

// adr: 20261223120000 — batches add up per customer, day, kind and feature,
// a customer that no longer exists is skipped, and request budgets reach the
// health score's limit signal as days.
func platformTenantRefusals(t *testing.T, st state.Store, ctx context.Context) {
	acct, err := st.CreateAccount(ctx, "tenant-refusals@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateAccount(ctx, "tenant-refusals-other@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	tenant, _, err := st.(state.PlatformTenantStore).CreatePlatformTenant(ctx, acct.ID, "refused", "Refused", 100)
	if err != nil {
		t.Fatal(err)
	}
	rs := st.(state.PlatformTenantRefusalStore)
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	yesterday := now.AddDate(0, 0, -1)
	row := func(at time.Time, kind, feature string, n int64) state.PlatformTenantRefusal {
		return state.PlatformTenantRefusal{AccountID: acct.ID, TenantID: tenant.ID, Day: at, Kind: kind, Feature: feature,
			Refusals: n, LastRefusedAt: at}
	}
	gone, foreign := row(now, state.PlatformTenantRefusalSpendCap, "", 9), row(now, state.PlatformTenantRefusalSpendCap, "", 9)
	gone.TenantID, foreign.AccountID = uuid.NewString(), other.ID
	for _, batch := range [][]state.PlatformTenantRefusal{
		{row(now, state.PlatformTenantRefusalFeature, "exports", 2), row(now, state.PlatformTenantRefusalFeature, "sso", 1),
			row(now, state.PlatformTenantRefusalRequestsMinute, "", 5), row(now, state.PlatformTenantRefusalRequestsDay, "", 1), gone},
		// A late batch with an older refusal keeps the newest time.
		{row(now.Add(-time.Hour), state.PlatformTenantRefusalFeature, "exports", 3),
			row(yesterday, state.PlatformTenantRefusalRequestsMinute, "", 4), foreign},
		{},
	} {
		if err := rs.AddPlatformTenantRefusals(ctx, batch); err != nil {
			t.Fatal(err)
		}
	}

	got, err := rs.AccountPlatformTenantRefusals(ctx, acct.ID, yesterday)
	if err != nil || len(got) != 1 {
		t.Fatalf("refusals = %+v, %v", got, err)
	}
	today := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	want := []state.PlatformTenantRefusal{
		row(yesterday, state.PlatformTenantRefusalRequestsMinute, "", 4),
		row(now, state.PlatformTenantRefusalFeature, "exports", 5),
		row(now, state.PlatformTenantRefusalFeature, "sso", 1),
		row(now, state.PlatformTenantRefusalRequestsDay, "", 1),
		row(now, state.PlatformTenantRefusalRequestsMinute, "", 5),
	}
	for i := range want {
		want[i].Day = today
	}
	want[0].Day = today.AddDate(0, 0, -1)
	rows := got[tenant.ID]
	if len(rows) != len(want) {
		t.Fatalf("rows = %+v", rows)
	}
	for i := range want {
		if rows[i] != want[i] {
			t.Errorf("row %d = %+v, want %+v", i, rows[i], want[i])
		}
	}
	if got, err := rs.AccountPlatformTenantRefusals(ctx, other.ID, yesterday); err != nil || len(got) != 0 {
		t.Errorf("other account's refusals = %+v, %v", got, err)
	}

	hs := st.(state.PlatformTenantHealthStore)
	signals, err := hs.PlatformTenantHealthSignals(ctx, acct.ID, now, now.Add(-api.CustomerHealthWindow), api.CustomerHealthTrialEndingAhead)
	if err != nil || signals.BudgetRefusalDays[tenant.ID] != 2 {
		t.Errorf("budget refusal days = %v, %v; want 2: both windows on one day are one day", signals.BudgetRefusalDays, err)
	}

	if n, err := rs.PrunePlatformTenantRefusals(ctx, now); err != nil || n != 1 {
		t.Errorf("pruned %d, %v; want yesterday's row", n, err)
	}
	if got, err := rs.AccountPlatformTenantRefusals(ctx, acct.ID, yesterday); err != nil || len(got[tenant.ID]) != 4 {
		t.Errorf("after prune = %+v, %v", got, err)
	}
}
