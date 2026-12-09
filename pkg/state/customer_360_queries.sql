-- Customer 360 reads (ADR-20261209093623). Read-only; every query is
-- scoped to one account and a bounded time window.

-- name: Customer360AppRequestTime :many
-- Each app's total request time over the window, the denominator that
-- shares the app's billed cost across its customers. Route rows cover
-- every request once. The hour tier is written with every flush (the
-- minute tier is kept only 48 hours), so it covers a whole month.
SELECT app_id, COALESCE(sum(request_time_ms), 0)::bigint AS request_time_ms
FROM request_analytics_hours
WHERE account_id = sqlc.arg(account_id) AND app_id = ANY(sqlc.arg(app_ids)::uuid[])
  AND dimension_kind = 'route'
  AND bucket_start >= date_trunc('hour', sqlc.arg(since)::timestamptz, 'UTC') AND bucket_start < sqlc.arg(until)
GROUP BY app_id;

-- name: Customer360Issues :many
-- Issues whose verified customer includes the tenant in the window, by
-- canonical issue, most recent first.
WITH hits AS (
  SELECT COALESCE(l.canonical_issue_id, e.issue_id) AS issue_id,
         count(*)::bigint AS events, max(e.occurred_at)::timestamptz AS last_event_at
  FROM issue_events e
  LEFT JOIN issue_group_links l ON l.issue_id = e.issue_id
  WHERE e.app_id = ANY(sqlc.arg(app_ids)::uuid[])
    AND e.received_at >= sqlc.arg(since)
    AND e.verified_platform_tenant_id = sqlc.arg(tenant_id)
  GROUP BY 1
)
SELECT i.id, i.app_id, i.environment, i.title, i.state, i.first_seen_at, i.last_seen_at, i.resolved_at,
       h.events, h.last_event_at
FROM hits h JOIN app_issues i ON i.id = h.issue_id
WHERE i.account_id = sqlc.arg(account_id)
ORDER BY h.last_event_at DESC, i.id
LIMIT sqlc.arg(row_limit);

-- name: Customer360TenantUsage :many
-- The tenant's usage per app over the window.
SELECT app_id, sum(request_count)::bigint AS requests, sum(error_count)::bigint AS errors,
       sum(compute_ms)::bigint AS compute_ms, sum(response_bytes)::bigint AS response_bytes
FROM platform_tenant_usage_minutes
WHERE account_id = sqlc.arg(account_id) AND platform_tenant_id = sqlc.arg(tenant_id)
  AND window_start >= sqlc.arg(since) AND window_start < sqlc.arg(until)
GROUP BY app_id
ORDER BY app_id;
