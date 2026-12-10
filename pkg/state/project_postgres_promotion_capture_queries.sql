-- name: ReadPostgresPromotionCapturePolicy :one
SELECT p.binding_id::text AS binding_id, b.database_id::text AS database_id, b.app_id::text AS app_id, p.enabled_at,
       COALESCE(a.webhook_id::text, '')::text AS webhook_id,
       COALESCE(a.min_latency_increase_percent, 0)::integer AS min_percent,
       COALESCE(a.min_added_execution_ms_per_minute, 0)::integer AS min_added_ms
FROM project_postgres_capture_policies p
JOIN managed_postgres_bindings b ON b.id = p.binding_id
JOIN managed_postgres_databases d ON d.id = b.database_id AND d.org_id = p.org_id
LEFT JOIN project_postgres_promotion_alert_policies a ON a.environment_id = p.environment_id AND a.binding_id = p.binding_id
WHERE p.environment_id = $1 AND p.org_id = $2 AND b.deleted_at IS NULL AND d.deleted_at IS NULL;

-- name: SavePostgresPromotionCapturePolicy :one
WITH selected AS (
    SELECT e.id AS environment_id, b.id AS binding_id, d.org_id, b.app_id
    FROM project_environments e
    JOIN apps a ON a.project_id = e.project_id
    JOIN managed_postgres_bindings b ON b.app_id = a.id AND b.scope = e.slug
    JOIN managed_postgres_databases d ON d.id = b.database_id AND d.account_id = b.database_account_id
    WHERE e.id = sqlc.arg(environment_id) AND e.project_id = sqlc.arg(project_id)
      AND e.account_id = sqlc.arg(account_id) AND d.org_id = sqlc.arg(org_id) AND b.id = sqlc.arg(binding_id)
      AND a.deleted_at IS NULL AND b.state = 'ready' AND d.state = 'ready'
      AND d.availability = 'single_zone' AND d.clone_resource_role = 'target'
      AND EXISTS (SELECT 1 FROM native_postgres_query_settings q
                  WHERE q.database_id::text = d.provider_resource_id AND q.enabled)
), saved AS (
    INSERT INTO project_postgres_capture_policies AS p (environment_id, binding_id, org_id)
    SELECT environment_id, binding_id, org_id FROM selected
    ON CONFLICT (environment_id) DO UPDATE
    SET binding_id = EXCLUDED.binding_id, org_id = EXCLUDED.org_id,
        enabled_at = CASE WHEN p.binding_id = EXCLUDED.binding_id AND p.org_id = EXCLUDED.org_id
                          THEN p.enabled_at ELSE EXCLUDED.enabled_at END
    RETURNING binding_id
)
SELECT selected.app_id FROM saved JOIN selected USING (binding_id);

-- name: DeletePostgresPromotionCapturePolicy :exec
DELETE FROM project_postgres_capture_policies WHERE environment_id = $1 AND org_id = $2;

-- name: DeletePostgresPromotionQueryAlertPolicy :exec
DELETE FROM project_postgres_promotion_alert_policies
WHERE environment_id = sqlc.arg(environment_id)
  AND (sqlc.narg(keep_binding_id)::uuid IS NULL OR binding_id <> sqlc.narg(keep_binding_id)::uuid);

-- name: SavePostgresPromotionQueryAlertPolicy :exec
INSERT INTO project_postgres_promotion_alert_policies AS p
    (environment_id, binding_id, app_id, webhook_id, receiver_sha256,
     min_latency_increase_percent, min_added_execution_ms_per_minute)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (environment_id) DO UPDATE
SET binding_id = EXCLUDED.binding_id, app_id = EXCLUDED.app_id, webhook_id = EXCLUDED.webhook_id,
    receiver_sha256 = EXCLUDED.receiver_sha256, revision = EXCLUDED.revision, enabled_at = EXCLUDED.enabled_at,
    min_latency_increase_percent = EXCLUDED.min_latency_increase_percent,
    min_added_execution_ms_per_minute = EXCLUDED.min_added_execution_ms_per_minute
