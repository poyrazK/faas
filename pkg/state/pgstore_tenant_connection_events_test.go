package state_test

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 224 — every account event the API accepts is one the database's own
// CHECK accepts, so a subscription cannot pass one and fail the other.
func TestPgAccountWebhookEventsMatchTheCheck(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	accountID, _ := seedConsumerKeyAccountApp(t, ctx, store)
	for _, event := range slices.Concat(api.AllowedAccountReleaseWebhookEvents, api.AllowedAccountRunWebhookEvents,
		api.AllowedAccountAgentWebhookEvents, api.AllowedAccountSandboxWebhookEvents) {
		if _, err := pool.Exec(ctx, `INSERT INTO app_webhooks (account_id, scope, target_url, secret_sealed, event_filter)
			VALUES ($1::uuid, 'account', $2, '\x00', $3)`, accountID, "https://seller.example/"+event, []string{event}); err != nil {
			t.Errorf("%s: %v", event, err)
		}
	}
}

// adr: 20261027090017 — a customer's connection tells the seller's
// subscribed receivers, and only them, when it works and when it stops.
func TestPgTenantConnectionEvents(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	accountID, _ := seedConsumerKeyAccountApp(t, ctx, store)
	stranger, err := store.CreateAccount(ctx, "stranger-"+uuid.NewString()+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	tenant, err := store.ApplyPlatformTenant(ctx, state.ApplyPlatformTenantParams{AccountID: accountID, ExternalRef: "ref-" + uuid.NewString(),
		Name: "Customer", TenantLimit: 250, Limits: api.MustLimitsFor(api.PlanPro)})
	if err != nil {
		t.Fatal(err)
	}
	both := []string{api.TenantConnectionConnectedWebhookEvent, api.TenantConnectionReconnectRequiredWebhookEvent}
	hook := func(account string, enabled bool, events ...string) string {
		t.Helper()
		var id string
		if err := pool.QueryRow(ctx, `INSERT INTO app_webhooks (account_id, scope, target_url, secret_sealed, event_filter, enabled)
			VALUES ($1::uuid, 'account', $2, '\x00', $3, $4) RETURNING id::text`, account, "https://seller.example/"+uuid.NewString(), events, enabled).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	receiver := hook(accountID, true, both...)
	hook(accountID, false, both...)
	hook(accountID, true, "deployment.live")
	hook(stranger.ID, true, both...)

	var client string
	if err := pool.QueryRow(ctx, `INSERT INTO tenant_oauth_clients (account_id, provider, display_name, client_id, return_origins)
		VALUES ($1::uuid, 'linear', 'Seller', 'client', ARRAY['https://seller.example']) RETURNING id::text`, accountID).Scan(&client); err != nil {
		t.Fatal(err)
	}
	pending := func() string {
		t.Helper()
		var id string
		if err := pool.QueryRow(ctx, `INSERT INTO tenant_connections (account_id, platform_tenant_id, oauth_client_id, provider, scopes)
			VALUES ($1::uuid, $2::uuid, $3::uuid, 'linear', ARRAY['read']) RETURNING id::text`, accountID, tenant.Tenant.ID, client).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	set := func(id, sql string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `UPDATE tenant_connections SET `+sql+` WHERE id = $1::uuid`, id); err != nil {
			t.Fatal(err)
		}
	}
	live, abandoned, declined := pending(), pending(), pending()
	set(live, `state = 'active', tokens_sealed = 'token-secret', connected_at = now()`)
	// A refresh is not news.
	set(live, `state = 'refreshing', lease_id = gen_random_uuid(), lease_until = now()`)
	set(live, `state = 'active', lease_id = NULL, lease_until = NULL`)
	set(live, `state = 'reconnect_required', reason = 'refresh_refused', tokens_sealed = NULL`)
	set(live, `state = 'revoked', reason = 'seller'`)
	set(abandoned, `state = 'reconnect_required', reason = 'sign_in_expired'`)
	set(declined, `state = 'reconnect_required', reason = 'access_denied'`)

	rows, err := pool.Query(ctx, `SELECT webhook_id::text, event, payload FROM app_webhook_deliveries WHERE source_event_id IS NOT NULL`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	want := map[string]api.TenantConnectionWebhookPayload{}
	for key, p := range map[string]api.TenantConnectionWebhookPayload{
		both[0] + live:     {ConnectionID: live, State: "active"},
		both[1] + live:     {ConnectionID: live, State: "reconnect_required", Reason: "refresh_refused"},
		both[1] + declined: {ConnectionID: declined, State: "reconnect_required", Reason: "access_denied"},
	} {
		p.Tenant, p.Provider, p.Scopes = tenant.Tenant.ID, "linear", []string{"read"}
		want[key] = p
	}
	for rows.Next() {
		var webhook, event string
		var raw []byte
		if err := rows.Scan(&webhook, &event, &raw); err != nil {
			t.Fatal(err)
		}
		var got api.TenantConnectionWebhookPayload
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		expected, ok := want[event+got.ConnectionID]
		if !ok || webhook != receiver {
			t.Errorf("unexpected delivery of %s to %s: %s", event, webhook, raw)
			continue
		}
		delete(want, event+got.ConnectionID)
		wantRaw, _ := json.Marshal(expected)
		gotRaw, _ := json.Marshal(got)
		if string(gotRaw) != string(wantRaw) {
			t.Errorf("%s payload %s, want %s", event, gotRaw, wantRaw)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for key := range want {
		t.Errorf("no delivery for %s", key)
	}
}
