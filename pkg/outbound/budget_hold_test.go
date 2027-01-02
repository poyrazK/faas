package outbound_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/financial"
	"github.com/onebox-faas/faas/pkg/outbound"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20270101150000 slice 2 — a pause_and_ask budget at its limit refuses the
// paid model calls it covers and nothing else. A call to the customer's own
// provider is covered only when the budget counts provider_models.
func TestPostgresBudgetHoldsPaidModelCalls(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	ctx := context.Background()
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	store := state.NewPgStore(pool)
	account, err := store.CreateAccount(ctx, fmt.Sprintf("budget-hold-%s@example.com", uuid.NewString()), api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app := func() state.App {
		t.Helper()
		a, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "budget-hold-" + uuid.NewString()[:8], RAMMB: 128})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	caller, other := app(), app()
	offer, err := store.CreateOutboundIntegration(ctx, state.OutboundIntegrationOffer{
		ID: uuid.NewString(), AccountID: account.ID, Name: "budget-hold", Origin: "https://api.example.com", AllowedMethods: []string{http.MethodPost},
		AllowedPathPrefixes: []string{"/v1"}, Enabled: true, CredentialSource: outbound.CredentialSourceCustomerSealed, OwnerKind: outbound.IntegrationOwnerCustomer,
		RequestPolicy: api.OutboundRequestPolicy{RatePerSecond: 100, Burst: 20, MaxInFlight: 20, RequestTimeoutMS: 30_000},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []state.App{caller, other} {
		if _, err := store.BindOutboundIntegration(ctx, account.ID, a.ID, offer.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SetOutboundAIPolicy(ctx, account.ID, offer.ID, state.OutboundAIPolicy{Provider: api.OutboundAIProviderOpenAI}); err != nil {
		t.Fatal(err)
	}
	backend, err := outbound.NewPostgresBackend(pool)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	spent := int64(1000)
	reached := financial.BudgetEvaluation{PeriodStart: month, PeriodEnd: month.AddDate(0, 1, 0), AsOf: now, EvaluatedAt: now,
		KnownMillicents: &spent, Fresh: true, CoverageComplete: true, Reasons: []string{}}
	both := []string{financial.MeterModels, financial.MeterProviderModels}
	for name, tc := range map[string]struct {
		scope  financial.BudgetScope
		meters []string
		action string
		spec   outbound.AdmissionSpec
		held   bool
	}{
		"account budget":            {financial.BudgetScope{Kind: "account"}, both, "pause_and_ask", outbound.AdmissionSpec{AIReservedTokens: 10}, true},
		"the calling app's budget":  {financial.BudgetScope{Kind: "app", ID: caller.ID}, both, "pause_and_ask", outbound.AdmissionSpec{AIReservedTokens: 10}, true},
		"another app's budget":      {financial.BudgetScope{Kind: "app", ID: other.ID}, both, "pause_and_ask", outbound.AdmissionSpec{AIReservedTokens: 10}, false},
		"own provider not counted":  {financial.BudgetScope{Kind: "account"}, both[:1], "pause_and_ask", outbound.AdmissionSpec{AIReservedTokens: 10}, false},
		"alerts only":               {financial.BudgetScope{Kind: "account"}, both, "notify", outbound.AdmissionSpec{AIReservedTokens: 10}, false},
		"a call that is not for AI": {financial.BudgetScope{Kind: "account"}, both, "pause_and_ask", outbound.AdmissionSpec{}, false},
	} {
		t.Run(name, func(t *testing.T) {
			budget, err := store.CreateFinancialBudget(ctx, account.ID, uuid.NewString(), "test", financial.BudgetSpec{Name: name, Scope: tc.scope, Currency: "USD",
				Meters: tc.meters, Basis: "gross_usage", LimitMillicents: 1000, NotifyMillicents: []int64{}, Mode: "monitored", Action: tc.action,
				ResumeRule: "manual", Enabled: true})
			if err != nil {
				t.Fatal(err)
			}
			if err := store.RecordFinancialBudgetEvaluation(ctx, account.ID, budget.ID, budget.Revision, reached); err != nil {
				t.Fatal(err)
			}
			admit := func() outbound.Decision {
				t.Helper()
				spec := tc.spec
				spec.IntegrationID, spec.BindingAppID = offer.ID, caller.ID
				spec.RatePerSecond, spec.Burst, spec.MaxInFlight, spec.LeaseTTL = 100, 20, 20, time.Minute
				decision, err := backend.Admit(ctx, spec)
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
			if d := admit(); d.Granted == tc.held || tc.held && d.Reason != outbound.ReasonBudgetHeld {
				t.Fatalf("decision = %+v, want held=%v", d, tc.held)
			}
			// A person raises the limit.
			budget.Spec.LimitMillicents = 5000
			if _, err := store.UpdateFinancialBudget(ctx, account.ID, budget.ID, budget.Revision, "test", budget.Spec); err != nil {
				t.Fatal(err)
			}
			if d := admit(); !d.Granted {
				t.Fatalf("still refused after the limit was raised: %+v", d)
			}
		})
	}
}
