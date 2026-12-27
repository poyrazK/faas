package state_test

// adr: 20261222164500 — amendment 9: the webhook a customer sets itself.

import (
	"errors"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPgCustomerAgentWebhook(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	account, _ := seedConsumerKeyAccountApp(t, ctx, store)
	tenant, _, err := store.CreatePlatformTenant(ctx, account, "hook-customer", "Customer", 250)
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := store.CreatePlatformTenant(ctx, account, "hook-other", "Other", 250)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CustomerAgentWebhook(ctx, account, tenant.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("none set: %v", err)
	}
	in := state.CustomerAgentWebhook{URL: "https://hooks.example/one", Events: api.CustomerAgentWebhookEvents}
	first, err := store.PutCustomerAgentWebhook(ctx, account, tenant.ID, in, []byte("one"))
	if err != nil || first.URL != in.URL || !slices.Equal(first.Events, in.Events) {
		t.Fatalf("%+v, %v", first, err)
	}
	// It takes none of the seller's quota, while one the seller adds does.
	limits := api.Limits{WebhookPerApp: 1, WebhookPerAccount: 1}
	sellers := state.AppWebhook{AccountID: account, PlatformTenantID: tenant.ID, Scope: state.AppWebhookScopePlatformTenant, TargetURL: "https://seller.example/a",
		SecretSealed: []byte("sealed"), EventFilter: in.Events[:1], Enabled: true}
	if _, err := store.CreatePlatformTenantWebhookIfUnderQuota(ctx, sellers, limits); err != nil {
		t.Fatal(err)
	}
	sellers.TargetURL = "https://seller.example/b"
	var full *state.AppWebhookQuotaError
	if _, err := store.CreatePlatformTenantWebhookIfUnderQuota(ctx, sellers, limits); !errors.As(err, &full) {
		t.Fatalf("a second webhook of the seller's: %v", err)
	}
	// The seller's may name every event there is, each once.
	sellers.EventFilter = append([]string{state.PlatformTenantStatementFinalizedEvent, state.PlatformTenantHostnameVerifiedEvent,
		state.PlatformTenantSurfaceCertificateChangedEvent, state.PlatformTenantSurfaceDeploymentChangedEvent, state.PlatformTenantCustomerLinkedEvent,
		state.PlatformTenantCustomerOffboardedEvent, state.PlatformTenantReconciliationAppliedEvent, state.OperationEffectEvent}, api.CustomerAgentWebhookEvents...)
	every, err := store.CreatePlatformTenantWebhookIfUnderQuota(ctx, sellers, api.Limits{WebhookPerApp: 5, WebhookPerAccount: 5})
	if err != nil {
		t.Fatalf("every event: %v", err)
	}
	for last := 9; last <= 11; last++ {
		if _, err := pool.Exec(ctx, `update app_webhooks set event_filter = event_filter[1:$2::int - 1] || event_filter[1] where id = $1::uuid`, every.ID, last); err == nil {
			t.Fatalf("the database took a repeated event in place %d", last)
		}
	}
	// A replacement stays one row, with only its new secret.
	in.URL, in.Events = "https://hooks.example/two", in.Events[:1]
	second, err := store.PutCustomerAgentWebhook(ctx, account, tenant.ID, in, []byte("two"))
	if err != nil || second.ID != first.ID || second.URL != in.URL {
		t.Fatalf("%+v, %v", second, err)
	}
	var secret, previous string
	if err := pool.QueryRow(ctx, `select convert_from(secret_sealed, 'UTF8'), convert_from(previous_secret_sealed, 'UTF8') from app_webhooks where platform_tenant_id = $1::uuid and customer_owned`,
		tenant.ID).Scan(&secret, &previous); err != nil || secret != "two" || previous != "" {
		t.Fatalf("secrets %q, %q, %v", secret, previous, err)
	}
	if _, err := store.CustomerAgentWebhook(ctx, account, other.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("another tenant reads it: %v", err)
	}
	if err := store.DeleteCustomerAgentWebhook(ctx, account, other.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("another tenant deletes it: %v", err)
	}
	if err := store.DeleteCustomerAgentWebhook(ctx, account, tenant.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `update platform_tenants set status = 'suspended' where id = $1::uuid`, tenant.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PutCustomerAgentWebhook(ctx, account, tenant.ID, in, []byte("x")); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("a suspended tenant set one: %v", err)
	}
}