WHERE (p.binding_id, p.app_id, p.webhook_id, p.receiver_sha256, p.min_latency_increase_percent, p.min_added_execution_ms_per_minute)
   IS DISTINCT FROM (EXCLUDED.binding_id, EXCLUDED.app_id, EXCLUDED.webhook_id, EXCLUDED.receiver_sha256,
                     EXCLUDED.min_latency_increase_percent, EXCLUDED.min_added_execution_ms_per_minute);

-- name: ReadPostgresPromotionCapture :one
SELECT c.promotion_id::text AS promotion_id, c.environment_id::text AS environment_id,
       c.database_id::text AS database_id, c.app_id::text AS app_id, c.previous_release_id::text AS previous_release_id,
       c.target_release_id::text AS target_release_id, c.ready_at, c.expires_at, c.captured_at, c.result,
       COALESCE(n.delivery_id::text, '')::text AS delivery_id, COALESCE(n.code, '')::text AS notification_code,
       COALESCE(n.status, '')::text AS alert_status, COALESCE(w.status, '')::text AS delivery_status,
       COALESCE(w.attempt, 0)::integer AS delivery_attempt
FROM project_postgres_promotion_captures c
JOIN managed_postgres_databases d ON d.id = c.database_id AND d.org_id = c.org_id
LEFT JOIN project_postgres_promotion_alerts n ON n.promotion_id = c.promotion_id
LEFT JOIN app_webhook_deliveries w ON w.id = n.delivery_id
WHERE c.promotion_id = $1 AND c.org_id = $2 AND c.expires_at > clock_timestamp() AND d.deleted_at IS NULL;

-- name: SavePostgresPromotionCapture :one
WITH finalized AS (
    UPDATE project_postgres_promotion_captures
    SET captured_at = clock_timestamp(), result = sqlc.arg(result)::jsonb, lease_token = NULL
    WHERE promotion_id = sqlc.arg(promotion_id) AND lease_token = sqlc.arg(lease_token) AND captured_at IS NULL
      AND next_attempt_at > clock_timestamp() AND expires_at > clock_timestamp()
    RETURNING promotion_id, environment_id, binding_id, org_id, captured_at, expires_at
)
SELECT a.revision, COALESCE(a.min_latency_increase_percent, 0)::integer AS min_percent,
       COALESCE(a.min_added_execution_ms_per_minute, 0)::integer AS min_added_ms,
       f.environment_id::text AS environment_id, f.org_id::text AS org_id,
       p.project_id::text AS project_id, p.to_environment, f.captured_at, f.expires_at
FROM finalized f
JOIN project_environment_promotions p ON p.id = f.promotion_id
LEFT JOIN project_postgres_promotion_alert_policies a ON a.environment_id = f.environment_id
    AND a.binding_id = f.binding_id AND a.enabled_at <= p.created_at;

-- name: SavePostgresPromotionTimeline :exec
UPDATE project_postgres_promotion_captures
SET saved_timeline = sqlc.arg(timeline)::jsonb
WHERE promotion_id = sqlc.arg(promotion_id) AND captured_at IS NOT NULL
    AND saved_timeline IS NULL;

-- name: RecordPostgresPromotionQueryAlert :exec
INSERT INTO project_postgres_promotion_alerts (promotion_id, policy_revision, status, code)
VALUES ($1, $2, $3, $4);

-- name: ClaimPostgresPromotionQueryAlert :one
SELECT n.promotion_id
FROM project_postgres_promotion_alerts n
JOIN project_postgres_promotion_captures c ON c.promotion_id = n.promotion_id
WHERE n.status = 'pending' AND n.available_at <= $1 AND c.expires_at > clock_timestamp()
ORDER BY n.available_at, n.promotion_id LIMIT 1 FOR UPDATE OF n SKIP LOCKED;

