package outbound

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
)

var _ AICustomerResolver = (*PostgresBackend)(nil)

// ResolveAICustomer resolves a tenant UUID or ref:EXTERNAL_REF to an active
// platform tenant of the account (ADR-20261212122309).
func (b *PostgresBackend) ResolveAICustomer(ctx context.Context, accountID, customer string) (string, error) {
	account, err := uuid.Parse(accountID)
	if err != nil {
		return "", ErrAICustomerUnknown
	}
	var tenantID uuid.UUID
	if ref, ok := strings.CutPrefix(customer, api.IssueCustomerRefPrefix); ok {
		err = b.pool.QueryRow(ctx, `
			SELECT id FROM platform_tenants WHERE account_id = $1 AND external_ref = $2 AND status = 'active'`,
			account, ref).Scan(&tenantID)
	} else {
		id, parseErr := uuid.Parse(customer)
		if parseErr != nil {
			return "", ErrAICustomerUnknown
		}
		err = b.pool.QueryRow(ctx, `
			SELECT id FROM platform_tenants WHERE account_id = $1 AND id = $2 AND status = 'active'`,
			account, id).Scan(&tenantID)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrAICustomerUnknown
	}
	if err != nil {
		return "", fmt.Errorf("resolve AI customer: %w", err)
	}
	return tenantID.String(), nil
}

// aiCustomerRollupStatements is how many statements
// queueAICustomerUsageRollups queues for the record.
func aiCustomerRollupStatements(record AIUsageRecord) int {
	if record.AgentRun {
		return 1
	}
	return 2
}

// queueAICustomerUsageRollups adds a call that names a platform tenant to
// that tenant's UTC-day row on the integration and to its UTC-minute row
// per integration and calling app (ADR-20261212122309). A call from
// outside an app (an access token, runs, replays) has no app. An agent
// run's call adds only the day row (AIUsageRecord.AgentRun). Each statement
// is read back with Exec; aiCustomerRollupStatements counts them.
func queueAICustomerUsageRollups(batch *pgx.Batch, integrationID, accountID uuid.UUID, record AIUsageRecord) {
	var errorRequests int64
	if record.Outcome == AIUsageOutcomeError {
		errorRequests = 1
	}
	usage := record.Usage
	tenantID := uuid.MustParse(record.PlatformTenantID)
	counters := []any{errorRequests, max(usage.InputTokens, 0), max(usage.OutputTokens, 0), max(usage.CachedInputTokens, 0),
		max(usage.CacheWriteTokens, 0), max(record.CostMillicents, 0)}
	// The day row comes back with the customer's effective limits; a first
	// crossing of the threshold share of one marks the day, and the marker's
	// trigger publishes ai.customer_limit_threshold (slice 5).
	batch.Queue(`
		WITH day AS (
		    INSERT INTO outbound_ai_customer_usage_daily AS usage
		        (integration_id, usage_date, platform_tenant_id, requests, error_requests, input_tokens, output_tokens,
		         cached_input_tokens, cache_write_tokens, cost_millicents)
		    VALUES ($1, (now() AT TIME ZONE 'UTC')::date, $2, 1, $3, $4, $5, $6, $7,
		            COALESCE(NULLIF(current_setting('faas.ai_call_cost_millicents', true), '')::bigint, $8::bigint))
		    ON CONFLICT (integration_id, usage_date, platform_tenant_id) DO UPDATE SET
		        requests = usage.requests + 1,
		        error_requests = usage.error_requests + EXCLUDED.error_requests,
		        input_tokens = usage.input_tokens + EXCLUDED.input_tokens,
		        output_tokens = usage.output_tokens + EXCLUDED.output_tokens,
		        cached_input_tokens = usage.cached_input_tokens + EXCLUDED.cached_input_tokens,
		        cache_write_tokens = usage.cache_write_tokens + EXCLUDED.cache_write_tokens,
		        cost_millicents = usage.cost_millicents + EXCLUDED.cost_millicents,
		        updated_at = now()
		    RETURNING usage.usage_date, usage.input_tokens + usage.output_tokens AS tokens, usage.cost_millicents AS cost),
		limits AS (
		    SELECT COALESCE(own.daily_token_limit, tenant_plan.tokens, integration.ai_customer_daily_token_limit) AS tokens,
		           COALESCE(own.daily_cost_limit_millicents, tenant_plan.cost, integration.ai_customer_daily_cost_limit_millicents) AS cost
		      FROM outbound_integrations integration
		      LEFT JOIN outbound_ai_customer_limits own ON own.integration_id = integration.id AND own.platform_tenant_id = $2`+
		aiCustomerPlanLimitsJoin("$2")+`
		     WHERE integration.id = $1)
		INSERT INTO outbound_ai_customer_limit_events (integration_id, platform_tenant_id, usage_date, limit_kind, event, percent)
		SELECT $1, $2, day.usage_date, crossed.kind, 'threshold', least(crossed.used * 100 / crossed.lim, 1000000)::int
		  FROM day CROSS JOIN limits
		  CROSS JOIN LATERAL (VALUES ('tokens', day.tokens, limits.tokens), ('cost', day.cost, limits.cost)) AS crossed(kind, used, lim)
		 WHERE crossed.lim IS NOT NULL AND crossed.used * 100 >= crossed.lim * $9
		ON CONFLICT DO NOTHING`,
		append(append([]any{integrationID, tenantID}, counters...), api.OutboundAICustomerThresholdPercent)...)
	if record.AgentRun {
		return
	}
	var appID *uuid.UUID
	if appCaller(record.Caller) {
		if id, err := uuid.Parse(record.Caller); err == nil {
			appID = &id
		}
	}
	batch.Queue(`
		INSERT INTO platform_tenant_ai_usage_minutes AS usage
		    (account_id, platform_tenant_id, integration_id, app_id, window_start, requests, error_requests,
		     input_tokens, output_tokens, cached_input_tokens, cache_write_tokens, cost_millicents)
		VALUES ($1, $2, $3, $4, date_trunc('minute', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC', 1, $5, $6, $7, $8, $9,
		        COALESCE(NULLIF(current_setting('faas.ai_call_cost_millicents', true), '')::bigint, $10::bigint))
		ON CONFLICT (account_id, platform_tenant_id, window_start, integration_id, app_id) DO UPDATE SET
		    requests = usage.requests + 1,
		    error_requests = usage.error_requests + EXCLUDED.error_requests,
		    input_tokens = usage.input_tokens + EXCLUDED.input_tokens,
		    output_tokens = usage.output_tokens + EXCLUDED.output_tokens,
		    cached_input_tokens = usage.cached_input_tokens + EXCLUDED.cached_input_tokens,
		    cache_write_tokens = usage.cache_write_tokens + EXCLUDED.cache_write_tokens,
		    cost_millicents = usage.cost_millicents + EXCLUDED.cost_millicents,
		    updated_at = now()`,
		append([]any{accountID, tenantID, integrationID, appID}, counters...)...)
}
