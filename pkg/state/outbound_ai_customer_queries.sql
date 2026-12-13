-- AI spend per customer reads (ADR-20261212122309). outboundd writes the
-- rollups; apid only reads them, scoped to one account's integration.

-- name: OutboundAICustomerUsageTracked :one
-- Whether the integration is one of the account's managed AI integrations,
-- and how many customers have usage on the day.
SELECT EXISTS (SELECT 1 FROM outbound_integrations i
                WHERE i.account_id = sqlc.arg(account_id) AND i.id = sqlc.arg(integration_id)
                  AND i.provider_auth_mode = 'managed')::boolean AS found,
       (SELECT count(*) FROM outbound_ai_customer_usage_daily d
         WHERE d.integration_id = sqlc.arg(integration_id) AND d.usage_date = sqlc.arg(usage_date)::date)::bigint AS tracked;

-- name: OutboundAICustomerUsage :many
-- One UTC day's customers, most expensive first. A non-empty tenant_id or
-- external_ref reads that customer only; a tenant deleted since has no ref
-- or name.
SELECT d.platform_tenant_id, COALESCE(t.external_ref, '')::text AS external_ref, COALESCE(t.name, '')::text AS name,
       d.requests, d.error_requests, d.input_tokens, d.output_tokens, d.cached_input_tokens, d.cache_write_tokens,
       d.cost_millicents
FROM outbound_ai_customer_usage_daily d
LEFT JOIN platform_tenants t ON t.id = d.platform_tenant_id AND t.account_id = sqlc.arg(account_id)
WHERE d.integration_id = sqlc.arg(integration_id) AND d.usage_date = sqlc.arg(usage_date)::date
  AND (sqlc.narg(tenant_id)::uuid IS NULL OR d.platform_tenant_id = sqlc.narg(tenant_id)::uuid)
  AND (sqlc.arg(external_ref)::text = '' OR t.external_ref = sqlc.arg(external_ref)::text)
ORDER BY d.cost_millicents DESC, d.input_tokens + d.output_tokens DESC, d.platform_tenant_id
LIMIT sqlc.arg(row_limit);

-- name: OutboundAICustomerLimitDefaults :one
-- A managed AI integration of the account and its per-customer defaults.
SELECT (ai_provider IS NOT NULL)::boolean AS has_provider, ai_customer_daily_token_limit, ai_customer_daily_cost_limit_millicents
FROM outbound_integrations
WHERE account_id = sqlc.arg(account_id) AND id = sqlc.arg(integration_id) AND provider_auth_mode = 'managed';

-- name: LockOutboundAICustomerLimitIntegration :one
-- Locks a managed AI integration of the account while one customer's
-- limits change, so the per-integration cap holds.
SELECT (ai_provider IS NOT NULL)::boolean AS has_provider
FROM outbound_integrations
WHERE account_id = sqlc.arg(account_id) AND id = sqlc.arg(integration_id) AND provider_auth_mode = 'managed'
FOR UPDATE;

-- name: ListOutboundAICustomerLimits :many
-- An integration's per-customer limits by tenant name.
SELECT l.platform_tenant_id, t.external_ref, t.name, l.daily_token_limit, l.daily_cost_limit_millicents, l.updated_at
FROM outbound_ai_customer_limits l
JOIN platform_tenants t ON t.id = l.platform_tenant_id AND t.account_id = sqlc.arg(account_id)
WHERE l.integration_id = sqlc.arg(integration_id)
ORDER BY t.name, t.id
LIMIT sqlc.arg(row_limit);

-- name: OutboundAICustomerLimitTenant :one
-- The account's tenant a customer value names: its UUID or external ref.
SELECT id, external_ref, name
FROM platform_tenants
WHERE account_id = sqlc.arg(account_id)
  AND (id = sqlc.narg(tenant_id)::uuid OR (sqlc.arg(external_ref)::text <> '' AND external_ref = sqlc.arg(external_ref)::text))
LIMIT 1;

-- name: UpsertOutboundAICustomerLimit :one
-- Sets one customer's limits while the integration has fewer than the cap,
-- or the customer already has a row. No row back means the cap is full.
INSERT INTO outbound_ai_customer_limits AS l
    (integration_id, platform_tenant_id, daily_token_limit, daily_cost_limit_millicents)
SELECT sqlc.arg(integration_id), sqlc.arg(tenant_id), sqlc.narg(daily_token_limit), sqlc.narg(daily_cost_limit_millicents)
WHERE EXISTS (SELECT 1 FROM outbound_ai_customer_limits e
               WHERE e.integration_id = sqlc.arg(integration_id) AND e.platform_tenant_id = sqlc.arg(tenant_id))
   OR (SELECT count(*) FROM outbound_ai_customer_limits e WHERE e.integration_id = sqlc.arg(integration_id)) < sqlc.arg(max_limits)::bigint
ON CONFLICT (integration_id, platform_tenant_id) DO UPDATE SET
    daily_token_limit = EXCLUDED.daily_token_limit,
    daily_cost_limit_millicents = EXCLUDED.daily_cost_limit_millicents,
    updated_at = now()
RETURNING l.updated_at;

-- name: DeleteOutboundAICustomerLimit :execrows
DELETE FROM outbound_ai_customer_limits
WHERE integration_id = sqlc.arg(integration_id) AND platform_tenant_id = sqlc.arg(tenant_id);