-- name: ReadPostgresPromotionQueryAlertTarget :one
SELECT a.app_id, a.webhook_id, a.receiver_sha256, p.project_id, c.org_id, c.database_id,
       app.slug AS app_slug, p.to_environment, c.expires_at,
       CASE WHEN sqlc.narg(promotion_id)::uuid IS NOT NULL THEN
           CASE WHEN c.target_release_id = p.target_release_set_id
                      AND c.previous_release_id = p.previous_target_release_set_id
                      AND c.saved_timeline @> jsonb_build_object(
                          'promotion_id', p.id::text,
                          'project_id', p.project_id::text,
                          'environment_id', c.environment_id::text,
                          'database_id', c.database_id::text,
                          'target_release_id', c.target_release_id::text
                      )
                THEN c.saved_timeline->'snapshot'
           END
       END::jsonb AS timeline_snapshot
FROM project_postgres_promotion_alerts n
JOIN project_postgres_promotion_captures c ON c.promotion_id = n.promotion_id
JOIN project_environment_promotions p ON p.id = c.promotion_id
JOIN project_postgres_promotion_alert_policies a ON a.environment_id = c.environment_id
    AND a.binding_id = c.binding_id AND a.app_id = c.app_id AND a.revision = n.policy_revision
JOIN project_postgres_capture_policies cp ON cp.environment_id = a.environment_id AND cp.binding_id = a.binding_id AND cp.org_id = c.org_id
JOIN managed_postgres_bindings b ON b.id = a.binding_id AND b.app_id = a.app_id AND b.database_id = c.database_id AND b.deleted_at IS NULL
JOIN managed_postgres_databases d ON d.id = b.database_id AND d.account_id = b.database_account_id
    AND d.org_id = c.org_id AND d.account_id = c.database_account_id
    AND d.provider_resource_id = c.provider_resource_id AND d.deleted_at IS NULL
JOIN project_environments e ON e.id = a.environment_id AND e.slug = b.scope AND e.slug = p.to_environment
    AND e.project_id = p.project_id AND e.account_id = p.account_id
JOIN apps app ON app.id = a.app_id AND app.project_id = e.project_id AND app.deleted_at IS NULL
WHERE c.expires_at > clock_timestamp()
  AND ((n.promotion_id = sqlc.narg(promotion_id)::uuid AND n.status = 'pending')
       OR (n.delivery_id = sqlc.narg(delivery_id)::uuid AND n.status = 'queued'));

-- name: SkipPostgresPromotionQueryAlert :exec
UPDATE project_postgres_promotion_alerts SET status = 'skipped', code = $2 WHERE promotion_id = $1;

-- name: ReschedulePostgresPromotionQueryAlert :exec
UPDATE project_postgres_promotion_alerts SET available_at = $2 WHERE promotion_id = $1;

-- name: MarkPostgresPromotionQueryAlertQueued :exec
UPDATE project_postgres_promotion_alerts SET status = 'queued', delivery_id = $2 WHERE promotion_id = $1;

-- name: ReadPostgresPromotionCaptureReadiness :one
SELECT cp.binding_id, d.id AS database_id, app.id AS app_id, cp.enabled_at,
       COALESCE(app.id IS NOT NULL AND b.state = 'ready', false)::boolean AS binding_ready,
       COALESCE(d.state = 'ready', false)::boolean AS database_ready,
       COALESCE(d.availability = 'single_zone' AND d.clone_resource_role = 'target' AND d.provider_resource_id IS NOT NULL, false)::boolean AS supported_database,
       COALESCE(q.enabled, false)::boolean AS query_insights_enabled, q.sampled_at,
       samples.observed_through::timestamptz,
       COALESCE(samples.observed_seconds, 0)::bigint AS observed_seconds,
       COALESCE(samples.observed_boots, 0)::bigint AS observed_boots,
       a.app_id AS receiver_app_id, a.webhook_id, a.revision, a.receiver_sha256,
       COALESCE(a.min_latency_increase_percent, 0)::integer AS min_percent,
       COALESCE(a.min_added_execution_ms_per_minute, 0)::integer AS min_added_ms
