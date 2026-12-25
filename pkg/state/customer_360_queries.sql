-- Customer 360 reads (ADR-20261209093623). Read-only; every query is
-- scoped to one account and a bounded time window.

-- name: Customer360AppTraffic :many
-- Each app's total requests, errors and request time over the window, from
-- every caller: the denominator that shares the app's cost across its
-- customers and the baseline a customer's health is compared with. Route
-- rows cover every request once. The hour tier is written with every flush
-- (the minute tier is kept only 48 hours), so it covers a whole month.
SELECT app_id, COALESCE(sum(requests), 0)::bigint AS requests, COALESCE(sum(error_requests), 0)::bigint AS errors,
       COALESCE(sum(request_time_ms), 0)::bigint AS request_time_ms
FROM request_analytics_hours
WHERE account_id = sqlc.arg(account_id) AND app_id = ANY(sqlc.arg(app_ids)::uuid[])
  AND dimension_kind = 'route'
  AND bucket_start >= date_trunc('hour', sqlc.arg(since)::timestamptz, 'UTC') AND bucket_start < sqlc.arg(until)
GROUP BY app_id;

-- name: Customer360Issues :many
-- Issues whose verified customer includes the tenant in the window, by
-- canonical issue, and issues the owner linked to the tenant (slice 4)
-- that were open at some time in the window: first seen before its end and
-- not resolved before its start. Most recent first; a linked issue with no
-- events of the tenant sorts by its last occurrence.
WITH hits AS (
  SELECT COALESCE(l.canonical_issue_id, e.issue_id) AS issue_id,
         count(*)::bigint AS events, max(e.occurred_at)::timestamptz AS last_event_at
  FROM issue_events e
  LEFT JOIN issue_group_links l ON l.issue_id = e.issue_id
  WHERE e.app_id = ANY(sqlc.arg(app_ids)::uuid[])
    AND e.received_at >= sqlc.arg(since) AND e.received_at < sqlc.arg(until)
    AND e.verified_platform_tenant_id = sqlc.arg(tenant_id)
  GROUP BY 1
), linked AS (
  SELECT l.issue_id FROM issue_customer_links l
  WHERE l.account_id = sqlc.arg(account_id) AND l.platform_tenant_id = sqlc.arg(tenant_id)
    AND l.app_id = ANY(sqlc.arg(app_ids)::uuid[])
), candidates AS (
  SELECT issue_id FROM hits UNION SELECT issue_id FROM linked
)
SELECT i.id, i.app_id, i.environment, i.title, i.state, i.first_seen_at, i.last_seen_at, i.resolved_at,
       COALESCE(h.events, 0)::bigint AS events, COALESCE(h.last_event_at, i.last_seen_at)::timestamptz AS last_event_at,
       (lk.issue_id IS NOT NULL)::boolean AS linked
FROM candidates c
JOIN app_issues i ON i.id = c.issue_id
LEFT JOIN hits h ON h.issue_id = c.issue_id
LEFT JOIN linked lk ON lk.issue_id = c.issue_id
WHERE i.account_id = sqlc.arg(account_id)
  AND (h.issue_id IS NOT NULL
       OR (i.first_seen_at < sqlc.arg(until) AND (i.state <> 'resolved' OR i.resolved_at >= sqlc.arg(since))))
ORDER BY COALESCE(h.last_event_at, i.last_seen_at) DESC, i.id
LIMIT sqlc.arg(row_limit);

-- name: Customer360TenantUsage :many
-- The tenant's usage per app over the window.
-- compute_ms counts unbilled requests' execution time too
-- (ADR-20261209093623 amendment 1); billing reads compute_ms alone.
SELECT app_id, sum(request_count)::bigint AS requests, sum(error_count)::bigint AS errors,
       sum(compute_ms + unbilled_compute_ms)::bigint AS compute_ms, sum(response_bytes)::bigint AS response_bytes
FROM platform_tenant_usage_minutes
WHERE account_id = sqlc.arg(account_id) AND platform_tenant_id = sqlc.arg(tenant_id)
  AND window_start >= sqlc.arg(since) AND window_start < sqlc.arg(until)
GROUP BY app_id
ORDER BY app_id;

-- name: Customer360AccountUsage :many
-- Every tenant's usage per app over the window, for the ranked list.
SELECT platform_tenant_id, app_id, sum(request_count)::bigint AS requests, sum(error_count)::bigint AS errors,
       sum(compute_ms + unbilled_compute_ms)::bigint AS compute_ms
FROM platform_tenant_usage_minutes
WHERE account_id = sqlc.arg(account_id)
  AND window_start >= sqlc.arg(since) AND window_start < sqlc.arg(until)
GROUP BY platform_tenant_id, app_id;

