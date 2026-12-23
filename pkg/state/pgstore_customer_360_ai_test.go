package state_test

// adr: 20261212122309 — Customer 360 reads a tenant's AI gateway usage per
// integration and app inside the window, and every tenant's totals for the
// ranked list.

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPgCustomer360AIUsage(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	account, app := seedPgAccountAndApp(t, s, ctx)
	integration, err := s.CreateOutboundIntegration(ctx, state.OutboundIntegrationOffer{
		ID: uuid.NewString(), AccountID: account.ID, Name: "anthropic", Origin: "https://api.anthropic.com",
		AllowedMethods: []string{"POST"}, AllowedPathPrefixes: []string{"/v1"}, Enabled: true,
		CredentialSource: "customer_sealed", OwnerKind: "customer",
		RequestPolicy: api.OutboundRequestPolicy{RatePerSecond: 10, Burst: 10, MaxInFlight: 10, RequestTimeoutMS: 30_000},
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Hour)
	start := now.Add(-3 * time.Hour)
	tenant, other := uuid.NewString(), uuid.NewString()
	for _, row := range []struct {
		tenant string
		app    any
		at     time.Time
		req    int64
		cost   int64
	}{
		{tenant, app.ID, start, 3, 300}, {tenant, app.ID, start.Add(time.Minute), 2, 200},
		{tenant, nil, start, 1, 900},                     // external caller, most expensive
		{tenant, app.ID, start.Add(-time.Hour), 9, 9999}, // before the window
		{other, app.ID, start, 4, 50},
	} {
		if _, err := pool.Exec(ctx, `INSERT INTO platform_tenant_ai_usage_minutes
			(account_id,platform_tenant_id,integration_id,app_id,window_start,requests,error_requests,input_tokens,output_tokens,cached_input_tokens,cache_write_tokens,cost_millicents)
			VALUES($1,$2,$3,$4,$5,$6,1,10,5,2,1,$7)`, account.ID, row.tenant, integration.ID, row.app, row.at, row.req, row.cost); err != nil {
			t.Fatal(err)
		}
	}
	usage, err := s.Customer360TenantAIUsage(ctx, account.ID, tenant, start, now)
	want := []state.Customer360AIUsage{
		{IntegrationID: integration.ID, IntegrationName: "anthropic", Requests: 1, ErrorRequests: 1, InputTokens: 10, OutputTokens: 5,
			CachedInputTokens: 2, CacheWriteTokens: 1, CostMillicents: 900},
		{IntegrationID: integration.ID, IntegrationName: "anthropic", AppID: app.ID, Requests: 5, ErrorRequests: 2, InputTokens: 20,
			OutputTokens: 10, CachedInputTokens: 4, CacheWriteTokens: 2, CostMillicents: 500},
	}
	if err != nil || len(usage) != len(want) || usage[0] != want[0] || usage[1] != want[1] {
		t.Fatalf("tenant AI usage = %+v, %v", usage, err)
	}
	totals, err := s.Customer360AccountAIUsage(ctx, account.ID, start, now)
	if err != nil || len(totals) != 2 || totals[tenant] != (state.Customer360AITotals{Tokens: 45, CostMillicents: 1400}) ||
		totals[other] != (state.Customer360AITotals{Tokens: 15, CostMillicents: 50}) {
		t.Fatalf("account AI totals = %+v, %v", totals, err)
	}
	if _, err := s.Customer360TenantAIUsage(ctx, account.ID, tenant, now, start); err == nil {
		t.Fatal("inverted window accepted")
	}
}
