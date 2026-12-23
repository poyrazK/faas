-- Saved insights (ADR-20261122190000).

-- name: CreateSavedInsight :one
-- Creates a saved insight while the environment holds fewer than max_insights.
INSERT INTO saved_insights (account_id, environment_id, key, name, kind, query, range_days, digest,
                            alert_comparison, alert_threshold, alert_min_entrants, alert_segment_property,
                            channel_ids, next_digest_at, next_check_at, created_by, alert_state)
SELECT sqlc.arg(account_id)::uuid, sqlc.arg(environment_id)::uuid, sqlc.arg(key)::text, sqlc.arg(name)::text,
       sqlc.arg(kind)::text, sqlc.arg(query)::jsonb, sqlc.arg(range_days)::int, sqlc.arg(digest)::text,
       sqlc.arg(alert_comparison)::text, sqlc.arg(alert_threshold)::float8, sqlc.arg(alert_min_entrants)::int,
       sqlc.arg(alert_segment_property)::text, sqlc.arg(channel_ids)::uuid[],
       sqlc.narg(next_digest_at)::timestamptz, sqlc.narg(next_check_at)::timestamptz, sqlc.arg(created_by)::text,
       CASE WHEN sqlc.arg(alert_comparison)::text = 'retention_period_drop' THEN 'retention_ok' ELSE 'ok' END
WHERE (SELECT count(*) FROM saved_insights s WHERE s.environment_id = sqlc.arg(environment_id)::uuid) < sqlc.arg(max_insights)::bigint
RETURNING *;

-- name: UpdateSavedInsight :one
-- Replaces a saved insight's definition and schedule. A changed alert
-- starts from ok again.
UPDATE saved_insights
SET name = sqlc.arg(name)::text, kind = sqlc.arg(kind)::text, query = sqlc.arg(query)::jsonb,
    range_days = sqlc.arg(range_days)::int, digest = sqlc.arg(digest)::text,
    alert_comparison = sqlc.arg(alert_comparison)::text, alert_threshold = sqlc.arg(alert_threshold)::float8,
    alert_min_entrants = sqlc.arg(alert_min_entrants)::int,
    alert_segment_property = sqlc.arg(alert_segment_property)::text,
    channel_ids = sqlc.arg(channel_ids)::uuid[], next_digest_at = sqlc.narg(next_digest_at)::timestamptz,
    next_check_at = sqlc.narg(next_check_at)::timestamptz,
    alert_state = CASE WHEN alert_comparison = sqlc.arg(alert_comparison)::text
                        AND alert_threshold = sqlc.arg(alert_threshold)::float8
                        AND alert_min_entrants = sqlc.arg(alert_min_entrants)::int
                        AND query = sqlc.arg(query)::jsonb AND range_days = sqlc.arg(range_days)::int
                       THEN alert_state WHEN sqlc.arg(alert_comparison)::text = 'retention_period_drop' THEN 'retention_ok' ELSE 'ok' END,
    last_value = CASE WHEN alert_comparison <> sqlc.arg(alert_comparison)::text
                        AND (alert_comparison IN ('previous_period_drop', 'retention_period_drop')
                          OR sqlc.arg(alert_comparison)::text IN ('previous_period_drop', 'retention_period_drop'))
                       THEN NULL ELSE last_value END,
    updated_at = now()
WHERE environment_id = sqlc.arg(environment_id)::uuid AND key = sqlc.arg(key)::text
  AND (sqlc.narg(expected_updated_at)::timestamptz IS NULL OR updated_at = sqlc.narg(expected_updated_at)::timestamptz)
RETURNING *;

-- name: GetSavedInsight :one
SELECT * FROM saved_insights
WHERE environment_id = sqlc.arg(environment_id)::uuid AND key = sqlc.arg(key)::text;

-- name: ListSavedInsights :many
SELECT * FROM saved_insights
WHERE environment_id = sqlc.arg(environment_id)::uuid
ORDER BY key;

-- name: DeleteSavedInsight :execrows
DELETE FROM saved_insights
WHERE environment_id = sqlc.arg(environment_id)::uuid AND key = sqlc.arg(key)::text;

-- name: ClaimDueSavedInsights :many
-- Leases saved insights whose digest or alert check is due, oldest first,
-- with the account's plan and the environment's project.
WITH due AS (
    SELECT s.id FROM saved_insights s
    WHERE s.next_check_at <= sqlc.arg(now)::timestamptz
      AND (s.lease_until IS NULL OR s.lease_until < sqlc.arg(now)::timestamptz)
    ORDER BY s.next_check_at, s.id
    LIMIT sqlc.arg(max_rows)::int
    FOR UPDATE SKIP LOCKED
)
UPDATE saved_insights s SET lease_until = sqlc.arg(lease_until)::timestamptz
FROM due, accounts a, project_environments e
WHERE s.id = due.id AND a.id = s.account_id AND e.id = s.environment_id
RETURNING s.*, a.plan::text AS plan, e.project_id AS project_id, e.slug AS environment_slug;

