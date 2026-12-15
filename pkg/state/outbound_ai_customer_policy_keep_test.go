package state_test

// adr: 20261212122309 — amendment 8: a policy write that keeps the
// per-customer limits leaves the stored defaults alone, in Postgres and in
// memory; one that sets them replaces them; removing AI handling clears them.

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type customerPolicyKeepStore interface {
	CreateAccount(context.Context, string, api.Plan) (state.Account, error)
	CreateOutboundIntegration(context.Context, state.OutboundIntegrationOffer) (state.OutboundIntegrationOffer, error)
	SetOutboundAIPolicy(context.Context, string, string, state.OutboundAIPolicy) error
	ListOutboundAICustomerLimits(context.Context, string, string) (api.OutboundAICustomerLimits, error)
}

func checkCustomerPolicyKeep(t *testing.T, store customerPolicyKeepStore) {
	t.Helper()
	ctx := context.Background()
	acct, err := store.CreateAccount(ctx, "keep-"+uuid.NewString()+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	offer, err := store.CreateOutboundIntegration(ctx, state.OutboundIntegrationOffer{
		ID: uuid.NewString(), AccountID: acct.ID, Name: "llm", Origin: "https://api.openai.com",
		AllowedMethods: []string{http.MethodPost}, AllowedPathPrefixes: []string{"/v1"}, Enabled: true,
		CredentialSource: "customer_sealed", OwnerKind: "customer",
		RequestPolicy: api.OutboundRequestPolicy{RatePerSecond: 10, Burst: 10, MaxInFlight: 10, RequestTimeoutMS: 30_000},
	})
	if err != nil {
		t.Fatal(err)
	}
	tokens, cost := int64(500), int64(2_000)
	steps := []struct {
		name         string
		policy       state.OutboundAIPolicy
		tokens, cost *int64
	}{
		{"set", state.OutboundAIPolicy{Provider: api.OutboundAIProviderOpenAI, CustomerDailyTokenLimit: &tokens, CustomerDailyCostLimit: &cost}, &tokens, &cost},
		{"keep", state.OutboundAIPolicy{Provider: api.OutboundAIProviderOpenAI, KeepCustomerLimits: true}, &tokens, &cost},
		{"replace", state.OutboundAIPolicy{Provider: api.OutboundAIProviderOpenAI, CustomerDailyTokenLimit: &tokens}, &tokens, nil},
		{"off", state.OutboundAIPolicy{KeepCustomerLimits: true}, nil, nil},
	}
	for _, step := range steps {
		if err := store.SetOutboundAIPolicy(ctx, acct.ID, offer.ID, step.policy); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		got, err := store.ListOutboundAICustomerLimits(ctx, acct.ID, offer.ID)
		if err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if !sameLimit(got.CustomerDailyTokenLimit, step.tokens) || !sameLimit(got.CustomerDailyCostLimitMillicents, step.cost) {
			t.Fatalf("%s: defaults = %v %v", step.name, got.CustomerDailyTokenLimit, got.CustomerDailyCostLimitMillicents)
		}
	}
}

func sameLimit(got, want *int64) bool {
	return (got == nil) == (want == nil) && (got == nil || *got == *want)
}

func TestMemOutboundAICustomerPolicyKeep(t *testing.T) {
	checkCustomerPolicyKeep(t, state.NewMemStore())
}

func TestPgOutboundAICustomerPolicyKeep(t *testing.T) {
	s, _, _ := pgWithPool(t)
	checkCustomerPolicyKeep(t, s)
}
