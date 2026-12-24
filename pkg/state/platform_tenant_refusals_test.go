package state_test

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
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
		return state.PlatformTenantRefusal{AccountID: acct.ID, TenantID: tenant.ID, Day: at, Kind: kind, Features: strings.Fields(feature),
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
		if len(rows[i].Features) == 0 {
			rows[i].Features = []string{} // as strings.Fields
		}
		if !reflect.DeepEqual(rows[i], want[i]) {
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
	// The next plan has started. Tokens: refused under it by the limit it
	// set. Cost: marked by an outboundd that does not record these.
	at := now.Add(3 * time.Minute)
	if _, err := pool.Exec(ctx, `INSERT INTO outbound_ai_customer_limit_events
		(integration_id, platform_tenant_id, usage_date, limit_kind, event, created_at, last_refused_at, from_plan)
		VALUES ($1, $2, $3, 'tokens', 'reached', $4, $5, true), ($1, $2, $3, 'cost', 'reached', $5, NULL, NULL)`,
		integration, f.tenant, day, now, at); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE outbound_integrations SET ai_customer_daily_token_limit = 70 WHERE id = $1`, integration); err != nil {
		t.Fatal(err)
	}
	got, err := s.PlatformTenantUpgradeRefusals(ctx, f.account, f.tenant, now, at)
	if err != nil {
		t.Fatal(err)
	}
	ai := map[string]state.PlatformTenantRefusal{}
	for _, r := range got[f.tenant] {
		ai[r.Kind] = r
	}
	tokens, cost := ai[state.PlatformTenantRefusalAITokens], ai[state.PlatformTenantRefusalAICost]
	if len(ai) != 2 || tokens.Refusals != 1 || !tokens.PlanLimit || tokens.DefaultLimit != 70 || !tokens.LastRefusedAt.Equal(at) ||
		cost.Refusals != 1 || cost.PlanLimit || cost.DefaultLimit != 0 {
		t.Errorf("AI limits = %+v", got[f.tenant])
	}
}

// adr: 20261223120000 — §3, §5: refusals before the current plan and of a
// feature the customer has now do not count, a suspended customer has none,
// and publishing marks the customer and sends one event.
func platformTenantUpgradeRefusals(t *testing.T, st state.Store, ctx context.Context) (featureFixture, time.Time) {
	f := newFeatureFixture(t, ctx, st)
	rs := st.(state.PlatformTenantRefusalStore)
	// Yesterday noon: every time below falls on one UTC day.
	now := time.Now().UTC().Truncate(24 * time.Hour).Add(-12 * time.Hour)
	started := now.Add(-time.Hour)
	add := func(at time.Time, kind, feature string) {
		t.Helper()
		if err := rs.AddPlatformTenantRefusals(ctx, []state.PlatformTenantRefusal{{AccountID: f.account, TenantID: f.tenant, Day: at,
			Kind: kind, Features: strings.Fields(feature), Refusals: 1, LastRefusedAt: at}}); err != nil {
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
			out = append(out, fmt.Sprintf("%s/%s=%d", r.Kind, strings.Join(r.Features, "+"), r.Refusals))
		}
		return out
	}
	want := func(what string, want ...string) {
		t.Helper()
		if got := kinds(); !slices.Equal(got, want) {
			t.Errorf("%s = %v, want %v", what, got, want)
		}
	}
	add(started.Add(-2*time.Second), state.PlatformTenantRefusalSpendCap, "")
	add(started.Add(-time.Second), state.PlatformTenantRefusalSpendCap, "")
	want("without a plan", "spend_cap/=2")
	small := f.plan(t, "small", []string{"sso"}).ID
	f.assign(t, small, started)
	add(started.Add(-48*time.Hour), state.PlatformTenantRefusalRequestsDay, "")
	add(now, state.PlatformTenantRefusalFeature, "exports")
	add(now, state.PlatformTenantRefusalFeature, "sso") // since added to the plan
	add(now, state.PlatformTenantRefusalFeature, "exports sso")
	want("since the plan started", "feature/exports=2")
	// One spend cap refusal under this plan, on the same day, does not bring
	// back the two before it.
	add(started, state.PlatformTenantRefusalSpendCap, "")
	want("on the small plan", "feature/exports=2", "spend_cap/=1")

	if _, err := f.features.GrantPlatformTenantFeature(ctx, state.PlatformTenantFeatureGrant{AccountID: f.account, TenantID: f.tenant,
		FeatureKey: "exports", GrantedBy: "test"}); err != nil {
		t.Fatal(err)
	}
	want("granted the feature", "spend_cap/=1")
	add(now, state.PlatformTenantRefusalFeature, "exports reports")
	want("lacking one of two features", "feature/reports=1", "spend_cap/=1")

	app := json.RawMessage(`{}`)
	if _, _, err := st.(state.EventSubscriptionStore).UpsertEventSubscription(ctx, f.account, f.app, api.CustomerEventSource, "customer.*", app); err != nil {
		t.Fatal(err)
	}
	event := api.CustomerUpgradeSignalEvent{TenantID: f.tenant, Refusals: 1, Days: 1, Kinds: []string{"spend_cap"}, Features: []string{}}
	mark := state.PlatformTenantUpgradeMark{PublishedAt: now, RefusedThrough: now.Add(30 * time.Second)}
	if err := rs.PublishPlatformTenantUpgradeSignal(ctx, f.account, mark, event); err != nil {
		t.Fatal(err)
	}
	if at, err := rs.PlatformTenantUpgradeSignals(ctx, f.account); err != nil || at[f.tenant] != mark {
		t.Errorf("published = %v, %v", at, err)
	}
	got := drainPlatformEvents(ctx, t, st)
	if len(got) != 1 || got[0].Type != api.CustomerEventUpgradeSignal || got[0].Source != api.CustomerEventSource {
		t.Errorf("events = %+v", got)
	}
	event.TenantID = uuid.NewString()
	wantErr(t, "publish for a deleted customer", rs.PublishPlatformTenantUpgradeSignal(ctx, f.account, mark, event), state.ErrNotFound)

	tenants := st.(state.PlatformTenantStore)
	if _, err := tenants.SetPlatformTenantStatus(ctx, f.account, f.tenant, state.PlatformTenantSuspended); err != nil {
		t.Fatal(err)
	}
	want("suspended")
	if _, err := tenants.SetPlatformTenantStatus(ctx, f.account, f.tenant, state.PlatformTenantActive); err != nil {
		t.Fatal(err)
	}
	// PlatformTenantUpgradeRefusals reads at now plus a minute.
	f.assign(t, small, now.Add(2*time.Minute))
	want("about to change plan")
	return f, now
}
