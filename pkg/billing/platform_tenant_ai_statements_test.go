package billing

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func ptrInt64(v int64) *int64 { return &v }

// adr: 20261212122309
func TestTenantAIMarkupAtFollowsRequestCards(t *testing.T) {
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	marked := state.PlatformTenantRateCard{ID: "marked", Unit: state.PlatformTenantRateCardUnitRequest,
		EffectiveFrom: start.Add(time.Hour), AIMarkupBasisPoints: ptrInt64(2_000)}
	plain := state.PlatformTenantRateCard{ID: "plain", Unit: state.PlatformTenantRateCardUnitRequest, EffectiveFrom: start.Add(2 * time.Hour)}
	compute := state.PlatformTenantRateCard{ID: "compute", Unit: state.APIConsumerRateCardUnitComputeSecond, EffectiveFrom: start.Add(90 * time.Minute)}
	cards := []state.PlatformTenantRateCard{plain, compute, marked}
	tests := []struct {
		name   string
		at     time.Time
		wantID string
	}{
		{"before any card", start, ""},
		{"marked card in force", start.Add(time.Hour), "marked"},
		{"another unit does not replace it", start.Add(100 * time.Minute), "marked"},
		{"a newer request card without a markup stops AI billing", start.Add(2 * time.Hour), ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			card, ok := TenantAIMarkupAt(cards, tc.at)
			if ok != (tc.wantID != "") || card.ID != tc.wantID {
				t.Fatalf("TenantAIMarkupAt = %q, %v; want %q", card.ID, ok, tc.wantID)
			}
		})
	}
}

// adr: 20261212122309
func TestAddTenantAIStatementLinesRoundsOncePerLine(t *testing.T) {
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	app, integration := uuid.NewString(), uuid.NewString()
	card := state.PlatformTenantRateCard{ID: uuid.NewString(), Unit: state.PlatformTenantRateCardUnitRequest,
		EffectiveFrom: start, AIMarkupBasisPoints: ptrInt64(2_500)}
	in := state.PlatformTenantStatementInput{}
	delta := []state.PlatformTenantAIUsageMinute{
		{AppID: app, IntegrationID: integration, WindowStart: start.Add(time.Minute), Tokens: 100, CostMillicents: 3},
		{AppID: app, IntegrationID: integration, WindowStart: start.Add(5 * time.Minute), Tokens: 50, CostMillicents: 3},
		{IntegrationID: integration, WindowStart: start.Add(2 * time.Minute), Tokens: 7, CostMillicents: 1},
	}
	added, err := AddTenantAIStatementLines(&in, delta, []state.PlatformTenantRateCard{card})
	if err != nil || !added {
		t.Fatalf("AddTenantAIStatementLines = %v, %v", added, err)
	}
	// 6 millicents × 1.25 = 7.5 → 8 once per line, not 4 + 4; 1 × 1.25 → 1.
	if len(in.Lines) != 2 || in.Lines[1].AmountMillicents != 8 || in.Lines[1].BillableUnits != 150 ||
		in.Lines[0].AppID != "" || in.Lines[0].AmountMillicents != 1 {
		t.Fatalf("lines = %+v", in.Lines)
	}
	if got := in.Lines[1].WindowEnd.Sub(in.Lines[1].WindowStart); got != 5*time.Minute {
		t.Fatalf("line window = %v, want 5m", got)
	}
	if in.Currency != api.BillingCurrency || in.AmountMillicents != 9 || in.BillableUnits != 157 || len(in.AICoverage) != 3 {
		t.Fatalf("totals = %s %d %d, coverage %d", in.Currency, in.AmountMillicents, in.BillableUnits, len(in.AICoverage))
	}
	eur := state.PlatformTenantStatementInput{Currency: "EUR"}
	if _, err := AddTenantAIStatementLines(&eur, delta, []state.PlatformTenantRateCard{card}); !errors.Is(err, ErrMixedTenantCurrency) {
		t.Fatalf("EUR revision error = %v, want ErrMixedTenantCurrency", err)
	}
	unbilled := state.PlatformTenantStatementInput{}
	if added, err := AddTenantAIStatementLines(&unbilled, delta, nil); added || err != nil || len(unbilled.AICoverage) != 0 {
		t.Fatalf("without a markup card: added %v, err %v, coverage %d", added, err, len(unbilled.AICoverage))
	}
}