FROM project_postgres_capture_policies cp
JOIN project_environments e ON e.id = cp.environment_id
LEFT JOIN managed_postgres_bindings b ON b.id = cp.binding_id AND b.scope = e.slug AND b.deleted_at IS NULL
LEFT JOIN apps app ON app.id = b.app_id AND app.project_id = e.project_id AND app.org_id = cp.org_id
    AND app.deleted_at IS NULL AND app.status <> 'deleted'
LEFT JOIN managed_postgres_databases d ON app.id IS NOT NULL AND d.id = b.database_id AND d.account_id = b.database_account_id
    AND d.org_id = cp.org_id AND d.deleted_at IS NULL
LEFT JOIN native_postgres_query_settings q ON q.database_id = CASE
    WHEN d.provider_resource_id ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN d.provider_resource_id::uuid
    END AND d.availability = 'single_zone' AND d.clone_resource_role = 'target'
LEFT JOIN LATERAL (
    SELECT max(i.ended_at) AS observed_through, sum(extract(epoch FROM i.ended_at - i.started_at)) AS observed_seconds,
           count(DISTINCT i.boot_at) AS observed_boots
    FROM native_postgres_query_intervals i
    WHERE q.enabled AND i.database_id = q.database_id
      AND i.ended_at > sqlc.arg(window_start)::timestamptz AND i.ended_at <= sqlc.arg(checked_at)::timestamptz
      AND i.started_at >= GREATEST(sqlc.arg(window_start)::timestamptz, q.updated_at)
) samples ON true
LEFT JOIN project_postgres_promotion_alert_policies a ON a.environment_id = e.id AND a.binding_id = cp.binding_id
WHERE e.id = sqlc.arg(environment_id) AND e.project_id = sqlc.arg(project_id)
    AND e.account_id = sqlc.arg(account_id) AND cp.org_id = sqlc.arg(org_id);

-- name: LatestPostgresPromotionQueryAlertConfirmation :one
SELECT c.promotion_id, w.id AS delivery_id, w.delivered_at
FROM project_postgres_promotion_captures c
JOIN project_postgres_promotion_alerts n ON n.promotion_id = c.promotion_id AND n.policy_revision = sqlc.arg(revision)
JOIN app_webhook_deliveries w ON w.id = n.delivery_id AND w.webhook_id = sqlc.arg(webhook_id)
    AND w.app_id = sqlc.arg(app_id) AND w.event = sqlc.arg(event_type)
WHERE c.environment_id = sqlc.arg(environment_id) AND c.org_id = sqlc.arg(org_id)
    AND c.expires_at > sqlc.arg(checked_at)::timestamptz AND w.status = 'succeeded'
    AND w.delivered_at <= sqlc.arg(checked_at)
ORDER BY w.delivered_at DESC, w.id DESC LIMIT 1;


