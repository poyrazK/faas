package outbound_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/outbound"
	"github.com/onebox-faas/faas/pkg/state"
)

// Local qualification of the two-tenant path from TestAICustomerSpend.
// Only the private pgtest database gets a draft. This does not release
// tenant billing, grant a plan allowance or authorize a customer invoice.
func TestTaskTenantBillingQualification(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	store := state.NewPgStore(pool)
	acct, err := store.CreateAccount(ctx, uuid.NewString()+"@example.invalid", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "task-billing-" + uuid.NewString()[:8], RAMMB: 128})
	if err != nil {
		t.Fatal(err)
	}
	i, err := store.CreateOutboundIntegration(ctx, state.OutboundIntegrationOffer{
		ID: uuid.NewString(), AccountID: acct.ID, Name: "task-cost", Origin: "https://api.example.com",
		AllowedMethods: []string{http.MethodPost}, AllowedPathPrefixes: []string{"/v1"}, Enabled: true,
		CredentialSource: outbound.CredentialSourceCustomerSealed, OwnerKind: outbound.IntegrationOwnerCustomer,
		AIProvider:    api.OutboundAIProviderOpenAI,
		RequestPolicy: api.OutboundRequestPolicy{RatePerSecond: 100, Burst: 20, MaxInFlight: 20, RequestTimeoutMS: 30000},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.BindOutboundIntegration(ctx, acct.ID, app.ID, i.ID); err != nil {
		t.Fatal(err)
	}
	a, _, err := store.CreatePlatformTenant(ctx, acct.ID, "first", "First", 250)
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := store.CreatePlatformTenant(ctx, acct.ID, "second", "Second", 250)
	if err != nil {
		t.Fatal(err)
	}
	capB := int64(40)
	if _, err = store.SetOutboundAICustomerLimit(ctx, acct.ID, i.ID, "ref:second", api.PutOutboundAICustomerLimitRequest{DailyTokenLimit: &capB}); err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Truncate(time.Hour).Add(-time.Hour)
	end := start.Add(3 * time.Hour)
	markup := int64(2000)
	card, err := store.CreatePlatformTenantRateCardVersion(ctx, state.PlatformTenantRateCardInput{
		AccountID: acct.ID, TenantID: a.ID, Currency: "USD", PriceMillicentsPerUnit: 0, EffectiveFrom: start, AIMarkupBasisPoints: &markup})
	if err != nil {
		t.Fatal(err)
	}
	gateway, err := outbound.NewPostgresBackend(pool)
	if err != nil {
		t.Fatal(err)
	}
	call := func(tenant string, allowed bool) {
		t.Helper()
		d, err := gateway.Admit(ctx, outbound.AdmissionSpec{IntegrationID: i.ID, BindingAppID: app.ID, AICustomer: tenant, AIReservedTokens: 40, LeaseTTL: time.Minute, RatePerSecond: 100, Burst: 20, MaxInFlight: 20})
		if err != nil || d.Granted != allowed || (!allowed && d.Reason != outbound.ReasonCustomerDailyTokenLimit) {
			t.Fatalf("admission %+v %v", d, err)
		}
		if !allowed {
			return
		}
		for range 2 {
			if err = gateway.RecordAIUsage(ctx, outbound.AIUsageRecord{IntegrationID: i.ID, Caller: app.ID, PlatformTenantID: tenant, LeaseID: d.LeaseID, Outcome: outbound.AIUsageOutcomeKnown,
				CostMillicents: 72, Usage: outbound.AIUsage{Model: "fixture", Known: true, InputTokens: 30, OutputTokens: 10}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	call(a.ID, true)
	call(a.ID, true)
	call(b.ID, true)
	call(b.ID, false)
	call(a.ID, true)
	for tenant, want := range map[string]int64{a.ID: 216, b.ID: 72} {
		usage, err := store.GetOutboundAICustomerUsage(ctx, acct.ID, i.ID, "", tenant, 10)
		if err != nil || len(usage.Items) != 1 || usage.Items[0].CostMillicents != want {
			t.Fatalf("gateway totals %+v %v", usage, err)
		}
		overview, err := store.Customer360TenantAIUsage(ctx, acct.ID, tenant, start, end)
		if err != nil || len(overview) != 1 || overview[0].CostMillicents != want || overview[0].AppID != app.ID {
			t.Fatalf("customer totals %+v %v", overview, err)
		}
	}
	plan, err := store.PlanPlatformTenantStatement(ctx, acct.ID, a.ID, start, end)
	if err != nil {
		t.Fatal(err)
	}
	draft := state.PlatformTenantStatementInput{AccountID: acct.ID, TenantID: a.ID, PeriodStart: start, PeriodEnd: end, AsOf: time.Now().UTC(), Revision: 1, Currency: "USD"}
	added, err := billing.AddTenantAIStatementLines(&draft, plan.AIUsageDelta, []state.PlatformTenantRateCard{card})
	// Three calls at 72 millicents x 1.20 rounds to 259 once for the line.
	if err != nil || !added || len(draft.Lines) != 1 || draft.AmountMillicents != 259 || draft.BillableUnits != 120 {
		t.Fatalf("markup %+v %v", draft, err)
	}
	if _, created, err := store.CreatePlatformTenantStatement(ctx, draft); err != nil || !created {
		t.Fatalf("draft created=%t err=%v", created, err)
	}
}