-- name: Customer360AccountRevenue :many
-- The current revision of each tenant's statement for exactly one period,
-- summed per tenant and currency.
SELECT s.platform_tenant_id, s.currency, sum(s.amount_millicents)::bigint AS amount_millicents
FROM platform_tenant_statements s
WHERE s.account_id = sqlc.arg(account_id) AND s.period_start = sqlc.arg(period_start) AND s.period_end = sqlc.arg(period_end)
  AND s.status <> 'superseded'
  AND s.revision = (SELECT max(o.revision) FROM platform_tenant_statements o
                    WHERE o.platform_tenant_id = s.platform_tenant_id AND o.period_start = s.period_start
                      AND o.period_end = s.period_end AND o.status <> 'superseded')
GROUP BY s.platform_tenant_id, s.currency
ORDER BY s.platform_tenant_id, s.currency;

-- name: Customer360AccountIssueCounts :many
-- How many distinct canonical issues reached each tenant in the window,
-- and how many of them are still open.
SELECT e.verified_platform_tenant_id AS platform_tenant_id,
       count(DISTINCT COALESCE(l.canonical_issue_id, e.issue_id))::bigint AS issues,
       count(DISTINCT COALESCE(l.canonical_issue_id, e.issue_id)) FILTER (WHERE i.state = 'open')::bigint AS open_issues
FROM issue_events e
LEFT JOIN issue_group_links l ON l.issue_id = e.issue_id
JOIN app_issues i ON i.id = COALESCE(l.canonical_issue_id, e.issue_id)
WHERE e.app_id = ANY(sqlc.arg(app_ids)::uuid[])
  AND e.received_at >= sqlc.arg(since) AND e.received_at < sqlc.arg(until)
  AND e.verified_platform_tenant_id IS NOT NULL AND i.account_id = sqlc.arg(account_id)
GROUP BY e.verified_platform_tenant_id;

-- name: Customer360ActivityEvents :many
-- The tenant's platform_tenant.* and product.customer.* audit records in a
-- window, newest first (slice 1c). apid writes them to events with the
-- account as subject; audit_log only receives operator actions. The kind
-- ranges use events_subject_kind_c_at_id_idx. Only the kind, time and the
-- IDs and plan or status the record names are read, never its actor.
SELECT e.id::text AS id, e.kind, e.at,
       COALESCE(e.data->>'app_id', '')::text AS app_id,
       COALESCE(e.data->>'plan', '')::text AS plan,
       COALESCE(e.data->>'status', '')::text AS status
FROM events e
WHERE e.subject = sqlc.arg(account_id)
  AND ((e.kind COLLATE "C" >= 'platform_tenant.' AND e.kind COLLATE "C" < 'platform_tenant/')
    OR (e.kind COLLATE "C" >= 'product.customer.' AND e.kind COLLATE "C" < 'product.customer/'))
  AND e.at >= sqlc.arg(since) AND e.at < sqlc.arg(until)
  AND e.data->>'tenant_id' = sqlc.arg(tenant_id)::text
ORDER BY e.at DESC, e.id DESC
LIMIT sqlc.arg(row_limit);

-- name: Customer360SLOEpisodes :many
-- SLO burn alert episodes of the given apps that opened or resolved in a
-- window, most recent change first (slice 1c).
SELECT e.id, e.app_id, COALESCE(e.rule_name, '')::text AS rule_name, e.opened_at, e.resolved_at
FROM alert_episodes e
WHERE e.account_id = sqlc.arg(account_id) AND e.app_id = ANY(sqlc.arg(app_ids)::uuid[])
  AND e.rule_metric = ANY(sqlc.arg(metrics)::text[])
  AND ((e.opened_at >= sqlc.arg(since) AND e.opened_at < sqlc.arg(until))
       OR (e.resolved_at >= sqlc.arg(since) AND e.resolved_at < sqlc.arg(until)))
ORDER BY GREATEST(e.opened_at, COALESCE(e.resolved_at, e.opened_at)) DESC, e.id
LIMIT sqlc.arg(row_limit);

-- name: Customer360TenantAIUsage :many
-- The tenant's AI gateway usage per integration and calling app over the
-- window (ADR-20261212122309); an external caller has no app.
SELECT u.integration_id, COALESCE(i.name, '')::text AS integration_name, u.app_id,
       sum(u.requests)::bigint AS requests, sum(u.error_requests)::bigint AS error_requests,
       sum(u.input_tokens)::bigint AS input_tokens, sum(u.output_tokens)::bigint AS output_tokens,
       sum(u.cached_input_tokens)::bigint AS cached_input_tokens, sum(u.cache_write_tokens)::bigint AS cache_write_tokens,
       sum(u.cost_millicents)::bigint AS cost_millicents