-- name: ListPostgresPromotionCaptureHistory :many
SELECT p.id::text AS promotion_id, p.project_id::text AS project_id, e.id::text AS environment_id,
       current_project.slug AS project_slug, e.slug AS environment,
       p.from_environment, p.status AS promotion_status, p.verification_status,
       p.created_at AS promotion_created_at, p.completed_at AS promotion_completed_at,
       p.verification_started_at, p.verification_completed_at,
       COALESCE(p.previous_target_release_set_id::text, '')::text AS previous_release_id,
       COALESCE(p.target_release_set_id::text, '')::text AS target_release_id,
       (COALESCE(c.previous_release_id = p.previous_target_release_set_id AND c.target_release_id = p.target_release_set_id, false))::boolean AS matches_release_graph,
       CASE WHEN sqlc.arg(include_comparison)::boolean AND c.expires_at > sqlc.arg(checked_at)::timestamptz
            THEN c.result ELSE NULL END::jsonb AS comparison_result,
       CASE WHEN c.expires_at > sqlc.arg(checked_at)::timestamptz AND d.account_id = c.database_account_id
             AND c.saved_timeline IS NOT NULL THEN
           CASE WHEN sqlc.arg(include_saved_timeline)::boolean THEN c.saved_timeline
                WHEN sqlc.arg(include_timeline_summary)::boolean THEN jsonb_build_object(
                    'snapshot', c.saved_timeline->'snapshot',
                    'promotion_id', c.saved_timeline->'promotion_id',
                    'project_id', c.saved_timeline->'project_id',
                    'environment_id', c.saved_timeline->'environment_id',
                    'database_id', c.saved_timeline->'database_id'
                )
           END
       END::jsonb AS saved_timeline,
       COALESCE(dh.code, '')::text AS decision_code, dh.recorded_at AS decided_at, dh.capture_expires_at AS decision_expires_at,
       COALESCE(c.database_id::text, '')::text AS database_id,
       COALESCE(CASE WHEN d.account_id = c.database_account_id THEN c.database_account_id::text END, '')::text AS database_account_id,
       c.ready_at, c.next_attempt_at, c.captured_at, c.expires_at,
       COALESCE(c.result->>'status', '')::text AS capture_result_status,
       COALESCE(c.result->>'code', '')::text AS capture_result_code,
       COALESCE(jsonb_path_exists(c.result, '$.comparison.queries[*] ? (@.verdict == "slower")'::jsonpath), false)::boolean AS has_slower_queries,
       COALESCE(app.slug, '')::text AS follow_up_app,
       COALESCE(n.delivery_id::text, '')::text AS delivery_id, COALESCE(n.code, '')::text AS notification_code,
       COALESCE(n.status, '')::text AS alert_status, COALESCE(w.status, '')::text AS delivery_status,
       COALESCE(w.attempt, 0)::integer AS delivery_attempt
FROM project_environment_promotions p
JOIN project_environments e ON e.id = sqlc.arg(environment_id) AND e.project_id = p.project_id
    AND e.account_id = p.account_id AND e.slug = p.to_environment
JOIN projects current_project ON current_project.id = e.project_id AND current_project.org_id = sqlc.arg(org_id)
LEFT JOIN project_postgres_promotion_capture_decisions dh ON dh.promotion_id = p.id AND dh.environment_id = e.id
    AND dh.org_id = current_project.org_id
LEFT JOIN (
    project_postgres_promotion_captures c
    JOIN managed_postgres_databases d ON d.id = c.database_id AND d.org_id = c.org_id AND d.deleted_at IS NULL
) ON c.promotion_id = p.id AND c.environment_id = e.id AND c.org_id = current_project.org_id
LEFT JOIN managed_postgres_bindings b ON b.id = c.binding_id AND b.app_id = c.app_id AND b.scope = e.slug
    AND b.database_id = c.database_id AND b.database_account_id = c.database_account_id AND b.state = 'ready'
    AND b.deleted_at IS NULL AND d.account_id = c.database_account_id AND d.provider_resource_id = c.provider_resource_id
LEFT JOIN apps app ON app.id = b.app_id AND app.project_id = p.project_id AND app.org_id = c.org_id
    AND app.status <> 'deleted' AND app.deleted_at IS NULL
LEFT JOIN project_postgres_promotion_alerts n ON n.promotion_id = c.promotion_id
LEFT JOIN app_webhook_deliveries w ON w.id = n.delivery_id
WHERE p.id = ANY(sqlc.arg(promotion_ids)::uuid[]);

-- name: ListPostgresPromotionTimelineStarts :many
SELECT started_at, cause
FROM managed_postgres_compute_starts
WHERE database_id = sqlc.arg(database_id)::uuid AND account_id = sqlc.arg(database_account_id)::uuid
  AND started_at >= sqlc.arg(from_at)::timestamptz AND started_at < sqlc.arg(until_at)::timestamptz
ORDER BY started_at ASC, provider_operation_id ASC
LIMIT sqlc.arg(row_limit)::int;

