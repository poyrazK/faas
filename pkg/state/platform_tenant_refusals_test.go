package state_test

import (
	"context"
	"encoding/json"
	"slices"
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

func TestPlatformTenantUpgradeRefusalsMem(t *testing.T) {
	platformTenantUpgradeRefusals(t, state.NewMemStore(), context.Background())
}

func TestPlatformTenantUpgradeRefusalsPG(t *testing.T) {
	s, pool, ctx := pgStoreAccountCreditsWithPool(t)
	f, now := platformTenantUpgradeRefusals(t, s, ctx)
	// AI limits, which outboundd marks once per integration and day, count
	// too and need no plan.
	day := now.Format(time.DateOnly)
	integration := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO outbound_integrations(id,account_id,name,origin,token_hash,rate_per_second,burst,max_in_flight,
		request_timeout_ms,provider_auth_mode,allowed_methods,allowed_path_prefixes,credential_source,owner_kind,ai_provider)
		VALUES($1,$2,'refusals-ai','https://api.openai.com',decode(repeat('00',32),'hex'),100,20,4,30000,'managed','{POST}','{/v1}',
		'customer_sealed','customer','openai')`, integration, f.account); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"tokens", "cost"} {
		if _, err := pool.Exec(ctx, `INSERT INTO outbound_ai_customer_limit_events
			(integration_id, platform_tenant_id, usage_date, limit_kind, event, created_at) VALUES ($1, $2, $3, $4, 'reached', $5)`,
			integration, f.tenant, day, kind, now); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.PlatformTenantUpgradeRefusals(ctx, f.account, f.tenant, now, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	ai := map[string]int64{}
	for _, r := range got[f.tenant] {
		ai[r.Kind] = r.Refusals
	}
	if ai[state.PlatformTenantRefusalAITokens] != 1 || ai[state.PlatformTenantRefusalAICost] != 1 {
		t.Errorf("AI limits = %+v", got[f.tenant])
	}
}

// adr: 20261223120000 — §3, §5: refusals before the current plan and of a
// feature the customer has now do not count, a suspended customer has none,
// and publishing marks the customer and sends one event.
func platformTenantUpgradeRefusals(t *testing.T, st state.Store, ctx context.Context) (featureFixture, time.Time) {
	f := newFeatureFixture(t, ctx, st)
	rs := st.(state.PlatformTenantRefusalStore)
	now := time.Now().UTC().Truncate(time.Hour)
	started := now.Add(-time.Hour)
	add := func(at time.Time, kind, feature string) {
		t.Helper()
		if err := rs.AddPlatformTenantRefusals(ctx, []state.PlatformTenantRefusal{{AccountID: f.account, TenantID: f.tenant, Day: at,
			Kind: kind, Feature: feature, Refusals: 1, LastRefusedAt: at}}); err != nil {
			t.Fatal(err)
		}
	}
	kinds := func() []string {
		t.Helper()
		all, err := rs.PlatformTenantUpgradeRefusals(ctx, f.account, "", now.AddDate(0, 0, -6), now.Add(time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		one, err := rs.PlatformTenantUpgradeRefusals(ctx, f.account, f.tenant, now.AddDate(0, 0, -6), now.Add(time.Minute))
		if err != nil || len(one[f.tenant]) != len(all[f.tenant]) {
			t.Fatalf("one customer = %+v, %v; account = %+v", one, err, all)
		}
		out := []string{}
		for _, r := range all[f.tenant] {
			out = append(out, r.Kind+"/"+r.Feature)
		}
		return out
	}
	want := func(what string, want ...string) {
		t.Helper()
		if got := kinds(); !slices.Equal(got, want) {
			t.Errorf("%s = %v, want %v", what, got, want)
		}
	}
	add(now, state.PlatformTenantRefusalSpendCap, "")
	want("without a plan", "spend_cap/")
	f.assign(t, f.plan(t, "small", []string{"sso"}).ID, started)
	add(started.Add(-48*time.Hour), state.PlatformTenantRefusalRequestsDay, "")
	add(now, state.PlatformTenantRefusalFeature, "exports")
	add(now, state.PlatformTenantRefusalFeature, "sso") // since added to the plan
	want("on the small plan", "feature/exports", "spend_cap/")

	if _, err := f.features.GrantPlatformTenantFeature(ctx, state.PlatformTenantFeatureGrant{AccountID: f.account, TenantID: f.tenant,
		FeatureKey: "exports", GrantedBy: "test"}); err != nil {
		t.Fatal(err)
	}
	want("granted the feature", "spend_cap/")

	app := json.RawMessage(`{}`)
	if _, _, err := st.(state.EventSubscriptionStore).UpsertEventSubscription(ctx, f.account, f.app, api.CustomerEventSource, "customer.*", app); err != nil {
		t.Fatal(err)
	}
	event := api.CustomerUpgradeSignalEvent{TenantID: f.tenant, Refusals: 1, Days: 1, Kinds: []string{"spend_cap"}, Features: []string{}}
	if err := rs.PublishPlatformTenantUpgradeSignal(ctx, f.account, now, event); err != nil {
		t.Fatal(err)
	}
	if at, err := rs.PlatformTenantUpgradeSignals(ctx, f.account); err != nil || !at[f.tenant].Equal(now) {
		t.Errorf("published = %v, %v", at, err)
	}
	got := drainPlatformEvents(ctx, t, st)
	if len(got) != 1 || got[0].Type != api.CustomerEventUpgradeSignal || got[0].Source != api.CustomerEventSource {
		t.Errorf("events = %+v", got)
	}
	event.TenantID = uuid.NewString()
	wantErr(t, "publish for a deleted customer", rs.PublishPlatformTenantUpgradeSignal(ctx, f.account, now, event), state.ErrNotFound)

	tenants := st.(state.PlatformTenantStore)
	if _, err := tenants.SetPlatformTenantStatus(ctx, f.account, f.tenant, state.PlatformTenantSuspended); err != nil {
		t.Fatal(err)
	}
	want("suspended")
	if _, err := tenants.SetPlatformTenantStatus(ctx, f.account, f.tenant, state.PlatformTenantActive); err != nil {
		t.Fatal(err)
	}
	return f, now
}
