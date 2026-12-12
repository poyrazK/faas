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

// queueAICustomerUsageRollups adds a call that names a platform tenant to
// that tenant's UTC-day row on the integration and to its UTC-minute row
// per integration and calling app (ADR-20261212122309). A call from
// outside an app (an access token, runs, replays) has no app. Both are
// read back with Exec.
func queueAICustomerUsageRollups(batch *pgx.Batch, integrationID, accountID uuid.UUID, record AIUsageRecord) {
	var errorRequests int64
	if record.Outcome == AIUsageOutcomeError {
		errorRequests = 1
	}
	usage := record.Usage
	tenantID := uuid.MustParse(record.PlatformTenantID)
	counters := []any{errorRequests, max(usage.InputTokens, 0), max(usage.OutputTokens, 0), max(usage.CachedInputTokens, 0),
		max(usage.CacheWriteTokens, 0), max(record.CostMillicents, 0)}
	batch.Queue(`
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
		    updated_at = now()`,
		append([]any{integrationID, tenantID}, counters...)...)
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