-- name: ReadPostgresPromotionTimelineSQLStates :many
WITH matched AS (
    SELECT CASE WHEN sqlc.arg(by_binding)::boolean THEN e.binding_id END AS binding_id, e.sqlstate
    FROM native_postgres_error_events e
    WHERE e.database_id = sqlc.arg(database_id)::uuid
      AND e.observed_at >= sqlc.arg(from_at)::timestamptz AND e.observed_at < sqlc.arg(until_at)::timestamptz
      AND e.sqlstate IN ('40P01', '55P03', '57014')
), counts AS (
    SELECT (GROUPING(binding_id) = 1)::boolean AS is_total, binding_id,
           count(*) FILTER (WHERE sqlstate = '40P01')::bigint AS deadlock,
           count(*) FILTER (WHERE sqlstate = '55P03')::bigint AS lock_not_available,
           count(*) FILTER (WHERE sqlstate = '57014')::bigint AS query_canceled
    FROM matched
    GROUP BY GROUPING SETS ((), (binding_id))
    HAVING GROUPING(binding_id) = 1 OR sqlc.arg(by_binding)::boolean
)
SELECT EXISTS (
    SELECT 1 FROM native_postgres_error_history_settings
    WHERE database_id = sqlc.arg(database_id)::uuid AND enabled
) AS enabled, counts.is_total, counts.deadlock, counts.lock_not_available, counts.query_canceled,
       coalesce(counts.binding_id::text, '')::text AS binding_id,
       coalesce(a.id::text, '')::text AS app_id, coalesce(a.slug, '')::text AS app_slug
FROM counts
LEFT JOIN managed_postgres_bindings b ON b.id = counts.binding_id AND b.database_id = sqlc.arg(database_id)::uuid
    AND b.database_account_id = sqlc.arg(database_account_id)::uuid AND b.scope = sqlc.arg(environment)::text
    AND b.deleted_at IS NULL
LEFT JOIN apps a ON a.id = b.app_id AND a.project_id = sqlc.arg(project_id)::uuid
    AND a.org_id = sqlc.arg(org_id)::uuid AND a.status <> 'deleted' AND a.deleted_at IS NULL
ORDER BY counts.is_total DESC, counts.binding_id;

-- name: ListPostgresPromotionQueryAlertPreviewCaptures :many
SELECT c.promotion_id::text AS promotion_id, p.completed_at, c.result,
       current_project.slug AS project_slug, e.slug AS environment,
       COALESCE(app.slug, '')::text AS follow_up_app
FROM project_postgres_promotion_captures c
JOIN project_environments e ON e.id = c.environment_id
JOIN project_environment_promotions p ON p.id = c.promotion_id AND p.project_id = e.project_id
    AND p.account_id = e.account_id AND p.to_environment = e.slug
JOIN projects current_project ON current_project.id = e.project_id AND current_project.org_id = c.org_id
JOIN managed_postgres_databases d ON d.id = c.database_id AND d.org_id = c.org_id AND d.deleted_at IS NULL
LEFT JOIN managed_postgres_bindings b ON b.id = c.binding_id AND b.app_id = c.app_id AND b.scope = e.slug
    AND b.database_id = c.database_id AND b.database_account_id = c.database_account_id
    AND b.state = 'ready' AND b.deleted_at IS NULL
    AND d.account_id = c.database_account_id AND d.provider_resource_id = c.provider_resource_id
LEFT JOIN apps app ON app.id = b.app_id AND app.project_id = p.project_id AND app.org_id = c.org_id
    AND app.status <> 'deleted' AND app.deleted_at IS NULL
WHERE c.environment_id = sqlc.arg(environment_id) AND c.org_id = sqlc.arg(org_id)
    AND c.binding_id = sqlc.arg(binding_id) AND c.database_id = sqlc.arg(database_id)
    AND c.app_id = sqlc.arg(app_id)
    AND p.completed_at >= sqlc.arg(from_at)::timestamptz AND p.completed_at <= sqlc.arg(until_at)::timestamptz
    AND c.captured_at <= sqlc.arg(until_at)::timestamptz AND c.expires_at > sqlc.arg(until_at)::timestamptz
ORDER BY p.completed_at DESC, c.promotion_id DESC
LIMIT sqlc.arg(row_limit);