// adr: 20261212122309
func TestTenantAIStatementRevisionsBillOnlyNewUse(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	account, err := store.CreateAccount(ctx, "ai-billing@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	tenant, _, err := store.CreatePlatformTenant(ctx, account.ID, "acme", "Acme", 250)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	card, err := store.CreatePlatformTenantRateCardVersion(ctx, state.PlatformTenantRateCardInput{AccountID: account.ID,
		TenantID: tenant.ID, Currency: "USD", PriceMillicentsPerUnit: 1, EffectiveFrom: start, AIMarkupBasisPoints: ptrInt64(10_000)})
	if err != nil {
		t.Fatal(err)
	}
	app, integration := uuid.NewString(), uuid.NewString()
	store.SeedPlatformTenantAIUsage(account.ID, tenant.ID, state.PlatformTenantAIUsageMinute{AppID: app, IntegrationID: integration,
		WindowStart: start.Add(time.Minute), Tokens: 1_000, CostMillicents: 500})

	draft := func(t *testing.T) state.PlatformTenantStatement {
		t.Helper()
		plan, err := store.PlanPlatformTenantStatement(ctx, account.ID, tenant.ID, start, end)
		if err != nil {
			t.Fatal(err)
		}
		in := state.PlatformTenantStatementInput{AccountID: account.ID, TenantID: tenant.ID, PeriodStart: start, PeriodEnd: end,
			AsOf: time.Now().UTC(), Revision: 1}
		if plan.HasLatest {
			in.Revision, in.PriorStatus = plan.Latest.Revision+1, plan.Latest.Status
		}
		if added, err := AddTenantAIStatementLines(&in, plan.AIUsageDelta, []state.PlatformTenantRateCard{card}); err != nil || !added {
			t.Fatalf("AddTenantAIStatementLines = %v, %v", added, err)
		}
		statement, created, err := store.CreatePlatformTenantStatement(ctx, in)
		if err != nil || !created {
			t.Fatalf("CreatePlatformTenantStatement = %v, %v", created, err)
		}
		if _, _, err := store.FinalizePlatformTenantStatement(ctx, account.ID, tenant.ID, statement.ID); err != nil {
			t.Fatal(err)
		}
		return statement
	}
	first := draft(t)
	if first.AmountMillicents != 1_000 || first.BillableUnits != 1_000 || first.Currency != "USD" ||
		len(first.Lines) != 1 || first.Lines[0].AIIntegrationID != integration || first.Lines[0].PlatformTenantRateCardID != card.ID {
		t.Fatalf("first revision = %+v", first)
	}
	invoice, err := TenantStatementInvoice(first, card)
	if err != nil || len(invoice.Lines) != 1 || !invoice.Lines[0].AI || invoice.Lines[0].Units != 1_000 || invoice.Lines[0].AmountMillicents != 1_000 {
		t.Fatalf("invoice = %+v, %v", invoice, err)
	}

	// Late use of the same minute bills only what arrived since.
	store.SeedPlatformTenantAIUsage(account.ID, tenant.ID, state.PlatformTenantAIUsageMinute{AppID: app, IntegrationID: integration,
		WindowStart: start.Add(time.Minute), Tokens: 10, CostMillicents: 5})
	second := draft(t)
	if second.Revision != 2 || second.AmountMillicents != 10 || second.BillableUnits != 10 {
		t.Fatalf("adjustment = %+v", second)
	}
	plan, err := store.PlanPlatformTenantStatement(ctx, account.ID, tenant.ID, start, end)
	if err != nil || len(plan.AIUsageDelta) != 0 || len(plan.UsageDelta) != 0 {
		t.Fatalf("plan after billing everything = %+v, %v", plan, err)
	}
}

// adr: 20261212122309
func TestTenantAIStatementRejectsTamperedAmount(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	account, err := store.CreateAccount(ctx, "ai-tamper@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	tenant, _, err := store.CreatePlatformTenant(ctx, account.ID, "acme", "Acme", 250)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	card := state.PlatformTenantRateCard{ID: uuid.NewString(), Unit: state.PlatformTenantRateCardUnitRequest,
		EffectiveFrom: start, AIMarkupBasisPoints: ptrInt64(0)}
	in := state.PlatformTenantStatementInput{AccountID: account.ID, TenantID: tenant.ID, PeriodStart: start,
		PeriodEnd: start.AddDate(0, 1, 0), AsOf: time.Now().UTC(), Revision: 1}
	delta := []state.PlatformTenantAIUsageMinute{{IntegrationID: uuid.NewString(), WindowStart: start, Tokens: 10, CostMillicents: 40}}
	if _, err := AddTenantAIStatementLines(&in, delta, []state.PlatformTenantRateCard{card}); err != nil {
		t.Fatal(err)
	}
	in.Lines[0].AmountMillicents++
	in.AmountMillicents++
	if _, _, err := store.CreatePlatformTenantStatement(ctx, in); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("tampered AI line error = %v, want ErrInvalidArgument", err)
	}
}
