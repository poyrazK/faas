package outbound_test

// adr: 20261218203421 on Postgres: admission reads the AI limits of the
// customer's tenant plan in effect, between the customer's own limit and
// the integration's default, and a plan edit applies at the next call.

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/outbound"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPostgresAICustomerPlanLimits(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	ctx := context.Background()
	store := state.NewPgStore(pool)
	account, err := store.CreateAccount(ctx, fmt.Sprintf("outbound-ai-plan-limits-%s@example.com", uuid.NewString()), api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "ai-plan-limits-" + uuid.NewString()[:8], RAMMB: 128})
	if err != nil {
		t.Fatal(err)
	}
	offer, err := store.CreateOutboundIntegration(ctx, state.OutboundIntegrationOffer{
		ID: uuid.NewString(), AccountID: account.ID, Name: "ai-plan-limits",
		Origin: "https://api.example.com", AllowedMethods: []string{http.MethodPost},
		AllowedPathPrefixes: []string{"/v1"}, Enabled: true,
		CredentialSource: outbound.CredentialSourceCustomerSealed, OwnerKind: outbound.IntegrationOwnerCustomer,
		RequestPolicy: api.OutboundRequestPolicy{RatePerSecond: 100, Burst: 20, MaxInFlight: 20, RequestTimeoutMS: 30_000},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.BindOutboundIntegration(ctx, account.ID, app.ID, offer.ID); err != nil {
		t.Fatal(err)
	}
	perCustomer := int64(60)
	if err := store.SetOutboundAIPolicy(ctx, account.ID, offer.ID, state.OutboundAIPolicy{
		Provider: api.OutboundAIProviderOpenAI, CustomerDailyTokenLimit: &perCustomer,
	}); err != nil {
		t.Fatal(err)
	}
	acme, _, err := store.CreatePlatformTenant(ctx, account.ID, "acme", "Acme", 250)
	if err != nil {
		t.Fatal(err)
	}
	backend, err := outbound.NewPostgresBackend(pool)
	if err != nil {
		t.Fatal(err)
	}
	admit := func() outbound.Decision {
		t.Helper()
		decision, err := backend.Admit(ctx, outbound.AdmissionSpec{IntegrationID: offer.ID, RatePerSecond: 100, Burst: 20, MaxInFlight: 20,
			BindingAppID: app.ID, AICustomer: acme.ID, AIReservedTokens: 1, LeaseTTL: time.Minute})
		if err != nil {
			t.Fatal(err)
		}
		if decision.Granted {
			if err := backend.Release(ctx, offer.ID, decision.LeaseID); err != nil {
				t.Fatal(err)
			}
		}
		return decision
	}
	if _, err := backend.RecordAIUsageAlerts(ctx, outbound.AIUsageRecord{IntegrationID: offer.ID, Caller: app.ID,
		Outcome: outbound.AIUsageOutcomeKnown, PlatformTenantID: acme.ID, CostMillicents: 5,
		Usage: outbound.AIUsage{Model: "gpt-4o", Known: true, InputTokens: 80, OutputTokens: 20}}); err != nil {
		t.Fatal(err)
	}
	// 100 tokens used: past the integration's 60 per customer.
	if d := admit(); d.Granted || d.Reason != outbound.ReasonCustomerDailyTokenLimit {
		t.Fatalf("without a plan = %+v", d)
	}

	// A plan of 200 tokens a day, assigned and in effect.
	planTokens := int64(200)
	plan, err := store.CreatePlatformTenantPlan(ctx, state.PlatformTenantPlan{AccountID: account.ID, Name: "pro", Currency: "USD",
		PriceMillicentsPerUnit: 1, AICustomerDailyTokenLimit: &planTokens})
	if err != nil {
		t.Fatal(err)
	}
	card, err := store.CreatePlatformTenantRateCardVersion(ctx, state.PlatformTenantRateCardInput{AccountID: account.ID, TenantID: acme.ID,
		Currency: "USD", PriceMillicentsPerUnit: 1, EffectiveFrom: time.Now().UTC().Truncate(time.Minute).Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordPlatformTenantPlanAssignment(ctx, state.PlatformTenantPlanAssignment{AccountID: account.ID, TenantID: acme.ID,
		PlanID: plan.ID, RateCardID: card.ID, EffectiveFrom: time.Now().Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if d := admit(); !d.Granted {
		t.Fatalf("under the plan's 200 = %+v", d)
	}
	// A plan edit applies at once, without assigning the plan again.
	lowered := int64(90)
	plan.AICustomerDailyTokenLimit = &lowered
	if _, err := store.UpdatePlatformTenantPlan(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if d := admit(); d.Granted || d.AICustomerLimit == nil || d.AICustomerLimit.Limit != 90 {
		t.Fatalf("after lowering the plan to 90 = %+v (%+v)", d, d.AICustomerLimit)
	}
	// The customer's own limit on the integration wins over the plan.
	own := int64(1_000)
	if _, err := store.SetOutboundAICustomerLimit(ctx, account.ID, offer.ID, acme.ID,
		api.PutOutboundAICustomerLimitRequest{DailyTokenLimit: &own}); err != nil {
		t.Fatal(err)
	}
	if d := admit(); !d.Granted {
		t.Fatalf("under the customer's own 1000 = %+v", d)
	}
}
