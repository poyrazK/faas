package outbound_test

// adr: 20261218233807 — the resolver loads an AI binding's context opt-in
// with the binding, and removing the binding removes the opt-in.

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/outbound"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPostgresResolverLoadsBindingContext(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	ctx := context.Background()
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	store := state.NewPgStore(pool)
	account, err := store.CreateAccount(ctx, fmt.Sprintf("outbound-ctx-%s@example.com", uuid.NewString()), api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "ctx-" + uuid.NewString()[:8], RAMMB: 128})
	if err != nil {
		t.Fatal(err)
	}
	offer, err := store.CreateOutboundIntegration(ctx, state.OutboundIntegrationOffer{
		ID: uuid.NewString(), AccountID: account.ID, Name: "ai-ctx",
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
	if err := store.SetOutboundAIPolicy(ctx, account.ID, offer.ID, state.OutboundAIPolicy{Provider: api.OutboundAIProviderOpenAI}); err != nil {
		t.Fatal(err)
	}
	resolver, err := outbound.NewPostgresResolver(pool)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := resolver.Integration(ctx, offer.ID); err != nil || len(got.BindingContexts) != 0 {
		t.Fatalf("before opting in: %+v, %v", got.BindingContexts, err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO agent_context_bindings (app_id, integration_id, account_id, package, version)
		VALUES ($1, $2, $3, 'frontend', 2)`, app.ID, offer.ID, account.ID); err != nil {
		t.Fatal(err)
	}
	got, err := resolver.Integration(ctx, offer.ID)
	if err != nil || got.BindingContexts[app.ID] != (outbound.BindingContext{Package: "frontend", Version: 2}) {
		t.Fatalf("after opting in: %+v, %v", got.BindingContexts, err)
	}
	if err := store.UnbindOutboundIntegration(ctx, account.ID, app.ID, offer.ID); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_context_bindings WHERE app_id = $1`, app.ID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("opt-ins left after unbinding = %d, %v", left, err)
	}
}
