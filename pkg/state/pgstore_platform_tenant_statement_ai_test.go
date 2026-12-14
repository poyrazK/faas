package state_test

// adr: 20261212122309 — slice 6: a tenant card's AI markup round-trips, the
// statement plan reads AI use above finalized AI coverage, and an AI-only
// revision is not read as legacy request minutes.

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/state"
)

func TestPgPlatformTenantAIStatementCoverage(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	account, app := seedPgAccountAndApp(t, s, ctx)
	tenant, _, err := s.CreatePlatformTenant(ctx, account.ID, "acme", "Acme", 250)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	markup := int64(1_000)
	card, err := s.CreatePlatformTenantRateCardVersion(ctx, state.PlatformTenantRateCardInput{AccountID: account.ID, TenantID: tenant.ID,
		Currency: "USD", PriceMillicentsPerUnit: 0, EffectiveFrom: start, AIMarkupBasisPoints: &markup})
	if err != nil || card.AIMarkupBasisPoints == nil || *card.AIMarkupBasisPoints != markup {
		t.Fatalf("card = %+v, %v", card, err)
	}
	if _, err := s.CreatePlatformTenantRateCardVersion(ctx, state.PlatformTenantRateCardInput{AccountID: account.ID, TenantID: tenant.ID,
		Currency: "USD", Unit: "compute_second", EffectiveFrom: start.Add(time.Hour), AIMarkupBasisPoints: &markup}); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("markup on a compute card: %v, want ErrInvalidArgument", err)
	}
	integration := uuid.NewString()
	seed := func(t *testing.T, appID any, at time.Time, in, out, cost int64) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO platform_tenant_ai_usage_minutes
			(account_id,platform_tenant_id,integration_id,app_id,window_start,requests,input_tokens,output_tokens,cost_millicents)
			VALUES($1,$2,$3,$4,$5,1,$6,$7,$8)
			ON CONFLICT (account_id,platform_tenant_id,window_start,integration_id,app_id) DO UPDATE SET
			input_tokens = platform_tenant_ai_usage_minutes.input_tokens + EXCLUDED.input_tokens,
			output_tokens = platform_tenant_ai_usage_minutes.output_tokens + EXCLUDED.output_tokens,
			cost_millicents = platform_tenant_ai_usage_minutes.cost_millicents + EXCLUDED.cost_millicents`,
			account.ID, tenant.ID, integration, appID, at, in, out, cost); err != nil {
			t.Fatal(err)
		}
	}
	minute := start.Add(time.Minute)
	seed(t, app.ID, minute, 70, 30, 400)
	seed(t, nil, minute, 1, 1, 0)
	seed(t, app.ID, end, 5, 5, 5) // next month

	plan, err := s.PlanPlatformTenantStatement(ctx, account.ID, tenant.ID, start, end)
	if err != nil || len(plan.AIUsageDelta) != 2 || len(plan.UsageDelta) != 0 {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	external, own := plan.AIUsageDelta[0], plan.AIUsageDelta[1]
	if external.AppID != "" || external.Tokens != 2 || own.AppID != app.ID || own.Tokens != 100 || own.CostMillicents != 400 ||
		!own.WindowStart.Equal(minute) || own.IntegrationID != integration {
		t.Fatalf("AI delta = %+v", plan.AIUsageDelta)
	}
	in := state.PlatformTenantStatementInput{AccountID: account.ID, TenantID: tenant.ID, PeriodStart: start, PeriodEnd: end,
		AsOf: time.Now().UTC(), Revision: 1, Currency: "USD", BillableUnits: 100, AmountMillicents: 440,
		Lines: []state.PlatformTenantStatementLine{{AppID: app.ID, AIIntegrationID: integration, WindowStart: minute,
			WindowEnd: minute.Add(time.Minute), BillableUnits: 100, PlatformTenantRateCardID: card.ID, Currency: "USD", AmountMillicents: 440}},
		AICoverage: []state.PlatformTenantStatementAICoverage{{PlatformTenantAIUsageMinute: own,
			PlatformTenantRateCardID: card.ID, MarkupBasisPoints: markup}}}
	statement, created, err := s.CreatePlatformTenantStatement(ctx, in)
	if err != nil || !created {
		t.Fatalf("create AI-only revision = %v, %v", created, err)
	}
	if _, _, err := s.FinalizePlatformTenantStatement(ctx, account.ID, tenant.ID, statement.ID); err != nil {
		t.Fatal(err)
	}
	stored, err := s.GetPlatformTenantStatement(ctx, account.ID, tenant.ID, statement.ID)
	if err != nil || len(stored.AICoverage) != 1 || stored.AICoverage[0].CostMillicents != 400 || stored.Lines[0].AIIntegrationID != integration {
		t.Fatalf("stored = %+v, %v", stored, err)
	}

	// Billed minutes drop out; late use of the same minute comes back as the difference.
	seed(t, app.ID, minute, 10, 0, 50)
	plan, err = s.PlanPlatformTenantStatement(ctx, account.ID, tenant.ID, start, end)
	if err != nil || len(plan.AIUsageDelta) != 2 || len(plan.UsageDelta) != 0 {
		t.Fatalf("plan after finalizing = %+v, %v", plan, err)
	}
	if late := plan.AIUsageDelta[1]; late.Tokens != 10 || late.CostMillicents != 50 {
		t.Fatalf("late AI delta = %+v", late)
	}
}
