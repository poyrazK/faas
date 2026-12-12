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
