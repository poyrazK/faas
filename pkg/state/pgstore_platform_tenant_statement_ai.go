package state

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// planPlatformTenantAIUsage reads, in the plan's snapshot, the tenant's AI
// gateway use per app, integration and minute above what finalized
// revisions billed (ADR-20261212122309 slice 6). Use below billed coverage
// is a regression, as it is for requests.
func planPlatformTenantAIUsage(ctx context.Context, tx pgx.Tx, accountID, tenantID string, start, end time.Time) ([]PlatformTenantAIUsageMinute, error) {
	rows, err := tx.Query(ctx, `with billed as (
		select coalesce(c.app_id, '') as app_id, c.ai_integration_id as integration_id, c.window_start,
			sum(c.tokens)::bigint as tokens, sum(c.cost_millicents)::bigint as cost
		from platform_tenant_statements p
		cross join lateral jsonb_to_recordset(p.ai_coverage) as c(
			app_id text, ai_integration_id uuid, window_start timestamptz, tokens bigint, cost_millicents bigint)
		where p.account_id = $1::uuid and p.platform_tenant_id = $2::uuid
		  and p.period_start = $3 and p.period_end = $4 and p.status = 'finalized'
		group by 1, 2, 3
	), used as (
		select coalesce(app_id::text, '') as app_id, integration_id, window_start,
			sum(input_tokens + output_tokens)::bigint as tokens, sum(cost_millicents)::bigint as cost
		from platform_tenant_ai_usage_minutes
		where account_id = $1::uuid and platform_tenant_id = $2::uuid
		  and window_start >= $3 and window_start < $4
		group by 1, 2, 3
	)
	select coalesce(u.app_id, b.app_id), coalesce(u.integration_id, b.integration_id)::text,
		coalesce(u.window_start, b.window_start),
		coalesce(u.tokens, 0) - coalesce(b.tokens, 0), coalesce(u.cost, 0) - coalesce(b.cost, 0)
	from used u
	full join billed b on b.app_id = u.app_id and b.integration_id = u.integration_id and b.window_start = u.window_start
	where coalesce(u.tokens, 0) <> coalesce(b.tokens, 0) or coalesce(u.cost, 0) <> coalesce(b.cost, 0)
	order by 1, 2, 3`, accountID, tenantID, start.UTC(), end.UTC())
	if err != nil {
		return nil, fmt.Errorf("plan tenant AI usage: %w", err)
	}
	defer rows.Close()
	var out []PlatformTenantAIUsageMinute
	for rows.Next() {
		var minute PlatformTenantAIUsageMinute
		if err := rows.Scan(&minute.AppID, &minute.IntegrationID, &minute.WindowStart, &minute.Tokens, &minute.CostMillicents); err != nil {
			return nil, fmt.Errorf("scan tenant AI usage: %w", err)
		}
		if minute.Tokens < 0 || minute.CostMillicents < 0 {
			return nil, ErrPlatformTenantUsageRegressed
		}
		minute.WindowStart = minute.WindowStart.UTC()
		out = append(out, minute)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("plan tenant AI usage: %w", err)
	}
	return out, nil
}
