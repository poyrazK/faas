package outbound_test

// adr: 20261212122309 — slice 4 on Postgres: the integration's
// per-customer limits and a customer's own replace each other, live
// reservations count against the customer, and apid's store caps and
// scopes the overrides.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/outbound"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPostgresAICustomerDailyLimits(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	ctx := context.Background()
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	store := state.NewPgStore(pool)
	account, err := store.CreateAccount(ctx, fmt.Sprintf("outbound-ai-customer-limits-%s@example.com", uuid.NewString()), api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "ai-customer-limits-" + uuid.NewString()[:8], RAMMB: 128})
	if err != nil {
		t.Fatal(err)
	}
	offer, err := store.CreateOutboundIntegration(ctx, state.OutboundIntegrationOffer{
		ID: uuid.NewString(), AccountID: account.ID, Name: "ai-customer-limits",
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
	acme, _, err := store.CreatePlatformTenant(ctx, account.ID, "acme", "Acme", 250)
	if err != nil {
		t.Fatal(err)
	}
	beta, _, err := store.CreatePlatformTenant(ctx, account.ID, "beta", "Beta", 250)
	if err != nil {
		t.Fatal(err)
	}
	// Overrides need AI handling on.
	tokens := int64(5_000)
	if _, err := store.SetOutboundAICustomerLimit(ctx, account.ID, offer.ID, "ref:acme",
		api.PutOutboundAICustomerLimitRequest{DailyTokenLimit: &tokens}); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("override without AI handling = %v", err)
	}
	perCustomer := int64(60)
	if err := store.SetOutboundAIPolicy(ctx, account.ID, offer.ID, state.OutboundAIPolicy{
		Provider: api.OutboundAIProviderOpenAI, CustomerDailyTokenLimit: &perCustomer,
	}); err != nil {
		t.Fatal(err)
	}
	resolver, err := outbound.NewPostgresResolver(pool)
	if err != nil {
		t.Fatal(err)
	}
	if resolved, err := resolver.Integration(ctx, offer.ID); err != nil || resolved.AICustomerDailyTokenLimit == nil ||
		*resolved.AICustomerDailyTokenLimit != perCustomer {
		t.Fatalf("resolved customer limit = %+v, %v", resolved.AICustomerDailyTokenLimit, err)
	}
	backend, err := outbound.NewPostgresBackend(pool)
	if err != nil {
		t.Fatal(err)
	}
	admit := func(customer string, reserve int64) outbound.Decision {
		t.Helper()
		decision, err := backend.Admit(ctx, outbound.AdmissionSpec{IntegrationID: offer.ID, RatePerSecond: 100, Burst: 20, MaxInFlight: 20,
			BindingAppID: app.ID, AICustomer: customer, AIReservedTokens: reserve, LeaseTTL: time.Minute})
		if err != nil {
			t.Fatalf("admit %s: %v", customer, err)
		}
		return decision
	}
	settle := func(customer string, input, output int64) {
		t.Helper()
		if _, err := backend.RecordAIUsageAlerts(ctx, outbound.AIUsageRecord{IntegrationID: offer.ID, Caller: app.ID,
			Outcome: outbound.AIUsageOutcomeKnown, PlatformTenantID: customer, CostMillicents: 5,
			Usage: outbound.AIUsage{Model: "gpt-4o", Known: true, InputTokens: input, OutputTokens: output}}); err != nil {
			t.Fatal(err)
		}
	}
	// gregale.ai events are kept only when received: an app subscribes.
	if _, _, err := state.Store(store).(state.EventSubscriptionStore).UpsertEventSubscription(ctx, account.ID, app.ID,
		api.AIEventSource, "ai.*", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	held := admit(acme.ID, 30)
	if !held.Granted {
		t.Fatalf("acme's first admission = %+v", held)
	}
	// acme's live reservation holds 30 of its 60; beta has its own 60.
	if decision := admit(acme.ID, 40); decision.Granted || decision.Reason != outbound.ReasonCustomerDailyTokenLimit+outbound.ReasonHeldSuffix {
		t.Fatalf("acme past its live reservation = %+v", decision)
	}
	if decision := admit(beta.ID, 40); !decision.Granted {
		t.Fatalf("beta was limited by acme's reservation: %+v", decision)
	} else if err := backend.Release(ctx, offer.ID, decision.LeaseID); err != nil {
		t.Fatal(err)
	}
	if err := backend.Release(ctx, offer.ID, held.LeaseID); err != nil {
		t.Fatal(err)
	}
	settle(acme.ID, 50, 10)
	decision := admit(acme.ID, 1)
	if decision.Granted || decision.Reason != outbound.ReasonCustomerDailyTokenLimit || decision.AICustomerLimit == nil ||
		*decision.AICustomerLimit != (outbound.AICustomerLimitRefusal{Kind: "tokens", Limit: 60, Observed: 60}) {
		t.Fatalf("acme past its day = %+v (%+v)", decision, decision.AICustomerLimit)
	}
	// A later refusal moves the marker, so an upgrade signal sees which plan
	// refused it (ADR-20261223120000).
	marker := func() (last time.Time, fromPlan bool) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT last_refused_at, from_plan FROM outbound_ai_customer_limit_events
			WHERE platform_tenant_id = $1 AND event = 'reached'`, acme.ID).Scan(&last, &fromPlan); err != nil {
			t.Fatal(err)
		}
		return last, fromPlan
	}
	if _, fromPlan := marker(); fromPlan {
		t.Fatal("an integration's limit was marked as the plan's")
	}
	if _, err := pool.Exec(ctx, `UPDATE outbound_ai_customer_limit_events SET last_refused_at = now() - interval '2 minutes' WHERE event = 'reached'`); err != nil {
		t.Fatal(err)
	}
	_ = admit(acme.ID, 1)
	if last, _ := marker(); time.Since(last) > time.Minute {
		t.Fatalf("a later refusal left the marker at %v", last)
	}
	// The day crossed 80% of 60 once (threshold, 100%) and was refused twice
	// (reached once): each published one gregale.ai event.
	works := state.Store(store).(state.PublishedEventWorkStore)
	var published []string
	for {
		work, err := works.ClaimDuePublishedEvent(ctx, time.Now().Add(24*time.Hour))
		if errors.Is(err, state.ErrNotFound) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		var envelope struct {
			Source    string `json:"source"`
			Type      string `json:"type"`
			AccountID string `json:"accountid"`
			Data      struct {
				IntegrationID string `json:"integration_id"`
				TenantID      string `json:"tenant_id"`
				Limit         string `json:"limit"`
				Percent       *int64 `json:"percent"`
			} `json:"data"`
		}
		if err := json.Unmarshal(work.Payload, &envelope); err != nil {
			t.Fatal(err)
		}
		if err := works.FinishPublishedEvent(ctx, work.ID, work.ClaimToken, nil); err != nil {
			t.Fatal(err)
		}
		if envelope.Source != api.AIEventSource || envelope.AccountID != account.ID {
			continue
		}
		if envelope.Data.TenantID != acme.ID || envelope.Data.IntegrationID != offer.ID {
			t.Fatalf("event for another customer: %s", work.Payload)
		}
		entry := envelope.Type + " " + envelope.Data.Limit
		if envelope.Data.Percent != nil {
			entry += fmt.Sprintf(" %d", *envelope.Data.Percent)
		}
		published = append(published, entry)
	}
	sort.Strings(published)
	if got := strings.Join(published, "|"); got != "ai.customer_limit_reached tokens|ai.customer_limit_threshold tokens 100" {
		t.Fatalf("published = %q", got)
	}
	if decision := admit("", 40); !decision.Granted {
		t.Fatalf("an unattributed call = %+v", decision)
	}
	// acme's own limit replaces the integration's; removing it restores it.
	limit, err := store.SetOutboundAICustomerLimit(ctx, account.ID, offer.ID, "ref:acme",
		api.PutOutboundAICustomerLimitRequest{DailyTokenLimit: &tokens})
	if err != nil || limit.PlatformTenantID != acme.ID || limit.Name != "Acme" || limit.DailyTokenLimit == nil || *limit.DailyTokenLimit != tokens {
		t.Fatalf("set acme's limit = %+v, %v", limit, err)
	}
	if decision := admit(acme.ID, 100); !decision.Granted {
		t.Fatalf("acme under its own limit = %+v", decision)
	}
	listed, err := store.ListOutboundAICustomerLimits(ctx, account.ID, offer.ID)
	if err != nil || len(listed.Limits) != 1 || listed.Limits[0].ExternalRef != "acme" || listed.CustomerDailyTokenLimit == nil ||
		*listed.CustomerDailyTokenLimit != perCustomer {
		t.Fatalf("listed = %+v, %v", listed, err)
	}
	if err := store.DeleteOutboundAICustomerLimit(ctx, account.ID, offer.ID, acme.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteOutboundAICustomerLimit(ctx, account.ID, offer.ID, acme.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("second delete = %v", err)
	}
	if decision := admit(acme.ID, 1); decision.Granted {
		t.Fatalf("acme after its own limit was removed = %+v", decision)
	}
	// Scoping and validation.
	other, err := store.CreateAccount(ctx, fmt.Sprintf("outbound-ai-customer-limits-%s@example.com", uuid.NewString()), api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	foreign, _, err := store.CreatePlatformTenant(ctx, other.ID, "foreign", "Foreign", 250)
	if err != nil {
		t.Fatal(err)
	}
	for _, customer := range []string{"ref:nobody", foreign.ID, uuid.NewString()} {
		if _, err := store.SetOutboundAICustomerLimit(ctx, account.ID, offer.ID, customer,
			api.PutOutboundAICustomerLimitRequest{DailyTokenLimit: &tokens}); !errors.Is(err, state.ErrNotFound) {
			t.Fatalf("set for %q = %v", customer, err)
		}
	}
	if _, err := store.ListOutboundAICustomerLimits(ctx, other.ID, offer.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("another account listed the limits: %v", err)
	}
	if _, err := store.SetOutboundAICustomerLimit(ctx, account.ID, offer.ID, "acme",
		api.PutOutboundAICustomerLimitRequest{DailyTokenLimit: &tokens}); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("a bad customer value = %v", err)
	}
	if _, err := store.SetOutboundAICustomerLimit(ctx, account.ID, offer.ID, "ref:acme",
		api.PutOutboundAICustomerLimitRequest{}); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("an empty limit = %v", err)
	}
}
