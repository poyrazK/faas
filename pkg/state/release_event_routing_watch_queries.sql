-- name: DueReleaseEventRoutingWatches :many
SELECT r.window_id FROM serving_release_event_routing_windows r
LEFT JOIN release_event_routing_watches w USING (window_id)
WHERE r.routing_revision IS DISTINCT FROM w.checked_revision
ORDER BY w.checked_at NULLS FIRST, r.window_id LIMIT sqlc.arg(page_limit)::integer;

-- name: LockReleaseEventRoutingWatchOwners :one
-- Match production promotion's namespace, account, app, then window lock order.
WITH target AS MATERIALIZED (
    SELECT a.account_id, a.id AS app_id
    FROM release_event_windows w JOIN apps a ON a.id = w.app_id
    WHERE w.id = sqlc.arg(window_id)::uuid AND w.closed_at IS NULL AND a.status <> 'deleted'
), namespace AS MATERIALIZED (
    SELECT n.id FROM resource_namespaces n JOIN target t ON t.account_id = n.id FOR KEY SHARE OF n
), legacy_account AS MATERIALIZED (
    SELECT a.id FROM accounts a JOIN namespace n ON n.id = a.id FOR KEY SHARE OF a
)
SELECT a.id AS app_id, coalesce(l.id, n.id)::uuid AS account_id
FROM target t JOIN namespace n ON n.id = t.account_id
JOIN apps a ON a.id = t.app_id AND a.account_id = n.id AND a.status <> 'deleted'
LEFT JOIN legacy_account l ON l.id = n.id
FOR KEY SHARE OF a;

-- name: LockReleaseEventRoutingWatch :one
SELECT r.window_id, r.deployment_id, r.app_id, r.account_id, r.slug, r.revision, r.routing_revision
FROM serving_release_event_routing_windows r
JOIN release_event_windows boundary ON boundary.id = r.window_id
LEFT JOIN release_event_routing_watches w USING (window_id)
WHERE r.window_id = sqlc.arg(window_id)::uuid AND r.routing_revision IS DISTINCT FROM w.checked_revision
FOR UPDATE OF boundary SKIP LOCKED;

-- name: SaveReleaseEventRoutingWatch :exec
INSERT INTO release_event_routing_watches (window_id, checked_revision, checked_at, healthy_checked_at)
VALUES (sqlc.arg(window_id)::uuid, sqlc.arg(checked_revision)::bigint, clock_timestamp(),
        CASE WHEN sqlc.arg(healthy)::boolean THEN transaction_timestamp() END)
ON CONFLICT (window_id) DO UPDATE
SET checked_revision = EXCLUDED.checked_revision, checked_at = EXCLUDED.checked_at,
    healthy_checked_at = coalesce(EXCLUDED.healthy_checked_at, release_event_routing_watches.healthy_checked_at);

-- name: ReadOpenReleaseEventRoutingIncident :one
SELECT * FROM release_event_routing_incidents WHERE window_id = $1 AND resolved_at IS NULL;

-- name: OpenReleaseEventRoutingIncident :one
INSERT INTO release_event_routing_incidents (window_id, code, fixture, app, subscription_id, opened_at, last_healthy_at)
SELECT w.window_id, sqlc.arg(code)::text, sqlc.arg(fixture)::text, sqlc.arg(app)::text,
       sqlc.arg(subscription_id)::text, clock_timestamp(), w.healthy_checked_at
FROM release_event_routing_watches w WHERE w.window_id = sqlc.arg(window_id)::uuid
RETURNING *;

-- name: ResolveReleaseEventRoutingIncident :one
UPDATE release_event_routing_incidents SET resolved_at = greatest(clock_timestamp(), opened_at)
WHERE id = $1 AND resolved_at IS NULL
RETURNING *;

-- name: ListReleaseEventRoutingIncidents :many
SELECT i.*
FROM release_event_windows w JOIN release_event_routing_incidents i ON i.window_id = w.id
WHERE w.deployment_id = sqlc.arg(deployment_id)::uuid
ORDER BY i.opened_at DESC, i.id DESC LIMIT sqlc.arg(page_limit)::integer;