FROM platform_tenant_ai_usage_minutes u
LEFT JOIN outbound_integrations i ON i.id = u.integration_id AND i.account_id = u.account_id
WHERE u.account_id = sqlc.arg(account_id) AND u.platform_tenant_id = sqlc.arg(tenant_id)
  AND u.window_start >= sqlc.arg(since) AND u.window_start < sqlc.arg(until)
GROUP BY u.integration_id, i.name, u.app_id
ORDER BY sum(u.cost_millicents) DESC, u.integration_id, u.app_id NULLS FIRST;

-- name: Customer360AccountAIUsage :many
-- Every tenant's AI gateway tokens and cost over the window, for the
-- ranked list.
SELECT platform_tenant_id, sum(input_tokens + output_tokens)::bigint AS tokens,
       sum(cost_millicents)::bigint AS cost_millicents
FROM platform_tenant_ai_usage_minutes
WHERE account_id = sqlc.arg(account_id)
  AND window_start >= sqlc.arg(since) AND window_start < sqlc.arg(until)
GROUP BY platform_tenant_id;

-- name: Customer360TenantAgentRuns :many
-- The tenant's hosted agent runs that finished in the window, per agent
-- (ADR-20261222164500). A run's cost counts when it finishes. Model spend is
-- the run's own ledger, which platform_tenant_ai_usage_minutes leaves out;
-- a run on the customer's own model key costs the seller nothing. The
-- members of a fan-out (ADR-20261224162000) cost, but only the run that
-- fanned out counts as a run.
SELECT r.agent_id, a.name AS agent_name, (count(*) FILTER (WHERE m.run_id IS NULL))::bigint AS runs,
       (count(*) FILTER (WHERE m.run_id IS NULL AND r.state = 'succeeded'))::bigint AS succeeded,
       (count(*) FILTER (WHERE m.run_id IS NULL AND r.state = 'cancelled'))::bigint AS cancelled,
       COALESCE(sum(s.calls), 0)::bigint AS model_calls,
       COALESCE(sum(s.spent_millicents) FILTER (WHERE o.model_key IS DISTINCT FROM 'customer'), 0)::bigint AS ai_cost_millicents,
       COALESCE(sum(s.spent_millicents) FILTER (WHERE r.state <> 'succeeded' AND o.model_key IS DISTINCT FROM 'customer'), 0)::bigint AS unsuccessful_ai_cost_millicents,
       COALESCE(sum(u.billable_mb_ms), 0)::bigint AS billable_mb_ms,
       COALESCE(sum(c.amount_millicents) FILTER (WHERE w.run_id IS NULL), 0)::bigint AS charged_millicents
FROM agent_runs r
JOIN agents a ON a.id = r.agent_id AND a.account_id = r.account_id
LEFT JOIN agent_run_fanout_members m ON m.run_id = r.id
LEFT JOIN agent_run_ai_spend s ON s.run_id = r.id
LEFT JOIN agent_run_usage u ON u.run_id = r.id
LEFT JOIN agent_run_charges c ON c.run_id = r.id
LEFT JOIN agent_run_charge_waivers w ON w.run_id = r.id
LEFT JOIN agent_offer_revisions o ON o.agent_id = r.agent_id AND o.revision = r.offer_revision
WHERE r.account_id = sqlc.arg(account_id) AND r.tenant_id = sqlc.arg(tenant_id)::uuid
  AND r.finished_at >= sqlc.arg(since)::timestamptz AND r.finished_at < sqlc.arg(until)::timestamptz
GROUP BY r.agent_id, a.name
ORDER BY ai_cost_millicents DESC, r.agent_id;

-- name: Customer360AccountAgentRuns :many
-- Every tenant's finished hosted agent runs, their model spend and their
-- measured memory-time over the window, for the ranked list (ADR-20261222164500).
-- A fan-out is one run.
SELECT r.tenant_id::uuid AS platform_tenant_id, (count(*) FILTER (WHERE m.run_id IS NULL))::bigint AS runs,
       COALESCE(sum(s.spent_millicents) FILTER (WHERE o.model_key IS DISTINCT FROM 'customer'), 0)::bigint AS ai_cost_millicents,
       COALESCE(sum(u.billable_mb_ms), 0)::bigint AS billable_mb_ms
FROM agent_runs r
LEFT JOIN agent_run_fanout_members m ON m.run_id = r.id
LEFT JOIN agent_run_ai_spend s ON s.run_id = r.id
LEFT JOIN agent_run_usage u ON u.run_id = r.id
LEFT JOIN agent_offer_revisions o ON o.agent_id = r.agent_id AND o.revision = r.offer_revision
WHERE r.account_id = sqlc.arg(account_id) AND r.tenant_id IS NOT NULL
  AND r.finished_at >= sqlc.arg(since)::timestamptz AND r.finished_at < sqlc.arg(until)::timestamptz
GROUP BY r.tenant_id;
