package state_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPgPlatformTenantOffboardingApplyRevokesAndPersistsReceipt(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	accountID, appID := seedConsumerKeyAccountApp(t, ctx, store)
	externalRef := "offboard-" + uuid.NewString()
	created, err := store.ApplyPlatformTenant(ctx, state.ApplyPlatformTenantParams{
		AccountID: accountID, ExternalRef: externalRef, Name: "Offboard Customer", TenantLimit: 250,
		Limits:    api.MustLimitsFor(api.PlanPro),
		Consumers: []state.ApplyPlatformTenantConsumer{{AppID: appID, ExternalRef: "managed", Name: "Managed"}},
	})
	if err != nil || created.Tenant.ID == "" || len(created.Consumers) != 1 {
		t.Fatalf("initial tenant apply = %+v, %v", created, err)
	}
	_, prefix, hash, err := api.GenerateConsumerKey()
	if err != nil {
		t.Fatal(err)
	}
	keyResult, err := store.ApplyPlatformTenantCredentials(ctx, state.ApplyPlatformTenantCredentialsParams{
		AccountID: accountID, TenantID: created.Tenant.ID,
		Keys: []state.PlatformTenantCredentialIntent{{ConsumerID: created.Consumers[0].Consumer.ID, Name: "customer-key",
			Prefix: prefix, Hash: hash, Scopes: []string{"read"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, tokenPrefix, tokenHash, err := api.GeneratePlatformTenantAccessToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreatePlatformTenantAccessToken(ctx, state.PlatformTenantAccessTokenInput{
		AccountID: accountID, TenantID: created.Tenant.ID, Name: "automation", Prefix: tokenPrefix, TokenHash: tokenHash,
		Scopes: []string{api.ScopePlatformTenantConsumersManage}, ExpiresAt: time.Now().UTC().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetPlatformTenantCredentialPolicy(ctx, accountID, created.Tenant.ID, []string{"read"}, 3); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetPlatformTenantConsumerProvisioningPolicy(ctx, accountID, created.Tenant.ID, true, 4); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetPlatformTenantHostnamePolicy(ctx, accountID, created.Tenant.ID, []string{"customer.example"}, 4); err != nil {
		t.Fatal(err)
	}

	// ADR-20261027090017: what the tenant connected has to end as well.
	if _, err := pool.Exec(ctx, `with c as (insert into tenant_oauth_clients (account_id, provider, display_name, client_id, return_origins)
			values ($1::uuid, 'linear', 'Seller', 'client', array['https://seller.example']) returning id)
		insert into tenant_connections (account_id, platform_tenant_id, oauth_client_id, provider, scopes, state, tokens_sealed, connected_at)
		select $1::uuid, $2::uuid, c.id, 'linear', array['read'], 'active', 'sealed'::bytea, now() from c`, accountID, created.Tenant.ID); err != nil {
		t.Fatal(err)
	}

	// ADR-20261222164500: so do its model keys, and only its own.
	neighbour, _, err := store.CreatePlatformTenant(ctx, accountID, "model-key-neighbour", "Neighbour", 250)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into platform_tenant_model_keys (account_id, tenant_id, provider, authorization_sealed)
		values ($1::uuid, $2::uuid, 'openai', 'sealed'::bytea), ($1::uuid, $3::uuid, 'openai', 'sealed'::bytea)`,
		accountID, created.Tenant.ID, neighbour.ID); err != nil {
		t.Fatal(err)
	}

	// Amendment 8: and its email address and schedules.
	if _, err := pool.Exec(ctx, `insert into agent_customer_emails (account_id, tenant_id, email, confirmed_at, stop_token)
		values ($1::uuid, $2::uuid, 'a@example.com', now(), 'one'), ($1::uuid, $3::uuid, 'b@example.com', now(), 'two')`,
		accountID, created.Tenant.ID, neighbour.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `with a as (insert into agents (account_id, name) values ($1::uuid, 'offboarded') returning id)
		insert into agent_customer_schedules (account_id, tenant_id, agent_id, cron, timezone, inputs, due_at, next_at)
		select $1::uuid, t, a.id, '0 9 * * 1', 'UTC', '{}', now(), now() from a, unnest(array[$2::uuid, $3::uuid]) t`,
		accountID, created.Tenant.ID, neighbour.ID); err != nil {
		t.Fatal(err)
	}
	// Amendment 9: and its own webhook and files.
	for _, tenantID := range []string{created.Tenant.ID, neighbour.ID} {
		if _, err := store.PutCustomerAgentWebhook(ctx, accountID, tenantID, state.CustomerAgentWebhook{URL: "https://hooks.example/" + tenantID,
			Events: []string{"platform_tenant.agent_run.finished"}}, []byte("sealed")); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `insert into agent_customer_files (account_id, tenant_id, sha256, bytes, files, ready_at, expires_at)
			values ($1::uuid, $2::uuid, encode(sha256($2::text::bytea), 'hex'), 1, '[{"name":"a"}]', now(), now() + interval '1 day')`, accountID, tenantID); err != nil {
			t.Fatal(err)
		}
	}
	// An upload whose archive is still being stored outlives the offboarding
	// for a moment: swept now, it would leave the archive behind.
	if _, err := pool.Exec(ctx, `insert into agent_customer_files (account_id, tenant_id, sha256, bytes, files, expires_at)
		values ($1::uuid, $2::uuid, repeat('ab', 32), 1, '[{"name":"b"}]', now() + interval '1 day')`, accountID, created.Tenant.ID); err != nil {
		t.Fatal(err)
	}

	plan, err := store.PlanPlatformTenantOffboarding(ctx, accountID, created.Tenant.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Actions.SuspendTenant || plan.Actions.RevokeConsumerKeys != 1 || plan.Actions.RevokeAccessTokens != 1 ||
		plan.Actions.DetachManagedConsumers != 1 || !plan.Actions.DisableCredentialDelegation ||
		!plan.Actions.DisableCustomerProvisioning || !plan.Actions.DisableHostnameDelegation {
		t.Fatalf("offboarding plan = %+v", plan)
	}
	applied, err := store.ApplyPlatformTenantOffboarding(ctx, accountID, created.Tenant.ID, plan.PlanHash)
	if err != nil || !applied.Applied || applied.ReceiptID == "" || applied.PlanHash != plan.PlanHash || applied.Actions != plan.Actions {
		t.Fatalf("offboarding apply = %+v, %v", applied, err)
	}
	var connection string
	var toRevoke int
	if err := pool.QueryRow(ctx, `select state || ' ' || reason, (select count(*) from tenant_connection_revocations where account_id = $1::uuid)
		from tenant_connections where account_id = $1::uuid and tokens_sealed is null`, accountID).Scan(&connection, &toRevoke); err != nil ||
		connection != "revoked tenant_offboarded" || toRevoke != 1 {
		t.Fatalf("connection after offboarding = %q with %d to revoke, %v", connection, toRevoke, err)
	}
	var keyOwners []string
	if err := pool.QueryRow(ctx, `select array_agg(tenant_id::text) from platform_tenant_model_keys where account_id = $1::uuid`, accountID).Scan(&keyOwners); err != nil ||
		len(keyOwners) != 1 || keyOwners[0] != neighbour.ID {
		t.Fatalf("model keys after offboarding belong to %v, want only %s, %v", keyOwners, neighbour.ID, err)
	}
	var emails, schedules string
	if err := pool.QueryRow(ctx, `select (select string_agg(tenant_id::text, ',') from agent_customer_emails where account_id = $1::uuid),
		(select string_agg(tenant_id::text, ',') from agent_customer_schedules where account_id = $1::uuid)`, accountID).Scan(&emails, &schedules); err != nil ||
		emails != neighbour.ID || schedules != neighbour.ID {
		t.Fatalf("after offboarding, emails belong to %s and schedules to %s, want only %s, %v", emails, schedules, neighbour.ID, err)
	}
	var hooks, files string
	if err := pool.QueryRow(ctx, `select (select string_agg(platform_tenant_id::text, ',') from app_webhooks where account_id = $1::uuid),
		(select string_agg(tenant_id::text, ',') from agent_customer_files where account_id = $1::uuid and ready_at is not null and expires_at > now())`, accountID).Scan(&hooks, &files); err != nil ||
		hooks != neighbour.ID || files != neighbour.ID {
		t.Fatalf("after offboarding, webhooks belong to %s and kept files to %s, want only %s, %v", hooks, files, neighbour.ID, err)
	}
	var pendingKept bool
	if err := pool.QueryRow(ctx, `select expires_at > now() + interval '3 minutes' and expires_at < now() + interval '1 hour'
		from agent_customer_files where account_id = $1::uuid and ready_at is null`, accountID).Scan(&pendingKept); err != nil || !pendingKept {
		t.Fatalf("an upload in progress is swept too early or kept too long, %v", err)
	}
	tenant, err := store.GetPlatformTenant(ctx, accountID, created.Tenant.ID)
	if err != nil || tenant.Status != state.PlatformTenantSuspended {
		t.Fatalf("tenant after offboarding = %+v, %v", tenant, err)
	}
	consumers, err := store.ListPlatformTenantConsumers(ctx, accountID, created.Tenant.ID)
	if err != nil || len(consumers) != 0 {
		t.Fatalf("managed consumers after offboarding = %+v, %v", consumers, err)
	}
	key, err := store.GetConsumerKeyByID(ctx, accountID, keyResult.Keys[0].Key.ID)
	if err != nil || key.RevokedAt == nil {
		t.Fatalf("consumer key after offboarding = %+v, %v", key, err)
	}
	tokens, err := store.ListPlatformTenantAccessTokens(ctx, accountID, created.Tenant.ID)
	if err != nil || len(tokens) != 1 || tokens[0].RevokedAt == nil {
		t.Fatalf("access tokens after offboarding = %+v, %v", tokens, err)
	}
	credentialPolicy, err := store.GetPlatformTenantCredentialPolicy(ctx, accountID, created.Tenant.ID)
	if err != nil || len(credentialPolicy.AllowedScopes) != 0 || credentialPolicy.MaxKeysPerConsumer != 0 {
		t.Fatalf("credential policy after offboarding = %+v, %v", credentialPolicy, err)
	}
	consumerPolicy, err := store.GetPlatformTenantConsumerProvisioningPolicy(ctx, accountID, created.Tenant.ID)
	if err != nil || consumerPolicy.Enabled || consumerPolicy.MaxConsumers != 0 {
		t.Fatalf("consumer policy after offboarding = %+v, %v", consumerPolicy, err)
	}
	hostnamePolicy, err := store.GetPlatformTenantHostnamePolicy(ctx, accountID, created.Tenant.ID)
	if err != nil || len(hostnamePolicy.AllowedSuffixes) != 0 || hostnamePolicy.MaxHostnames != 0 {
		t.Fatalf("hostname policy after offboarding = %+v, %v", hostnamePolicy, err)
	}
	receipts, nextToken, err := store.ListPlatformTenantOffboardingReceipts(ctx, accountID, created.Tenant.ID, 10, "")
	if err != nil || len(receipts) != 1 || nextToken != "" || receipts[0].ReceiptID != applied.ReceiptID {
		t.Fatalf("offboarding receipts = %+v, next=%q, %v", receipts, nextToken, err)
	}
	receipt, err := store.GetPlatformTenantOffboardingReceipt(ctx, accountID, created.Tenant.ID, applied.ReceiptID)
	if err != nil || receipt.PlanHash != plan.PlanHash || receipt.Actions != applied.Actions {
		t.Fatalf("offboarding receipt = %+v, %v", receipt, err)
	}
}

func TestPgPlatformTenantOffboardingApplyRejectsStalePlan(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)
	accountID, appID := seedConsumerKeyAccountApp(t, ctx, store)
	tenant, _, err := store.CreatePlatformTenant(ctx, accountID, "stale-offboard-"+uuid.NewString(), "Stale", 250)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := store.PlanPlatformTenantOffboarding(ctx, accountID, tenant.ID)
	if err != nil {
		t.Fatal(err)
	}
	consumer, err := store.CreateAPIConsumer(ctx, accountID, appID, "joined-"+uuid.NewString(), "Joined")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.LinkPlatformTenantConsumer(ctx, accountID, tenant.ID, consumer.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplyPlatformTenantOffboarding(ctx, accountID, tenant.ID, plan.PlanHash); !errors.Is(err, state.ErrPlatformTenantPlanStale) {
		t.Fatalf("stale offboarding apply = %v", err)
	}
	current, err := store.GetPlatformTenant(ctx, accountID, tenant.ID)
	if err != nil || current.Status != state.PlatformTenantActive {
		t.Fatalf("stale apply changed tenant status: %+v, %v", current, err)
	}
	consumers, err := store.ListPlatformTenantConsumers(ctx, accountID, tenant.ID)
	if err != nil || len(consumers) != 1 || consumers[0].ID != consumer.ID {
		t.Fatalf("stale apply changed links: %+v, %v", consumers, err)
	}
}
