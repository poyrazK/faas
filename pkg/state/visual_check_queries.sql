-- Visual checks of releases (ADR-20261229210000).

-- name: SetVisualCheck :one
-- Changing the pages keeps enabled_at. hold_since starts when holding is
-- turned on, so a release already on its way is not held.
INSERT INTO app_visual_checks (app_id, account_id, paths, width, max_difference, hold_since, updated_by, enabled_at, updated_at)
VALUES (sqlc.arg(app_id), sqlc.arg(account_id), sqlc.arg(paths)::text[], sqlc.arg(width), sqlc.arg(max_difference),
        CASE WHEN sqlc.arg(hold)::boolean THEN sqlc.arg(now)::timestamptz END, sqlc.arg(updated_by), sqlc.arg(now)::timestamptz, sqlc.arg(now)::timestamptz)
ON CONFLICT (app_id) DO UPDATE SET paths = EXCLUDED.paths, width = EXCLUDED.width, max_difference = EXCLUDED.max_difference,
    hold_since = CASE WHEN sqlc.arg(hold)::boolean THEN COALESCE(app_visual_checks.hold_since, EXCLUDED.hold_since) END,
    updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at
RETURNING *;

-- name: GetVisualCheck :one
SELECT * FROM app_visual_checks WHERE app_id = sqlc.arg(app_id);

-- name: DeleteVisualCheck :execrows
DELETE FROM app_visual_checks WHERE app_id = sqlc.arg(app_id);

-- name: RecordReleaseVisualChecks :execrows
-- A production release is checked once it can answer requests. The release it
-- is compared with is the one that serves now or, for one that took over at
-- once, the newest release before it.
INSERT INTO release_visual_checks (deployment_id, app_id, account_id, base_deployment_id, paths, width, max_difference, next_attempt_at, created_at)
SELECT d.id, d.app_id, a.account_id,
       (SELECT b.id FROM deployments b
        WHERE b.app_id = d.app_id AND b.id <> d.id AND b.deleted_at IS NULL AND b.scope IN ('', 'default', 'production')
          AND b.created_at < d.created_at AND b.status IN ('live', 'superseded')
          AND ((b.status = 'live' AND b.traffic_percent > 0) OR EXISTS (SELECT 1 FROM release_visual_checks p WHERE p.deployment_id = b.id AND p.finished_at IS NOT NULL))
        ORDER BY (b.status = 'live' AND b.traffic_percent > 0) DESC, b.created_at DESC LIMIT 1),
       c.paths, c.width, c.max_difference, sqlc.arg(now)::timestamptz, sqlc.arg(now)::timestamptz
FROM app_visual_checks c
JOIN apps a ON a.id = c.app_id AND a.status <> 'deleted' AND COALESCE(a.preview_of_slug, '') = ''
JOIN deployments d ON d.app_id = a.id AND d.scope IN ('', 'default', 'production') AND d.deleted_at IS NULL AND d.status = 'live'
WHERE d.created_at >= GREATEST(c.enabled_at, sqlc.arg(since)::timestamptz)
  AND NOT EXISTS (SELECT 1 FROM release_visual_checks v WHERE v.deployment_id = d.id)
ORDER BY d.created_at
LIMIT sqlc.arg(max_rows)::integer
ON CONFLICT (deployment_id) DO NOTHING;

-- name: ClaimReleaseVisualChecks :many
-- Moving next_attempt_at forward is the lease; attempts tells a late worker
-- that another one took over. An account gets one check at a time, and none
-- while one of its checks runs here, so its slow pages delay nobody else.
UPDATE release_visual_checks v
SET attempts = v.attempts + 1, next_attempt_at = sqlc.arg(leased_until)::timestamptz
WHERE v.deployment_id IN (
    SELECT due.deployment_id FROM release_visual_checks due
    WHERE due.state = 'pending' AND due.next_attempt_at <= sqlc.arg(now)::timestamptz
      AND due.deployment_id IN (
          SELECT DISTINCT ON (oldest.account_id) oldest.deployment_id FROM release_visual_checks oldest
          WHERE oldest.state = 'pending' AND oldest.next_attempt_at <= sqlc.arg(now)::timestamptz
            AND NOT oldest.account_id = ANY(sqlc.arg(busy_accounts)::uuid[])
          ORDER BY oldest.account_id, oldest.next_attempt_at, oldest.deployment_id)
    ORDER BY due.next_attempt_at, due.deployment_id
    LIMIT sqlc.arg(max_rows)::integer
    FOR UPDATE SKIP LOCKED)
RETURNING *;

-- name: RetryReleaseVisualCheck :execrows
UPDATE release_visual_checks SET next_attempt_at = sqlc.arg(next_attempt_at)::timestamptz, detail = sqlc.arg(detail)
WHERE deployment_id = sqlc.arg(deployment_id) AND state = 'pending' AND attempts = sqlc.arg(attempts);

-- name: FinishReleaseVisualCheck :execrows
UPDATE release_visual_checks SET state = sqlc.arg(state), detail = sqlc.arg(detail), pages = sqlc.arg(pages)::jsonb, finished_at = sqlc.arg(now)::timestamptz
WHERE deployment_id = sqlc.arg(deployment_id) AND state = 'pending' AND attempts = sqlc.arg(attempts);

-- name: GetReleaseVisualCheck :one
SELECT * FROM release_visual_checks WHERE deployment_id = sqlc.arg(deployment_id);

-- name: AcceptReleaseVisualCheck :one
-- The first acceptance stands. A check still pending is not accepted: nobody
-- has seen its pictures.
UPDATE release_visual_checks SET accepted_at = COALESCE(accepted_at, sqlc.arg(now)::timestamptz),
    accept_comment = CASE WHEN accepted_at IS NULL THEN sqlc.arg(comment) ELSE accept_comment END,
    accepted_by = CASE WHEN accepted_at IS NULL THEN sqlc.arg(accepted_by) ELSE accepted_by END
WHERE deployment_id = sqlc.arg(deployment_id) AND state <> 'pending'
RETURNING *;

-- name: ReleaseVisualChecksWithOldPictures :many
-- A release that still serves keeps its pictures: the next release that takes
-- over at once is compared with them.
SELECT v.* FROM release_visual_checks v
JOIN deployments d ON d.id = v.deployment_id
JOIN apps a ON a.id = v.app_id
WHERE v.finished_at < sqlc.arg(before)::timestamptz AND v.pictures_deleted_at IS NULL
  AND (d.status <> 'live' OR a.status = 'deleted')
ORDER BY v.finished_at
LIMIT sqlc.arg(max_rows)::integer;

-- name: MarkVisualCheckPicturesDeleted :execrows
UPDATE release_visual_checks SET pictures_deleted_at = sqlc.arg(now)::timestamptz
WHERE deployment_id = sqlc.arg(deployment_id) AND pictures_deleted_at IS NULL;

-- name: ListOrphanedVisualCheckPictures :many
SELECT deployment_id, account_id, pages FROM visual_check_orphaned_pictures
ORDER BY created_at, deployment_id LIMIT sqlc.arg(max_rows)::integer;

-- name: ForgetOrphanedVisualCheckPictures :execrows
DELETE FROM visual_check_orphaned_pictures WHERE deployment_id = sqlc.arg(deployment_id);