-- name: SettleSavedInsight :execrows
-- Records a run's outcome and releases the lease. A definition changed
-- since the claim (updated_at) keeps its new schedule.
UPDATE saved_insights
SET last_value = sqlc.narg(last_value)::float8, last_run_at = sqlc.arg(now)::timestamptz,
    last_error = sqlc.arg(last_error)::text,
    alert_state = CASE WHEN alert_comparison = 'retention_period_drop' THEN 'retention_' || sqlc.arg(alert_state)::text ELSE sqlc.arg(alert_state)::text END,
    next_digest_at = sqlc.narg(next_digest_at)::timestamptz, next_check_at = sqlc.narg(next_check_at)::timestamptz,
    lease_until = NULL
WHERE id = sqlc.arg(id)::uuid AND updated_at = sqlc.arg(claimed_updated_at)::timestamptz
  AND (sqlc.narg(claimed_lease_until)::timestamptz IS NULL OR lease_until = sqlc.narg(claimed_lease_until)::timestamptz);

-- name: LockSavedInsightEnvironment :exec
-- Serializes creates in one environment so the cap holds under concurrency.
SELECT 1 FROM project_environments WHERE id = sqlc.arg(environment_id)::uuid FOR UPDATE;

-- name: ReleaseSavedInsightLease :exec
UPDATE saved_insights SET lease_until = NULL WHERE id = sqlc.arg(id)::uuid
  AND (sqlc.narg(claimed_lease_until)::timestamptz IS NULL OR lease_until = sqlc.narg(claimed_lease_until)::timestamptz);

-- name: InsertSavedFunnelAlert :exec
INSERT INTO saved_funnel_alert_history (id, saved_insight_id, occurred_at, transition, drop_fraction, snapshot)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: GetSavedFunnelAlert :one
SELECT snapshot FROM saved_funnel_alert_history WHERE saved_insight_id = $1 AND id = $2;

-- name: ListSavedFunnelAlerts :many
SELECT h.id, h.occurred_at, h.transition, h.drop_fraction
FROM saved_funnel_alert_history h
WHERE h.saved_insight_id = sqlc.arg(saved_insight_id)::uuid
  AND (sqlc.narg(before_id)::uuid IS NULL OR (h.occurred_at, h.id) < (
      SELECT cursor.occurred_at, cursor.id FROM saved_funnel_alert_history cursor
      WHERE cursor.saved_insight_id = sqlc.arg(saved_insight_id)::uuid AND cursor.id = sqlc.narg(before_id)::uuid
  ))
ORDER BY h.occurred_at DESC, h.id DESC
LIMIT sqlc.arg(page_size)::integer;

-- name: InsertSavedRetentionAlert :exec
INSERT INTO saved_retention_alert_history (saved_insight_id, id, snapshot)
VALUES ($1, $2, $3);

-- name: GetSavedRetentionAlert :one
SELECT snapshot FROM saved_retention_alert_history WHERE saved_insight_id = $1 AND id = $2;

-- name: InsertSavedRetentionMissedAccounts :exec
INSERT INTO saved_retention_alert_missed_accounts (saved_insight_id, alert_id, segment_index, customer_id)
SELECT i.id, sqlc.arg(alert_id)::uuid, m.segment_index, t.id
FROM (
    SELECT unnest(sqlc.arg(customer_ids)::uuid[]) AS customer_id, unnest(sqlc.arg(segment_indexes)::int[]) AS segment_index
) m
JOIN saved_insights i ON i.id = sqlc.arg(saved_insight_id)::uuid
JOIN platform_tenants t ON t.id = m.customer_id AND t.account_id = i.account_id
FOR KEY SHARE OF t;

-- name: ListSavedRetentionMissedAccounts :many
WITH matching AS NOT MATERIALIZED (
    SELECT m.customer_id FROM saved_retention_alert_missed_accounts m
    JOIN saved_insights i ON i.id = m.saved_insight_id
    JOIN platform_tenants t ON t.id = m.customer_id AND t.account_id = i.account_id
    WHERE m.saved_insight_id = sqlc.arg(saved_insight_id)::uuid AND m.alert_id = sqlc.arg(alert_id)::uuid
      AND m.segment_index = sqlc.arg(segment_index)::int
)
SELECT counts.total, page.customer_id
FROM (SELECT count(*)::bigint AS total FROM matching) counts
LEFT JOIN LATERAL (
    SELECT matching.customer_id FROM matching
    WHERE (sqlc.narg(after_id)::uuid IS NULL OR matching.customer_id > sqlc.narg(after_id)::uuid)
    ORDER BY matching.customer_id LIMIT sqlc.arg(page_limit)::int
) page ON true
ORDER BY page.customer_id;

-- name: SavedInsightChannels :many
-- The account's notification channels a saved insight sends to; a deleted
-- channel is skipped.
SELECT c.* FROM notification_channels c
WHERE c.account_id = sqlc.arg(account_id)::uuid AND c.id = ANY(sqlc.arg(channel_ids)::uuid[])
ORDER BY c.id;
