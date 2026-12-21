package state_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPlatformTenantHealthEventsMem(t *testing.T) {
	platformTenantHealthEvents(t, state.NewMemStore(), context.Background())
}

func TestPlatformTenantHealthEventsPG(t *testing.T) {
	s, ctx := pgStore(t)
	platformTenantHealthEvents(t, s, ctx)
}

// ADR-20261220191127 §3: a save publishes its events on gregale.customers,
// IDs and codes only; the pass's account reads see the saved score.
func platformTenantHealthEvents(t *testing.T, st state.Store, ctx context.Context) {
	acct, err := st.CreateAccount(ctx, "tenant-health-events@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := st.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "health-events", Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 1, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = st.(state.EventSubscriptionStore).UpsertEventSubscription(ctx, acct.ID, app.ID, api.CustomerEventSource, "customer.*", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	tenant, _, err := st.(state.PlatformTenantStore).CreatePlatformTenant(ctx, acct.ID, "health-events", "Health events", 100)
	if err != nil {
		t.Fatal(err)
	}
	hs := st.(state.PlatformTenantHealthStore)
	now := time.Now().UTC().Truncate(time.Second)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	owner := api.CustomerHealth{Score: 35, Band: api.CustomerHealthCritical, Reasons: []api.CustomerHealthReason{
		{Code: api.CustomerHealthReasonOverdue, Points: 25}}}
	h := state.PlatformTenantHealth{AccountID: acct.ID, TenantID: tenant.ID, Owner: owner, Tenant: owner, ComputedAt: now,
		BandEventDay: &today, Events: []state.PlatformTenantHealthEvent{
			{Type: api.CustomerEventHealthBandChanged, Data: api.CustomerHealthBandChangedEvent{TenantID: tenant.ID,
				Band: api.CustomerHealthCritical, PreviousBand: api.CustomerHealthHealthy, Score: 35, Reasons: []string{api.CustomerHealthReasonOverdue}}},
			{Type: api.CustomerEventHealthDropped, Data: api.CustomerHealthDroppedEvent{TenantID: tenant.ID, Score: 35, FromScore: 90,
				Reasons: []string{api.CustomerHealthReasonOverdue}}},
		}}
	if err := hs.SavePlatformTenantHealth(ctx, h); err != nil {
		t.Fatal(err)
	}
	got := drainPlatformEvents(ctx, t, st)
	if len(got) != 2 || got[0].Type != api.CustomerEventHealthBandChanged || got[1].Type != api.CustomerEventHealthDropped {
		t.Fatalf("events = %+v", got)
	}
	for _, e := range got {
		var data map[string]any
		if err := json.Unmarshal(e.Data, &data); err != nil {
			t.Fatal(err)
		}
		if e.Source != api.CustomerEventSource || e.AccountID != acct.ID || data["tenant_id"] != tenant.ID || data["name"] != nil {
			t.Fatalf("event = %+v, data %v", e, data)
		}
	}

	stored, err := hs.AccountPlatformTenantHealth(ctx, acct.ID)
	if err != nil || len(stored) != 1 || stored[tenant.ID].Owner.Score != 35 || len(stored[tenant.ID].Owner.Reasons) != 1 ||
		stored[tenant.ID].BandEventDay == nil || !stored[tenant.ID].BandEventDay.Equal(today) {
		t.Fatalf("account health = %+v, %v", stored, err)
	}
	days, err := hs.AccountPlatformTenantHealthDays(ctx, acct.ID, now.Add(-24*time.Hour))
	if err != nil || len(days[tenant.ID]) != 1 || days[tenant.ID][0].Score != 35 {
		t.Fatalf("account days = %+v, %v", days, err)
	}
	accounts, err := hs.PlatformTenantHealthAccounts(ctx, "", 10_000)
	if err != nil || !containsString(accounts, acct.ID) {
		t.Fatalf("accounts = %v, %v", accounts, err)
	}
	if after, err := hs.PlatformTenantHealthAccounts(ctx, acct.ID, 10_000); err != nil || containsString(after, acct.ID) {
		t.Fatalf("accounts after itself = %v, %v", after, err)
	}

	release, ok, err := hs.TryAcquireCustomerHealthLock(ctx)
	if err != nil || !ok {
		t.Fatalf("lock = %v, %v", ok, err)
	}
	if _, again, err := hs.TryAcquireCustomerHealthLock(ctx); err != nil || again {
		t.Fatalf("second lock = %v, %v", again, err)
	}
	release(ctx)
	if release2, ok, err := hs.TryAcquireCustomerHealthLock(ctx); err != nil || !ok {
		t.Fatalf("lock after release = %v, %v", ok, err)
	} else {
		release2(ctx)
	}
}

func TestPlatformTenantHealthSignalsMem(t *testing.T) {
	platformTenantHealthSignals(t, state.NewMemStore(), context.Background())
}

func TestPlatformTenantHealthSignalsPG(t *testing.T) {
	s, ctx := pgStore(t)
	platformTenantHealthSignals(t, s, ctx)
}

// A trial ending within the window is a signal; one ending later is not.
func platformTenantHealthSignals(t *testing.T, st state.Store, ctx context.Context) {
	acct, err := st.CreateAccount(ctx, "tenant-health-signals@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	tenants := st.(state.PlatformTenantStore)
	soon, _, err := tenants.CreatePlatformTenant(ctx, acct.ID, "soon", "Soon", 100)
	if err != nil {
		t.Fatal(err)
	}
	later, _, err := tenants.CreatePlatformTenant(ctx, acct.ID, "later", "Later", 100)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Minute)
	trials := st.(state.PlatformTenantTrialStore)
	for id, end := range map[string]time.Time{soon.ID: now.Add(48 * time.Hour), later.ID: now.Add(6 * 24 * time.Hour)} {
		if _, err := trials.PutPlatformTenantTrial(ctx, state.PlatformTenantTrial{AccountID: acct.ID, TenantID: id,
			StartsAt: now.Add(-24 * time.Hour), EndsAt: end}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.(state.PlatformTenantHealthStore).PlatformTenantHealthSignals(ctx, acct.ID, now, now.Add(-api.CustomerHealthWindow),
		api.CustomerHealthTrialEndingAhead)
	if err != nil {
		t.Fatal(err)
	}
	trial, ok := got.TrialsEnding[soon.ID]
	if len(got.TrialsEnding) != 1 || !ok || !trial.EndsAt.Equal(now.Add(48*time.Hour)) || trial.PlanAfter ||
		len(got.OverdueStatements) != 0 || len(got.AILimitRefusals) != 0 {
		t.Fatalf("signals = %+v", got)
	}
}
