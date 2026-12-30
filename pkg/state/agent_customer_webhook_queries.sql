-- A tenant's own receiver of its agents' events (ADR-20261222164500
-- amendment 9). It is an ordinary platform-tenant webhook, so the dispatcher,
-- its signatures and its retries are the shared ones.

-- name: GetCustomerAgentWebhook :one
SELECT id, target_url, event_filter, created_at FROM app_webhooks
WHERE account_id = sqlc.arg(account_id) AND platform_tenant_id = sqlc.arg(tenant_id) AND customer_owned;

-- name: PutCustomerAgentWebhook :one
-- A replaced receiver gets a new secret at once: its address may be new too.
INSERT INTO app_webhooks (app_id, platform_tenant_id, account_id, scope, target_url, secret_sealed, event_filter, retry_policy, delivery_format, enabled, customer_owned)
SELECT NULL, t.id, t.account_id, 'platform_tenant', sqlc.arg(target_url), sqlc.arg(secret_sealed), sqlc.arg(event_filter)::text[], 'default', 'json', true, true
FROM platform_tenants t WHERE t.id = sqlc.arg(tenant_id) AND t.account_id = sqlc.arg(account_id) AND t.status = 'active'
ON CONFLICT (platform_tenant_id) WHERE customer_owned DO UPDATE SET target_url = EXCLUDED.target_url, secret_sealed = EXCLUDED.secret_sealed,
    event_filter = EXCLUDED.event_filter, enabled = true, previous_secret_sealed = '\x', previous_secret_expires_at = NULL,
    receiver_cooldown_until = NULL, receiver_recovery_probe_delivery_id = NULL, created_at = now(), updated_at = now()
RETURNING id, target_url, event_filter, created_at;

-- name: DeleteCustomerAgentWebhook :execrows
DELETE FROM app_webhooks WHERE account_id = sqlc.arg(account_id) AND platform_tenant_id = sqlc.arg(tenant_id) AND customer_owned;
