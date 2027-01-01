package outbound_test

// adr: 20261212122309 — Postgres resolves X-Gregale-AI-Customer to an
// active tenant of the account, and settlement writes the per-customer day
// and minute rollups and the request log's tenant.

import (
	"context"
	"errors"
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

func TestPostgresAICustomerUsage(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	ctx := context.Background()
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	store := state.NewPgStore(pool)
	account, err := store.CreateAccount(ctx, fmt.Sprintf("outbound-ai-customers-%s@example.com", uuid.NewString()), api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	other, err := store.CreateAccount(ctx, fmt.Sprintf("outbound-ai-customers-%s@example.com", uuid.NewString()), api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "ai-customers-" + uuid.NewString()[:8], RAMMB: 128})
	if err != nil {
		t.Fatal(err)
	}
	offer, err := store.CreateOutboundIntegration(ctx, state.OutboundIntegrationOffer{
		ID: uuid.NewString(), AccountID: account.ID, Name: "ai-customers",
		Origin: "https://api.example.com", AllowedMethods: []string{http.MethodPost},
		AllowedPathPrefixes: []string{"/v1"}, Enabled: true,
		CredentialSource: outbound.CredentialSourceCustomerSealed, OwnerKind: outbound.IntegrationOwnerCustomer,
		RequestPolicy: api.OutboundRequestPolicy{RatePerSecond: 100, Burst: 20, MaxInFlight: 20, RequestTimeoutMS: 30_000},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetOutboundAIPolicy(ctx, account.ID, offer.ID, state.OutboundAIPolicy{
		Provider: api.OutboundAIProviderOpenAI, RequestLogEnabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	acme, _, err := store.CreatePlatformTenant(ctx, account.ID, "acme", "Acme", 250)
	if err != nil {
		t.Fatal(err)
	}
	foreign, _, err := store.CreatePlatformTenant(ctx, other.ID, "acme", "Other Acme", 250)
	if err != nil {
		t.Fatal(err)
	}
	backend, err := outbound.NewPostgresBackend(pool)
	if err != nil {
		t.Fatal(err)
	}
	for _, customer := range []string{"ref:acme", acme.ID} {
		if got, err := backend.ResolveAICustomer(ctx, account.ID, customer); err != nil || got != acme.ID {
			t.Fatalf("resolve %q = %q, %v", customer, got, err)
		}
	}
	for _, customer := range []string{"ref:nobody", foreign.ID, uuid.NewString(), "not-a-customer"} {
		if _, err := backend.ResolveAICustomer(ctx, account.ID, customer); !errors.Is(err, outbound.ErrAICustomerUnknown) {
			t.Fatalf("resolve %q = %v", customer, err)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE platform_tenants SET status = 'suspended' WHERE id = $1`, foreign.ID); err != nil {
		t.Fatal(err)
	}
	suspended, _, err := store.CreatePlatformTenant(ctx, account.ID, "gone", "Gone", 250)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE platform_tenants SET status = 'suspended' WHERE id = $1`, suspended.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.ResolveAICustomer(ctx, account.ID, "ref:gone"); !errors.Is(err, outbound.ErrAICustomerUnknown) {
		t.Fatalf("a suspended tenant resolved: %v", err)
	}
	settle := func(caller string, input int64, cost int64) {
		t.Helper()
		if _, err := backend.RecordAIUsageAlerts(ctx, outbound.AIUsageRecord{IntegrationID: offer.ID, Caller: caller,
			Outcome: outbound.AIUsageOutcomeKnown, PlatformTenantID: acme.ID, CostMillicents: cost,
			Usage: outbound.AIUsage{Model: "gpt-4o", Known: true, InputTokens: input, CachedInputTokens: 4, OutputTokens: 10},
			Log:   &outbound.AIRequestLog{Status: http.StatusOK, DurationMS: 12, Attempts: 1}}); err != nil {
			t.Fatal(err)
		}
	}
	settle(app.ID, 40, 7)
	settle(app.ID, 20, 3)
	settle(outbound.AIUsageCallerRuns, 5, 1)
	usage, err := store.GetOutboundAICustomerUsage(ctx, account.ID, offer.ID, "", "", 10)
	if err != nil || usage.TrackedCustomers != 1 || len(usage.Items) != 1 || usage.Items[0].PlatformTenantID != acme.ID ||
		usage.Items[0].ExternalRef != "acme" || usage.Items[0].Name != "Acme" || usage.Items[0].Requests != 3 ||
		usage.Items[0].InputTokens != 65 || usage.Items[0].OutputTokens != 30 || usage.Items[0].CachedInputTokens != 12 ||
		usage.Items[0].CostMillicents != 11 {
		t.Fatalf("per-customer usage = %+v, %v", usage, err)
	}
	if one, err := store.GetOutboundAICustomerUsage(ctx, account.ID, offer.ID, "", "ref:acme", 10); err != nil || len(one.Items) != 1 {
		t.Fatalf("by ref = %+v, %v", one, err)
	}
	if none, err := store.GetOutboundAICustomerUsage(ctx, account.ID, offer.ID, "", "ref:gone", 10); err != nil || len(none.Items) != 0 {
		t.Fatalf("a customer with no usage = %+v, %v", none, err)
	}
	if _, err := store.GetOutboundAICustomerUsage(ctx, other.ID, offer.ID, "", "", 10); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("another account read the usage: %v", err)
	}
	if _, err := store.GetOutboundAICustomerUsage(ctx, account.ID, offer.ID, "2001-01-01", "", 10); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("a day outside the retention = %v", err)
	}
	// Two minute rows: the app's (both calls in one minute unless the test
	// straddles one) and the external caller's, with no app.
	var appCalls, externalCalls, cost int64
	if err := pool.QueryRow(ctx, `
		SELECT COALESCE(sum(requests) FILTER (WHERE app_id = $3), 0), COALESCE(sum(requests) FILTER (WHERE app_id IS NULL), 0),
		       COALESCE(sum(cost_millicents), 0)
		  FROM platform_tenant_ai_usage_minutes
		 WHERE account_id = $1 AND platform_tenant_id = $2 AND integration_id = $4`,
		account.ID, acme.ID, app.ID, offer.ID).Scan(&appCalls, &externalCalls, &cost); err != nil {
		t.Fatal(err)
	}
	if appCalls != 2 || externalCalls != 1 || cost != 11 {
		t.Fatalf("minute rows: app %d external %d cost %d", appCalls, externalCalls, cost)
	}
	var logged int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM outbound_ai_request_log WHERE integration_id = $1 AND platform_tenant_id = $2`,
		offer.ID, acme.ID).Scan(&logged); err != nil || logged != 3 {
		t.Fatalf("request log tenant rows = %d, %v", logged, err)
	}
	// adr: 20261222164500 — an agent run's call counts toward the
	// customer's day, but not toward the minute rows statements bill.
	if _, err := backend.RecordAIUsageAlerts(ctx, outbound.AIUsageRecord{IntegrationID: offer.ID, Caller: outbound.AIUsageCallerRuns,
		Outcome: outbound.AIUsageOutcomeKnown, PlatformTenantID: acme.ID, AgentRun: true, CostMillicents: 100,
		Usage: outbound.AIUsage{Model: "gpt-4o", Known: true, InputTokens: 1000, OutputTokens: 10}}); err != nil {
		t.Fatal(err)
	}
	var dayCost, minuteCost int64
	if err := pool.QueryRow(ctx, `
		SELECT (SELECT sum(cost_millicents) FROM outbound_ai_customer_usage_daily WHERE integration_id = $1 AND platform_tenant_id = $2)::bigint,
		       (SELECT sum(cost_millicents) FROM platform_tenant_ai_usage_minutes WHERE integration_id = $1 AND platform_tenant_id = $2)::bigint`,
		offer.ID, acme.ID).Scan(&dayCost, &minuteCost); err != nil || dayCost != 111 || minuteCost != 11 {
		t.Fatalf("after a run's call: day %d, minutes %d, %v", dayCost, minuteCost, err)
	}
	if _, err := backend.PruneAIUsage(ctx); err != nil {
		t.Fatal(err)
	}
}
