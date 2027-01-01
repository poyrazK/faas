package outbound_test

// adr: 20261223163000 — slice 3: the resolver holds a Free account's AI
// integration to the agent allowance and covers only the oldest one.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/outbound"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPostgresResolverAIAgentAllowance(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	ctx := context.Background()
	store := state.NewPgStore(pool)
	account, err := store.CreateAccount(ctx, fmt.Sprintf("allowance-%s@example.com", uuid.NewString()), api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	offer := func(name string) state.OutboundIntegrationOffer {
		return state.OutboundIntegrationOffer{
			ID: uuid.NewString(), AccountID: account.ID, Name: name, Origin: api.OutboundAIAgentAllowanceOrigin,
			AllowedMethods: []string{http.MethodPost}, AllowedPathPrefixes: []string{"/v1"}, Enabled: true,
			CredentialSource: outbound.CredentialSourceCustomerSealed, OwnerKind: outbound.IntegrationOwnerCustomer,
			AIProvider:    api.OutboundAIProviderAnthropic,
			RequestPolicy: api.OutboundRequestPolicy{RatePerSecond: 5, Burst: 5, MaxInFlight: 10, RequestTimeoutMS: 30_000},
		}
	}
	first, err := store.CreateOutboundIntegration(ctx, offer("first"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.CreateOutboundIntegration(ctx, offer("second"))
	if err != nil {
		t.Fatal(err)
	}
	resolver, err := outbound.NewPostgresResolver(pool)
	if err != nil {
		t.Fatal(err)
	}
	resolve := func(id string) outbound.Integration {
		t.Helper()
		got, err := resolver.Integration(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := resolve(first.ID); got.AIAgentAllowance || got.MaxInFlight != 10 || got.DailyRequestLimit != nil {
		t.Fatalf("on Pro = allowance %v, in flight %d, daily %v", got.AIAgentAllowance, got.MaxInFlight, got.DailyRequestLimit)
	}

	// The account moves down with two AI integrations.
	if _, err := pool.Exec(ctx, `UPDATE accounts SET plan = 'free' WHERE id = $1`, account.ID); err != nil {
		t.Fatal(err)
	}
	if got := resolve(first.ID); !got.AIAgentAllowance || got.MaxInFlight != 2 || got.DailyRequestLimit == nil || *got.DailyRequestLimit != 1_000 {
		t.Fatalf("oldest on Free = allowance %v, in flight %d, daily %v", got.AIAgentAllowance, got.MaxInFlight, got.DailyRequestLimit)
	}
	if got := resolve(second.ID); got.AIAgentAllowance {
		t.Fatal("the newer integration is covered too")
	}
	small := offer("third")
	small.RequestPolicy.MaxInFlight = 2
	if _, err := store.CreateOutboundIntegration(ctx, small); !errors.Is(err, state.ErrOutboundIntegrationLimit) {
		t.Fatalf("another AI integration on Free = %v, want ErrOutboundIntegrationLimit", err)
	}
	plain := offer("plain")
	plain.AIProvider, plain.RequestPolicy.MaxInFlight = "", 2
	if _, err := store.CreateOutboundIntegration(ctx, plain); err != nil {
		t.Fatalf("an ordinary integration on Free = %v", err)
	}
	elsewhere := plain
	elsewhere.ID, elsewhere.Name, elsewhere.Origin = uuid.NewString(), "elsewhere", "https://api.example.com"
	if _, err := store.CreateOutboundIntegration(ctx, elsewhere); err != nil {
		t.Fatal(err)
	}
	claude := state.OutboundAIPolicy{Provider: api.OutboundAIProviderAnthropic}
	if err := store.SetOutboundAIPolicy(ctx, account.ID, plain.ID, claude); !errors.Is(err, state.ErrOutboundIntegrationLimit) {
		t.Fatalf("turning AI on for another integration = %v, want ErrOutboundIntegrationLimit", err)
	}
	if err := store.SetOutboundAIPolicy(ctx, account.ID, second.ID, claude); err != nil {
		t.Fatalf("the policy of an AI integration kept from Pro = %v", err)
	}
	for _, id := range []string{first.ID, second.ID} {
		if err := store.DeleteOutboundIntegration(ctx, account.ID, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SetOutboundAIPolicy(ctx, account.ID, elsewhere.ID, claude); !errors.Is(err, state.ErrOutboundAIAgentOrigin) {
		t.Fatalf("turning AI on for another origin = %v, want ErrOutboundAIAgentOrigin", err)
	}
	if err := store.SetOutboundAIPolicy(ctx, account.ID, uuid.NewString(), claude); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("an unknown integration = %v, want ErrNotFound", err)
	}
	if err := store.SetOutboundAIPolicy(ctx, account.ID, plain.ID, claude); err != nil {
		t.Fatalf("turning AI on for the only one = %v", err)
	}
	if err := store.DeleteOutboundIntegration(ctx, account.ID, plain.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateOutboundIntegration(ctx, small); err != nil {
		t.Fatalf("the first AI integration on Free = %v", err)
	}
}
